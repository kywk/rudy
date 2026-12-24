// RU-15：完成後的成果、狀態對應與用量（A16、A18）。
package corgi_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

func TestResultStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		state  string
		status rudy.Status
		kind   rudy.ErrorKind
	}{
		{"TASK_STATE_WORKING", rudy.StatusAccepted, 0},
		{"TASK_STATE_INPUT_REQUIRED", rudy.StatusAccepted, 0},
		{completed, rudy.StatusCompleted, 0},
		{"TASK_STATE_FAILED", rudy.StatusFailed, 0},
		{"TASK_STATE_CANCELED", rudy.StatusCancelled, 0},
		{"TASK_STATE_REJECTED", rudy.StatusRejected, 0},
		{"TASK_STATE_LATER", rudy.StatusAccepted, rudy.InvalidResponse},
	} {
		t.Run(tc.state, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			g.editTask(rudytest.Get, func(task fields) {
				task["contextId"] = json.RawMessage(`"context-1"`)
				task["status"] = json.RawMessage(`{"state":"` + tc.state + `","timestamp":"2026-01-01T00:00:00Z"}`)
				if tc.state != completed {
					delete(task, "artifacts")
					delete(task, "metadata")
				}
			})
			res, err := g.get("s")
			if tc.kind == 0 && err != nil {
				t.Fatal(err)
			}
			if tc.kind != 0 {
				want(t, err, tc.kind)
			}
			wantStatus(t, res, tc.status)
			if got := string(res.Metadata["a2a.state"]); got != `"`+tc.state+`"` {
				t.Errorf("a2a.state %s", got)
			}
			if c, at := string(res.Metadata["a2a.contextId"]), string(res.Metadata["a2a.timestamp"]); c != `"context-1"` || at != `"2026-01-01T00:00:00Z"` {
				t.Errorf("a2a.contextId %s a2a.timestamp %s", c, at)
			}
			if res.TaskID != "task-1" || res.Task == nil || res.Task.TaskID != "task-1" {
				t.Errorf("%+v", res)
			}
			if tc.status != rudy.StatusCompleted {
				wantReceipt(t, res, rudy.Unverified, "")
				if g.Count(rudytest.Keys) != 1 { // 送件前的 Resolve。
					t.Error("未完成的任務取公鑰")
				}
			}
		})
	}
}

// 單一 JSON 片段的 RawOutput 是原始位元組，回條摘要可離線核對。
func TestResultSingleData(t *testing.T) {
	t.Parallel()
	const data = `{"big":9007199254740993,"dec":1.50,"z":[]}`
	g := newRig(t, dataReply(data))
	res := g.mustGet("d")
	if string(res.Data) != data || string(res.RawOutput) != data || res.Text != "" {
		t.Errorf("Data %s RawOutput %s Text %q", res.Data, res.RawOutput, res.Text)
	}
	var receipt struct{ TaskID, OutputSha256, JWS, AgentID string }
	if err := json.Unmarshal(res.Receipt, &receipt); err != nil || receipt.TaskID != "task-1" || receipt.JWS == "" {
		t.Errorf("回條 %s", res.Receipt)
	}
	wantReceipt(t, res, rudy.Verified, "")
	if res.Task.Target.AgentID != receipt.AgentID || receipt.AgentID == "" {
		t.Errorf("AgentID %q", res.Task.Target.AgentID)
	}
}

func TestResultShapes(t *testing.T) {
	t.Parallel()
	const spaced = `{ "a" : 1.0 }`
	for _, tc := range []struct {
		name      string
		artifacts string // 空字串表示沒有成果。
		text      string
		data      string
		raw       string // 空字串表示沿用 artifacts。
	}{
		{"單一 JSON 保留空白", `[{"artifactId":"a","parts":[{"data":` + spaced + `}]}]`, "", spaced, spaced},
		{"文字與 JSON", `[{"artifactId":"a","parts":[{"text":"甲"},{"data":` + spaced + `},{"text":"乙"}]}]`, "甲乙", spaced, ""},
		{"兩個成果", `[{"artifactId":"a","parts":[{"text":"甲"}]},{"artifactId":"b","parts":[{"text":"乙"}]}]`, "甲\n乙", "", ""},
		{"兩個 JSON", `[{"artifactId":"a","parts":[{"data":1},{"data":2}]}]`, "", "", ""},
		{"沒有成果", "", "狀態文字", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			g.editTask(rudytest.Get, func(task fields) {
				delete(task, "artifacts")
				if tc.artifacts != "" {
					task["artifacts"] = json.RawMessage(tc.artifacts)
				} else {
					task["status"] = json.RawMessage(`{"state":"` + completed + `","message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":"狀態文字"}]}}`)
				}
			})
			source := g.source
			source.ReceiptPolicy = rudy.ReceiptDisabled
			res, err := newClient(t, source).Get(t.Context(), g.send("s"))
			if err != nil {
				t.Fatal(err)
			}
			raw := tc.raw
			if raw == "" {
				raw = tc.artifacts
			}
			if res.Text != tc.text || string(res.Data) != tc.data || string(res.RawOutput) != raw {
				t.Errorf("Text %q Data %s RawOutput %s", res.Text, res.Data, res.RawOutput)
			}
		})
	}
}

// Send 得知任務已完成時，另查件一次作為成果。
func TestSendCompletedQueriesOnce(t *testing.T) {
	t.Parallel()
	g := newRig(t, dataReply(output))
	first := g.mustGet("done")
	res, err := g.client().Send(t.Context(), req("done"))
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, res, rudy.StatusCompleted)
	wantReceipt(t, res, rudy.Verified, "")
	if g.Count(rudytest.Get) != 2 || g.Count(rudytest.Send) != 2 {
		t.Errorf("查件 %d 送件 %d", g.Count(rudytest.Get), g.Count(rudytest.Send))
	}
	if string(res.Data) != output || string(res.RawOutput) != output || !reflect.DeepEqual(res.Receipt, first.Receipt) ||
		res.Task == nil || *res.Task != *first.Task && res.Task.Target.AgentID != first.Task.Target.AgentID {
		t.Errorf("%+v", res)
	}
}

// 該次查件失敗或尚未顯示完成時，保留 completed。
func TestSendCompletedQueryFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*rig)
		kind  rudy.ErrorKind
	}{
		{"查件失敗", func(g *rig) { g.Fail(rudytest.Get, rudytest.Forbidden()) }, rudy.PermissionDenied},
		{"尚未完成", func(g *rig) {
			g.editTask(rudytest.Get, func(task fields) {
				task["status"] = state("TASK_STATE_WORKING")
				delete(task, "artifacts")
			})
		}, rudy.InvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			g.mustGet("done")
			tc.setup(g)
			res, err := g.client().Send(t.Context(), req("done"))
			want(t, err, tc.kind)
			if unknown(err) {
				t.Error("不應含 UnknownOutcome")
			}
			wantStatus(t, res, rudy.StatusCompleted)
			wantReceipt(t, res, rudy.Unverified, "")
			if res.TaskID != "task-1" || res.Task == nil {
				t.Errorf("%+v", res)
			}
		})
	}
}

func usageOf(input, out *int64, cost, currency string) *rudytest.CorgiUsage {
	return &rudytest.CorgiUsage{ModelProfile: "profile-x", InputTokens: input, OutputTokens: out, EstimatedCost: cost, Currency: currency}
}

func TestUsage(t *testing.T) {
	t.Parallel()
	n := func(v int64) *int64 { return &v }
	tokens := func(v *int64) rudy.Measurement[int64] {
		if v == nil {
			return rudy.Measurement[int64]{Source: rudy.Unknown}
		}
		return rudy.Measurement[int64]{Value: v, Source: rudy.Reported}
	}
	money := func(amount, currency string) rudy.Measurement[rudy.Money] {
		if amount == "" {
			return rudy.Measurement[rudy.Money]{Source: rudy.Unknown}
		}
		return rudy.Measurement[rudy.Money]{Value: &rudy.Money{Amount: amount, Currency: currency}, Source: rudy.Reported}
	}
	unreadable := rudy.Usage{InputTokens: tokens(nil), OutputTokens: tokens(nil), TotalTokens: tokens(nil), Cost: money("", "")}
	of := func(in, out *int64, amount, currency string) rudy.Usage {
		return rudy.Usage{InputTokens: tokens(in), OutputTokens: tokens(out), TotalTokens: tokens(nil), Cost: money(amount, currency)}
	}
	for _, tc := range []struct {
		name  string
		usage *rudytest.CorgiUsage
		want  rudy.Usage
	}{
		{"完整", usageOf(n(12), n(34), "0.0150", "USD"), of(n(12), n(34), "0.0150", "USD")},
		{"零與未回報", usageOf(n(0), nil, "0", "EUR"), of(n(0), nil, "0", "EUR")},
		{"沒有 Token", usageOf(nil, nil, "7", "TWD"), of(nil, nil, "7", "TWD")},
		{"金額非十進位", usageOf(n(1), n(2), "1e3", "USD"), of(n(1), n(2), "", "")},
		{"幣別小寫", usageOf(n(1), n(2), "1", "usd"), of(n(1), n(2), "", "")},
		{"幣別過長", usageOf(n(1), n(2), "1", "USDT"), of(n(1), n(2), "", "")},
		{"SDK 不可讀：缺幣別", usageOf(n(1), n(2), "1", ""), unreadable},
		{"SDK 不可讀：負數", usageOf(n(-1), n(2), "1", "USD"), unreadable},
		{"沒有紀錄", nil, unreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := dataReply(output)
			r.Usage = tc.usage
			res := newRig(t, r).mustGet("u")
			if !reflect.DeepEqual(res.Usage, tc.want) {
				got, _ := json.Marshal(res.Usage)
				expect, _ := json.Marshal(tc.want)
				t.Errorf("用量 %s，應為 %s", got, expect)
			}
			var raw struct{ AttemptID, ModelProfile string }
			if tc.usage != nil {
				if err := json.Unmarshal(res.Metadata[usageURI], &raw); err != nil || raw.ModelProfile != "profile-x" || raw.AttemptID == "" {
					t.Errorf("Metadata：%s", res.Metadata[usageURI])
				}
			}
			wantReceipt(t, res, rudy.Verified, "")
		})
	}
}

func TestUsageOnlyWhenCompleted(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"TASK_STATE_FAILED", "TASK_STATE_CANCELED"} {
		r := stateReply(s, 0)
		one := int64(1)
		r.Usage = usageOf(&one, &one, "1", "USD")
		res := newRig(t, r).mustGet("u")
		if res.Usage.InputTokens.Value != nil || res.Usage.Cost.Value != nil || res.Usage.InputTokens.Source != rudy.Unknown {
			t.Errorf("%s：%+v", s, res.Usage)
		}
	}
}
