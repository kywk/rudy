package runner_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
	"github.com/kywk/rudy/rudytest"
)

// A17：結構不符或沒有 JSON 時回報錯誤，保留 completed，不再推論或派工。
func TestRunSchemaFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reply  reply
		schema string
		kind   rudy.ErrorKind
		want   rudy.CheckResult
	}{
		{"結構不符", reply{}, strict, rudy.VerificationFailed, mismatch},
		{"不是 JSON", reply{text: "合成文字成果"}, schema, rudy.InvalidResponse, noJSON},
	} {
		for _, kind := range kinds {
			if kind == rudy.SourceCorgi && tc.want == noJSON {
				continue // Corgi 成果一律為 JSON。
			}
			for _, path := range []string{"wait", "stream", "interrupted"} {
				if path == "interrupted" && kind == rudy.SourceModel {
					continue
				}
				t.Run(tc.name+"/"+string(kind)+"/"+path, func(t *testing.T) {
					t.Parallel()
					r := tc.reply
					r.working = 1
					m := ready(t, kind, r)
					opts := rudy.RunOptions{}
					if path != "wait" {
						opts.OnEvent = ignore
					}
					if path == "interrupted" {
						m.Fail(rudytest.Stream, rudytest.Interrupt(1))
					}
					req := request("schema")
					req.OutputSchema = []byte(tc.schema)
					res, err := run(t.Context(), m.source, req, opts)
					wantKind(t, err, tc.kind, tc.want.Reason)
					if res.Status != rudy.StatusCompleted || res.Verification.Schema != tc.want {
						t.Errorf("%+v", res)
					}
					if res.Verification.Status != rudy.VerificationFailedStatus || res.Verification.Reason != tc.want.Reason {
						t.Errorf("整體 %+v", res.Verification)
					}
					if m.works() != 1 {
						t.Errorf("送件 %d 次", m.works())
					}
				})
			}
		}
	}
}

// 來源確認的 failed、cancelled、rejected 不附錯誤，也不驗證結構。
func TestRunTerminalStates(t *testing.T) {
	t.Parallel()
	for state, status := range map[string]rudy.Status{"TASK_STATE_FAILED": rudy.StatusFailed,
		"TASK_STATE_CANCELED": rudy.StatusCancelled, "TASK_STATE_REJECTED": rudy.StatusRejected} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, kind rudy.SourceKind, _ bool, opts rudy.RunOptions) {
				m := ready(t, kind, reply{state: state})
				req := request("terminal")
				req.OutputSchema = []byte(strict)
				res, err := run(t.Context(), m.source, req, opts)
				if err != nil || res.Status != status {
					t.Errorf("%+v, %v", res, err)
				}
				wantVerification(t, res.Verification, unchecked, unchecked, unchecked)
			})
		})
	}
}

// 拒答與工具呼叫維持 completed 並回錯誤，不驗證結構、不執行工具、不送下一輪。
func TestRunModelRefusalAndToolCalls(t *testing.T) {
	t.Parallel()
	const refusal = "合成拒答 \"說明\"\n第二行"
	for _, tc := range []struct {
		name  string
		reply rudytest.ModelReply
		code  string
	}{
		{"拒答", rudytest.ModelReply{Refusal: refusal}, "refusal"},
		{"工具呼叫", rudytest.ModelReply{ToolCalls: []model.ToolCall{{ID: "call-1", Name: "lookup", Arguments: `{"q":1}`}}}, "tool_calls"},
	} {
		for _, protocol := range []rudy.Protocol{rudy.ChatCompletions, rudy.Responses} {
			for _, mode := range modes {
				t.Run(tc.name+"/"+string(protocol)+"/"+mode.name, func(t *testing.T) {
					t.Parallel()
					m := rudytest.NewModel(t, protocol)
					m.Reply(tc.reply)
					res, err := run(t.Context(), m.Source(), request("refusal"), mode.opts)
					wantKind(t, err, rudy.InvalidResponse, tc.code)
					if res.Status != rudy.StatusCompleted || m.Count(rudytest.Inference) != 1 {
						t.Errorf("%+v，推論 %d 次", res, m.Count(rudytest.Inference))
					}
					wantVerification(t, res.Verification, unchecked, unchecked, unchecked)
					var got string
					raw, ok := res.Metadata["model.refusal"]
					if tc.code == "refusal" && (json.Unmarshal(raw, &got) != nil || got != refusal) {
						t.Errorf("model.refusal = %s", raw)
					}
					if tc.code != "refusal" && ok {
						t.Errorf("不應有 model.refusal：%s", raw)
					}
				})
			}
		}
	}
}

// A16：回條政策與結構驗證的組合。依回條、結構的順序回傳第一項錯誤，兩項結果都保留。
func TestRunReceiptPolicy(t *testing.T) {
	t.Parallel()
	failed := func(reason string) rudy.CheckResult { return check(rudy.VerificationFailedStatus, reason) }
	unverified := func(reason string) rudy.CheckResult { return check(rudy.Unverified, reason) }
	type outcome struct {
		receipt rudy.CheckResult
		reject  bool // 政策不接受。
	}
	disabled := outcome{unverified(rudy.ReasonReceiptDisabled), false}
	for _, tc := range []struct {
		name                string
		state               rudytest.ReceiptState
		proxy               func(*call)
		required, ifPresent outcome
	}{
		{"有效", rudytest.ReceiptValid, nil, outcome{verified, false}, outcome{verified, false}},
		{"缺少", rudytest.ReceiptMissing, nil, outcome{failed(rudy.ReasonReceiptMissing), true}, outcome{unverified(rudy.ReasonReceiptMissing), false}},
		{"竄改", rudytest.ReceiptTampered, nil, outcome{failed(rudy.ReasonReceiptInvalid), true}, outcome{failed(rudy.ReasonReceiptInvalid), true}},
		{"部分", rudytest.ReceiptValid, func(c *call) {
			if !c.taskGet() {
				c.pass()
				return
			}
			c.edit(editJSON(func(task map[string]any) {
				if artifacts, _ := task["artifacts"].([]any); len(artifacts) != 0 {
					artifact := artifacts[0].(map[string]any)
					artifact["parts"] = append(artifact["parts"].([]any), map[string]any{"text": "額外片段"})
				}
			}))
		}, outcome{failed(rudy.ReasonReceiptPartial), true}, outcome{unverified(rudy.ReasonReceiptPartial), false}},
		{"公鑰取不到", rudytest.ReceiptValid, func(c *call) {
			if c.is("/jwks.json") && c.n > 1 {
				c.send(403, `{}`)
				return
			}
			c.pass()
		}, outcome{unverified(rudy.ReasonKeysUnavailable), true}, outcome{unverified(rudy.ReasonKeysUnavailable), true}},
	} {
		for _, policy := range []rudy.ReceiptPolicy{"", rudy.ReceiptRequired, rudy.ReceiptIfPresent, rudy.ReceiptDisabled} {
			for _, match := range []bool{true, false} {
				name := tc.name + "/" + string(policy) + map[bool]string{true: "/符合", false: "/不符"}[match]
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					m := newMock(t, rudy.SourceCorgi)
					m.corgi.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Data: []byte(output)}, Receipt: tc.state})
					if tc.proxy != nil {
						m.intercept(t, tc.proxy)
					}
					m.source.ReceiptPolicy = policy
					req := request("receipt")
					want := tc.required
					switch policy {
					case rudy.ReceiptIfPresent:
						want = tc.ifPresent
					case rudy.ReceiptDisabled:
						want = disabled
					}
					shape := verified
					if !match {
						req.OutputSchema, shape = []byte(strict), mismatch
					}
					// 整體原已 failed 時保留回條原因，否則結構失敗改為 failed。
					overall := want.receipt
					if !match && overall.Status != rudy.VerificationFailedStatus {
						overall = mismatch
					}
					res, err := run(t.Context(), m.source, req, rudy.RunOptions{})
					switch {
					case want.reject:
						wantKind(t, err, rudy.VerificationFailed, want.receipt.Reason)
					case !match:
						wantKind(t, err, rudy.VerificationFailed, rudy.ReasonOutputMismatch)
					case err != nil:
						t.Errorf("政策接受的成果不應回錯誤：%v", err)
					}
					if res.Status != rudy.StatusCompleted || len(res.Data) == 0 {
						t.Errorf("應保留完成狀態與成果：%+v", res)
					}
					wantVerification(t, res.Verification, overall, shape, want.receipt)
					if (len(res.Receipt) != 0) != (tc.state != rudytest.ReceiptMissing) || m.works() != 1 {
						t.Errorf("Receipt %q，送件 %d 次", res.Receipt, m.works())
					}
				})
			}
		}
	}
}

// 直連 Agent 的政策由 Run 採用：可接受的缺回條不回錯誤。required 的拒絕由 tests/agent 驗證。
func TestRunAgentPolicy(t *testing.T) {
	t.Parallel()
	for policy, reason := range map[rudy.ReceiptPolicy]string{"": rudy.ReasonReceiptMissing,
		rudy.ReceiptIfPresent: rudy.ReasonReceiptMissing, rudy.ReceiptDisabled: rudy.ReasonReceiptDisabled} {
		m := ready(t, rudy.SourceAgent)
		m.source.ReceiptPolicy = policy
		res, err := run(context.Background(), m.source, request("policy"), rudy.RunOptions{})
		completed(t, res, err)
		receipt := check(rudy.Unverified, reason)
		wantVerification(t, res.Verification, receipt, verified, receipt)
	}
}
