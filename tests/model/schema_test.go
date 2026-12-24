package model_test

// RU-16：專用介面的結構驗證（docs/tracking/p5-run.md）。

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

var (
	schemaMismatch = rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputMismatch}
	noUsableJSON   = rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputInvalid}
	notChecked     = rudy.CheckResult{Status: rudy.Unverified}
)

// assertSchema 核對結構驗證的結果與錯誤。模型沒有回條，通過時整體仍為 unverified。
func assertSchema(t *testing.T, resp model.Response, err error, check rudy.CheckResult, kind rudy.ErrorKind) {
	t.Helper()
	overall := notChecked
	if check.Status == rudy.VerificationFailedStatus {
		overall = check
	}
	want := rudy.Verification{Status: overall.Status, Reason: overall.Reason, Schema: check, Receipt: notChecked}
	if resp.Verification != want {
		t.Errorf("驗證 %+v，應為 %+v", resp.Verification, want)
	}
	if kind == 0 {
		if err != nil {
			t.Errorf("不應有錯誤：%v", err)
		}
		return
	}
	assertKinds(t, err, kind)
	if code := sourceError(t, err).SourceCode; code != check.Reason {
		t.Errorf("SourceCode = %q，應為 %q", code, check.Reason)
	}
	assertNoLeak(t, err, `"ok"`, "additionalProperties")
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

// 兩種操作使用相同請求。結構驗證在觀測前完成，且不重新推論。
func TestSchemaObserved(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, streaming := range []bool{false, true} {
			frames, _ := script(p, spec{text: []string{`{"ok":`, `1}`}})
			h := serve(frames...)
			if !streaming {
				h = reply(200, p.reply(answer{text: `{"ok":1}`}))
			}
			f := newFake(t, h)
			source := streamSource(f, p, rudy.CapabilityJSONSchema)
			obs := &observations{}
			source.Runtime.Observer = obs
			client := newClient(t, source)
			var resp model.Response
			var err error
			if streaming {
				resp, err = client.Stream(t.Context(), schemaRequest(), nil)
			} else {
				resp, err = client.Generate(t.Context(), schemaRequest())
			}
			assertSchema(t, resp, err, schemaMismatch, rudy.VerificationFailed)
			if f.count() != 1 || len(obs.got) != 1 || obs.got[0].Verification != rudy.VerificationFailedStatus ||
				obs.got[0].ErrorKind != rudy.VerificationFailed || !obs.got[0].Failed || obs.got[0].Status != rudy.StatusCompleted {
				t.Errorf("串流 %v：請求 %d，觀測 %+v", streaming, f.count(), obs.got)
			}
		}
	})
}

// 拒答沒有結構化成果，不驗證也不附錯誤。長度截斷不是 completed，同樣不驗證。
// 工具要求見 TestSchemaSkipsToolCalls。
func TestSchemaSkips(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for name, a := range map[string]answer{"拒答": {refusal: "合成拒答"}, "截斷": {text: `{"ok":`, cut: "max_output_tokens"}} {
			f := newFake(t, reply(200, p.reply(a)))
			resp, _, err := generate(t, newSource(f.endpoint(), p.protocol, rudy.CapabilityJSONSchema), f, schemaRequest())
			if resp.Verification.Schema != notChecked || resp.Verification.Status != rudy.Unverified {
				t.Errorf("%s：驗證 %+v", name, resp.Verification)
			}
			if name == "拒答" && err != nil {
				t.Errorf("拒答不附錯誤：%v", err)
			}
			if name == "截斷" && sourceError(t, err).SourceCode != "max_output_tokens" {
				t.Errorf("應保留原錯誤：%v", err)
			}
		}
	})
}

func TestSchemaSkipsToolCalls(t *testing.T) {
	t.Parallel()
	bodies := map[rudy.Protocol]string{
		rudy.ChatCompletions: `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"tool_calls",` +
			`"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call-1","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}`,
		rudy.Responses: `{"id":"r","object":"response","created_at":1,"model":"m","status":"completed","output":[` +
			`{"type":"function_call","id":"fc","call_id":"call-1","name":"f","arguments":"{}","status":"completed"}]}`,
	}
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, []byte(bodies[p.protocol])))
		req := schemaRequest()
		req.Tools = []model.Tool{{Name: "f", Parameters: json.RawMessage(`{"type":"object"}`)}}
		resp, _, err := generate(t, newSource(f.endpoint(), p.protocol, rudy.CapabilityJSONSchema, rudy.CapabilityTools), f, req)
		if err != nil || len(resp.ToolCalls) != 1 || resp.Status != rudy.StatusCompleted {
			t.Fatalf("%+v, %v", resp, err)
		}
		if resp.Verification.Schema != notChecked || resp.Verification.Status != rudy.Unverified {
			t.Errorf("驗證 %+v", resp.Verification)
		}
	})
}

// 已有其他錯誤時保留原錯誤，不驗證。
func TestSchemaKeepsCallbackError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("合成回呼錯誤")
	each(t, func(t *testing.T, p protocol) {
		frames, _ := script(p, spec{text: []string{`{"ok":`, `1}`}, usage: fullUsage()})
		f := newFake(t, serve(frames...))
		req := schemaRequest()
		resp, err := stream(t, f, streamSource(f, p, rudy.CapabilityJSONSchema), req,
			func(_ context.Context, e rudy.Event) error {
				if e.Kind == rudy.EventUsage {
					return sentinel
				}
				return nil
			})
		if !errors.Is(err, sentinel) || errors.Is(err, rudy.VerificationFailed) || resp.Verification.Schema != notChecked {
			t.Errorf("%+v, %v", resp.Verification, err)
		}
	})
}

// Schema 無法使用時送件前即拒絕：零連線、不取憑證。
func TestSchemaRejectedBeforeSending(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
		source := streamSource(f, p, rudy.CapabilityJSONSchema)
		creds := &resolver{}
		source.Runtime.Credentials = creds
		client := newClient(t, source)
		for name, bad := range map[string]string{
			"布林":     `true`,
			"陣列":     `[]`,
			"無法編譯":   `{"type":123}`,
			"外部參照":   `{"$ref":"` + f.endpoint() + `/schema.json"}`,
			"不認得的方言": `{"$schema":"` + f.endpoint() + `/dialect"}`,
		} {
			req := textRequest()
			req.OutputSchema = json.RawMessage(bad)
			for op, run := range map[string]func() (model.Response, error){
				"generate": func() (model.Response, error) { return client.Generate(t.Context(), req) },
				"stream":   func() (model.Response, error) { return client.Stream(t.Context(), req, nil) },
			} {
				resp, err := run()
				if !errors.Is(err, rudy.InvalidRequest) || errors.Is(err, rudy.UnknownOutcome) || resp.Status != rudy.StatusNotSent {
					t.Errorf("%s %s：%q, %v", name, op, resp.Status, err)
				}
			}
		}
		if creds.calls.Load() != 0 {
			t.Error("不得取憑證")
		}
		f.assertNoConnections(t)
	})
}
