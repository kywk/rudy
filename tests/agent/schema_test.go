// RU-16：直連 Agent 的結構驗證與回條政策（docs/tracking/p5-run.md）。
package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
)

const answerSchema = `{"type":"object","required":["answer"],"properties":{"answer":{"const":9007199254740993}}}`

var (
	notChecked    = rudy.CheckResult{Status: rudy.Unverified}
	missing       = rudy.CheckResult{Status: rudy.Unverified, Reason: rudy.ReasonReceiptMissing}
	schemaPassed  = rudy.CheckResult{Status: rudy.Verified}
	schemaFailed  = rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputMismatch}
	schemaNoValue = rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputInvalid}
)

func schemaReq() rudy.Request {
	req := newRequest()
	req.OutputSchema = json.RawMessage(answerSchema)
	return req
}

func doneTask(state string, parts ...string) string {
	return `{"id":"` + taskID + `","contextId":"ctx-synthetic","status":{"state":"` + state + `"},"artifacts":[` + artifact("a", parts...) + `]}`
}

func wantChecks(t *testing.T, res rudy.Result, overall, schema, receipt rudy.CheckResult) {
	t.Helper()
	want := rudy.Verification{Status: overall.Status, Reason: overall.Reason, Schema: schema, Receipt: receipt}
	if res.Verification != want {
		t.Errorf("驗證 %+v，應為 %+v", res.Verification, want)
	}
}

// sendOps 是兩種送件，伺服器都直接回覆 payload。
var sendOps = []struct {
	name string
	fake func(t *testing.T, b binding, payload string) *fake
	run  func(context.Context, *agent.Client, rudy.Request) (rudy.Result, error)
}{
	{"send",
		func(t *testing.T, b binding, payload string) *fake {
			f := newFake(t, b)
			f.on(func(c *call) { c.ok(payload) })
			return f
		},
		func(ctx context.Context, c *agent.Client, req rudy.Request) (rudy.Result, error) {
			return c.Send(ctx, req)
		}},
	{"stream",
		func(t *testing.T, b binding, payload string) *fake { return newStreamFake(t, b, emit(payload)) },
		func(ctx context.Context, c *agent.Client, req rudy.Request) (rudy.Result, error) {
			return c.Stream(ctx, req, rudy.RunOptions{})
		}},
}

func TestSchemaOnSend(t *testing.T) {
	t.Parallel()
	const completed = "TASK_STATE_COMPLETED"
	good := `{"data":{"answer":9007199254740993}}`
	task := func(state string, parts ...string) string { return `{"task":` + doneTask(state, parts...) + `}` }
	message := func(part string) string {
		return `{"message":{"messageId":"r","role":"ROLE_AGENT","parts":[` + part + `]}}`
	}
	for _, tc := range []struct {
		name    string
		payload string
		status  rudy.Status
		check   rudy.CheckResult
		kind    rudy.ErrorKind
		data    string
	}{
		{"符合", task(completed, good), rudy.StatusCompleted, schemaPassed, 0, `{"answer":9007199254740993}`},
		{"大整數差一", task(completed, `{"data":{"answer":9007199254740992}}`), rudy.StatusCompleted, schemaFailed, rudy.VerificationFailed, `{"answer":9007199254740992}`},
		{"文字為有效 JSON", task(completed, textPart(`{\"answer\":9007199254740993}`)), rudy.StatusCompleted, schemaPassed, 0, `{"answer":9007199254740993}`},
		{"文字不是 JSON", task(completed, textPart("synthetic")), rudy.StatusCompleted, schemaNoValue, rudy.InvalidResponse, ""},
		{"立即訊息", message(good), rudy.StatusCompleted, schemaPassed, 0, `{"answer":9007199254740993}`},
		{"立即訊息不符", message(`{"data":{}}`), rudy.StatusCompleted, schemaFailed, rudy.VerificationFailed, `{}`},
		{"失敗任務", task("TASK_STATE_FAILED", `{"data":{}}`), rudy.StatusFailed, notChecked, 0, `{}`},
	} {
		for _, op := range sendOps {
			t.Run(tc.name+"/"+op.name, func(t *testing.T) {
				each(t, func(t *testing.T, b binding) {
					f := op.fake(t, b, tc.payload)
					res, err := op.run(testContext(t), newClient(t, f.source()), schemaReq())
					assertStatus(t, res.Status, tc.status)
					receipt, overall := missing, missing
					if tc.status != rudy.StatusCompleted {
						receipt, overall = notChecked, notChecked
					}
					if tc.check.Status == rudy.VerificationFailedStatus {
						overall = tc.check
					}
					wantChecks(t, res, overall, tc.check, receipt)
					if tc.kind == 0 {
						if err != nil {
							t.Errorf("不應有錯誤：%v", err)
						}
					} else {
						assertKinds(t, err, tc.kind)
						if code := sourceError(t, err).SourceCode; code != tc.check.Reason {
							t.Errorf("SourceCode = %q", code)
						}
						assertNoLeak(t, err, "answer", "9007199254740993")
					}
					if tc.data != "" && string(res.Data) != tc.data {
						t.Errorf("Data = %q，應為 %q", res.Data, tc.data)
					}
					if n := len(f.ops(opSend, opStream, opGet)); n != 1 {
						t.Errorf("送件與查件 %d 次", n)
					}
				})
			})
		}
	}
}

// 已有其他錯誤時保留原錯誤，不驗證。
func TestSchemaKeepsCallbackError(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newStreamFake(t, b, emit(`{"task":`+doneTask("TASK_STATE_COMPLETED", `{"data":{}}`)+`}`))
		sentinel := errors.New("synthetic callback")
		res, err := newClient(t, f.source()).Stream(testContext(t), schemaReq(),
			rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { return sentinel }})
		if !errors.Is(err, sentinel) || errors.Is(err, rudy.VerificationFailed) || res.Verification.Schema != notChecked {
			t.Errorf("%+v, %v", res.Verification, err)
		}
	})
}

type observations struct {
	mu  sync.Mutex
	got []rudy.Observation
}

func (o *observations) Observe(_ context.Context, ob rudy.Observation) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.got = append(o.got, ob)
}

// 結構驗證在觀測前完成。
func TestSchemaObserved(t *testing.T) {
	t.Parallel()
	for _, op := range sendOps {
		t.Run(op.name, func(t *testing.T) {
			f := op.fake(t, httpJSON, `{"task":`+doneTask("TASK_STATE_COMPLETED", `{"data":{}}`)+`}`)
			source, obs := f.source(), &observations{}
			source.Runtime.Observer = obs
			op.run(testContext(t), newClient(t, source), schemaReq())
			if len(obs.got) != 1 || obs.got[0].Verification != rudy.VerificationFailedStatus ||
				obs.got[0].ErrorKind != rudy.VerificationFailed || !obs.got[0].Failed || obs.got[0].Status != rudy.StatusCompleted {
				t.Errorf("%+v", obs.got)
			}
		})
	}
}

// Schema 無法使用時零連線、不取憑證。
func TestSchemaRejectedBeforeSending(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		client := newClient(t, source)
		for _, bad := range []string{`true`, `{"type":123}`, `{"$ref":"` + f.endpoint() + `/schema.json"}`, `{"$schema":"` + f.endpoint() + `"}`} {
			req := newRequest()
			req.OutputSchema = json.RawMessage(bad)
			for _, op := range sendOps {
				res, err := op.run(testContext(t), client, req)
				if !errors.Is(err, rudy.InvalidRequest) || errors.Is(err, rudy.UnknownOutcome) || res.Status != rudy.StatusNotSent {
					t.Errorf("%s %s：%q, %v", bad, op.name, res.Status, err)
				}
			}
		}
		if creds(source).total() != 0 {
			t.Error("不得取憑證")
		}
		f.assertNoConnections(t)
	})
}

// A16：政策為 required 時無法驗證直連 Agent，送件前拒絕。
func TestReceiptRequiredRefusesSend(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, protocol := range []rudy.Protocol{b.protocol, ""} {
			f := newFake(t, b)
			source := f.source()
			source.Protocol, source.ReceiptPolicy = protocol, rudy.ReceiptRequired
			client := newClient(t, source)
			for _, op := range sendOps {
				res, err := op.run(testContext(t), client, newRequest())
				assertKinds(t, err, rudy.UnsupportedCapability)
				if res.Status != rudy.StatusNotSent || res.Task != nil {
					t.Errorf("%s：%+v", op.name, res)
				}
			}
			f.assertNoConnections(t)
		}
	})
}

// completed 的結果依政策標示，整體與回條相同，不附錯誤。
func TestReceiptPolicyLabels(t *testing.T) {
	t.Parallel()
	disabled := rudy.CheckResult{Status: rudy.Unverified, Reason: rudy.ReasonReceiptDisabled}
	for policy, want := range map[rudy.ReceiptPolicy]rudy.CheckResult{"": missing, rudy.ReceiptIfPresent: missing, rudy.ReceiptDisabled: disabled} {
		for _, op := range sendOps {
			for state, label := range map[string]rudy.CheckResult{"TASK_STATE_COMPLETED": want, "TASK_STATE_FAILED": notChecked, "TASK_STATE_WORKING": notChecked} {
				if op.name == "stream" && state == "TASK_STATE_WORKING" {
					continue // 串流不會以執行中結束。
				}
				t.Run(string(policy)+"/"+op.name+"/"+state, func(t *testing.T) {
					f := op.fake(t, httpJSON, `{"task":`+doneTask(state, textPart("synthetic"))+`}`)
					source := f.source()
					source.ReceiptPolicy = policy
					res, err := op.run(testContext(t), newClient(t, source), newRequest())
					if err != nil {
						t.Fatal(err)
					}
					wantChecks(t, res, label, notChecked, label)
				})
			}
		}
	}
}

// 查回先前送出的任務而目前政策為 required 時標示 failed，不附錯誤。
func TestReceiptRequiredOnExistingTask(t *testing.T) {
	t.Parallel()
	failed := rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonReceiptMissing}
	each(t, func(t *testing.T, b binding) {
		f := newStreamFake(t, b, nil)
		f.on(func(c *call) {
			if c.op == opSubscribe {
				c.stream().send(`{"task":` + doneTask("TASK_STATE_COMPLETED", textPart("synthetic")) + `}`)
				return
			}
			c.ok(doneTask("TASK_STATE_COMPLETED", textPart("synthetic")))
		})
		source := f.source()
		source.ReceiptPolicy = rudy.ReceiptRequired
		client := newClient(t, source)
		record := savedRecord(source, rudy.StatusAccepted)
		for name, run := range map[string]func() (rudy.Result, error){
			"get":       func() (rudy.Result, error) { return client.Get(testContext(t), record) },
			"wait":      func() (rudy.Result, error) { return client.Wait(testContext(t), record) },
			"recover":   func() (rudy.Result, error) { return client.Recover(testContext(t), record) },
			"subscribe": func() (rudy.Result, error) { return client.Subscribe(testContext(t), record, nil) },
		} {
			res, err := run()
			if err != nil || res.Status != rudy.StatusCompleted {
				t.Errorf("%s：%+v, %v", name, res, err)
				continue
			}
			wantChecks(t, res, failed, notChecked, failed)
		}
	})
}
