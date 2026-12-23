// 錯誤分類、結果不明、呼叫端取消、回呼失敗與送件前失敗（A06）。
package observe_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

// drop 收完請求後不回覆就斷線。
func drop(w http.ResponseWriter) {
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		conn.Close()
	}
}

func TestModelFailures(t *testing.T) {
	t.Parallel()
	respond := func(status int, code string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { modelError(w, status, code) }
	}
	cases := []struct {
		name    string
		h       func(http.ResponseWriter, *http.Request)
		status  rudy.Status
		kind    rudy.ErrorKind
		unknown bool
	}{
		{"400", respond(400, secretCode), rudy.StatusRejected, rudy.InvalidRequest, false},
		{"401", respond(401, secretCode), rudy.StatusRejected, rudy.AuthenticationFailed, false},
		{"403", respond(403, secretCode), rudy.StatusRejected, rudy.PermissionDenied, false},
		{"429", respond(429, "rate_limit_exceeded"), rudy.StatusRejected, rudy.RateLimited, false},
		{"429 額度", respond(429, "insufficient_quota"), rudy.StatusRejected, rudy.QuotaExceeded, false},
		{"500", respond(500, secretCode), rudy.StatusUnknown, rudy.Unavailable, true},
		{"504", respond(504, secretCode), rudy.StatusUnknown, rudy.Timeout, true},
		{"無法解析", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, []byte("<html>"+secretEcho)) }, rudy.StatusUnknown, rudy.InvalidResponse, true},
		{"斷線", func(w http.ResponseWriter, _ *http.Request) { drop(w) }, rudy.StatusUnknown, rudy.Unavailable, true},
	}
	eachCase(t, modelCases(), func(t *testing.T, c opCase) {
		if c.usage == "" {
			return // 只看三種推論。
		}
		for _, tc := range cases {
			var got capture
			f := newModelFake(t)
			f.hook = func(w http.ResponseWriter, r *http.Request, _ int) bool { tc.h(w, r); return true }
			source := f.source(c.protocol, &got)
			source.MaxReadRetries = new(5)
			res, err := c.run(testContext(t), source)
			if res.status != tc.status {
				t.Errorf("%s：Status=%q", tc.name, res.status)
			}
			w := c.failedExpect(tc.kind)
			w.unknown = tc.unknown
			check(t, got.one(t), source, res, err, w)
		}
	})
}

// 拒答是已完成的回覆。截斷的回覆依結果，用量照記。
func TestRefusalAndTruncation(t *testing.T) {
	t.Parallel()
	eachCase(t, modelCases(), func(t *testing.T, c opCase) {
		if c.usage == "" {
			return
		}
		for _, cut := range []bool{false, true} {
			var got capture
			f := newModelFake(t)
			f.refusal, f.cut = !cut, cut
			source := f.source(c.protocol, &got)
			res, err := c.run(testContext(t), source)
			w := c.expect()
			if cut {
				w.kind, w.unknown = kindOf(err), errors.Is(err, rudy.UnknownOutcome)
			} else if err != nil {
				t.Errorf("拒答不應回傳錯誤: %v", err)
			}
			check(t, got.one(t), source, res, err, w)
		}
	})
}

// 送件前就失敗的操作同樣觀測。
func TestRejectedBeforeSending(t *testing.T) {
	t.Parallel()
	modelCase := func(name string, kind rudy.ErrorKind, caps []rudy.Capability, edit func(*model.Request), stream bool) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got capture
			f := newModelFake(t)
			source := f.source(rudy.ChatCompletions, &got)
			source.Capabilities = caps
			req := modelRequest()
			edit(&req)
			var r model.Response
			var err error
			op := "generate"
			if stream {
				op = "stream"
				r, err = newModel(source).Stream(testContext(t), req, nil)
			} else {
				r, err = newModel(source).Generate(testContext(t), req)
			}
			res := fromResponse(r, "")
			check(t, got.one(t), source, res, err, expect{op: op, requestID: "req-1", kind: kind})
			if res.status != rudy.StatusNotSent || f.count() != 0 {
				t.Errorf("Status=%q 請求 %d 次", res.status, f.count())
			}
		})
	}
	modelCase("未宣告串流", rudy.UnsupportedCapability, nil, func(*model.Request) {}, true)
	modelCase("未宣告工具", rudy.UnsupportedCapability, nil, func(r *model.Request) {
		r.Tools = []model.Tool{{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`)}}
	}, false)
	modelCase("不支援的中繼資料", rudy.UnsupportedCapability, nil, func(r *model.Request) {
		r.Metadata = map[string]json.RawMessage{"k": json.RawMessage(`"` + secretMetadata + `"`)}
	}, false)

	t.Run("agent 缺 MessageID", func(t *testing.T) {
		t.Parallel()
		var got capture
		f := newAgentFake(t)
		source := f.source(&got)
		req := agentRequest()
		req.MessageID = ""
		r, err := newAgent(source).Send(testContext(t), req)
		res := fromResult(r, "")
		check(t, got.one(t), source, res, err, expect{op: "send", requestID: "req-1", kind: rudy.InvalidRequest})
		if res.status != rudy.StatusNotSent || f.count() != 0 {
			t.Errorf("Status=%q 請求 %d 次", res.status, f.count())
		}
	})
	t.Run("agent 名片未宣告串流", func(t *testing.T) {
		t.Parallel()
		var got capture
		f := newAgentFake(t)
		f.noStreaming = true
		source := f.source(&got)
		r, err := newAgent(source).Stream(testContext(t), agentRequest(), rudy.RunOptions{})
		res := fromResult(r, "")
		check(t, got.one(t), source, res, err, expect{op: "stream", requestID: "req-1", kind: rudy.UnsupportedCapability})
		if f.count("stream", "send") != 0 {
			t.Error("仍送件")
		}
	})
}

// 以任務紀錄呼叫時，RequestID 與 TaskID 採紀錄，SourceID 為目前來源。
func TestRecordMismatchAndRecover(t *testing.T) {
	t.Parallel()
	mismatch := func(r *rudy.TaskRecord) { r.SourceID = "other-source" }
	eachCase(t, agentCases(), func(t *testing.T, c opCase) {
		if c.requestID != "req-record" {
			return
		}
		var got capture
		f := newAgentFake(t)
		source := f.source(&got)
		record := savedRecord(source)
		mismatch(&record)
		res, err := callRecord(testContext(t), c.name, source, record)
		if err == nil {
			t.Fatal("預期紀錄不符")
		}
		w := c.expect()
		w.kind, w.unknown = kindOf(err), errors.Is(err, rudy.UnknownOutcome)
		check(t, got.one(t), source, res, err, w)
		if f.count() != 0 {
			t.Errorf("送出 %d 次", f.count())
		}
	})
	t.Run("recover 缺 TaskID", func(t *testing.T) {
		t.Parallel()
		var got capture
		f := newAgentFake(t)
		source := f.source(&got)
		record := savedRecord(source)
		record.TaskID, record.Status = "", rudy.StatusUnknown
		res, err := callRecord(testContext(t), "recover", source, record)
		w := expect{op: "recover", requestID: "req-record"}
		if err != nil {
			w.kind, w.unknown = kindOf(err), errors.Is(err, rudy.UnknownOutcome)
		}
		check(t, got.one(t), source, res, err, w)
		if f.count() != 0 {
			t.Errorf("送出 %d 次", f.count())
		}
	})
}

func callRecord(ctx context.Context, op string, source rudy.Source, record rudy.TaskRecord) (outcome, error) {
	c := newAgent(source)
	var r rudy.Result
	var err error
	switch op {
	case "get":
		r, err = c.Get(ctx, record)
	case "check_status":
		rec, err := c.CheckStatus(ctx, record)
		return outcome{status: rec.Status, taskID: rec.TaskID}, err
	case "wait":
		r, err = c.Wait(ctx, record)
	case "cancel":
		r, err = c.Cancel(ctx, record)
	case "recover":
		r, err = c.Recover(ctx, record)
	case "subscribe":
		r, err = c.Subscribe(ctx, record, nil)
	}
	return fromResult(r, ""), err
}

func TestAgentFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, op, at string
		h            func(c *call)
		kind         rudy.ErrorKind
		unknown      bool
	}{
		{"send 403", "send", "send", func(c *call) { c.fail(403) }, rudy.PermissionDenied, false},
		{"send 500", "send", "send", func(c *call) { c.fail(500) }, rudy.Unavailable, true},
		{"send 斷線", "send", "send", func(c *call) { drop(c.w) }, rudy.Unavailable, true},
		{"cancel 503", "cancel", "cancel", func(c *call) { c.fail(503) }, rudy.Unavailable, true},
		{"cancel 403", "cancel", "cancel", func(c *call) { c.fail(403) }, rudy.PermissionDenied, false},
		{"get 403", "get", "get", func(c *call) { c.fail(403) }, rudy.PermissionDenied, false},
		{"check_status 401", "check_status", "get", func(c *call) { c.fail(401) }, rudy.AuthenticationFailed, false},
		{"wait 需要輸入", "wait", "get", func(c *call) { c.ok(taskJSON(c.taskID, needsInput)) }, rudy.UnsupportedCapability, false},
		{"discover 403", "discover", "card", func(c *call) { c.fail(403) }, rudy.PermissionDenied, false},
		{"check_connection 無法解析", "check_connection", "card", func(c *call) { writeJSON(c.w, 200, []byte("<html>"+secretEcho)) }, rudy.InvalidResponse, false},
		{"stream 中斷", "stream", "stream", func(c *call) { c.events(taskEvent(working)) }, 0, false},
		{"subscribe 中斷", "subscribe", "subscribe", func(c *call) { c.events(taskEvent(working)) }, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, c := range agentCases() {
				if c.name != tc.op {
					continue
				}
				var got capture
				f := newAgentFake(t)
				f.hook = func(call *call) bool {
					if call.op != tc.at {
						return false
					}
					tc.h(call)
					return true
				}
				source := f.source(&got)
				res, err := c.run(testContext(t), source)
				if err == nil {
					t.Fatal("預期失敗")
				}
				w := c.failedExpect(tc.kind)
				w.unknown = tc.unknown
				switch {
				case tc.kind == 0: // 串流中斷：分類由實際錯誤推得，任務已受理。
					w.kind, w.unknown, w.taskID = kindOf(err), errors.Is(err, rudy.UnknownOutcome), "task-1"
				case c.requestID == "req-record":
					w.taskID = "task-1"
				}
				check(t, got.one(t), source, res, err, w)
			}
		})
	}
}

// 送出後取消：推論、送件與取消結果不明；唯讀查詢只是呼叫端取消，分類為零。
func TestCancelInFlight(t *testing.T) {
	t.Parallel()
	unknown := map[string]bool{"probe": true, "generate": true, "stream": true, "send": true, "cancel": true}
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		var got capture
		ctx, cancel := context.WithCancel(context.WithValue(testContext(t), ctxKey{}, "caller-value"))
		defer cancel()
		var source rudy.Source
		if c.protocol != "" {
			f := newModelFake(t)
			f.hook = func(_ http.ResponseWriter, r *http.Request, _ int) bool { cancel(); f.hang(r); return true }
			source = f.source(c.protocol, &got)
		} else {
			f := newAgentFake(t)
			// 串流送件停在名片之後的送件請求。
			f.hook = func(call *call) bool {
				if call.op == "card" && c.name == "stream" {
					return false
				}
				cancel()
				call.hang()
				return true
			}
			source = f.source(&got)
		}
		res, err := c.run(ctx, source)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		w := c.failedExpect(0)
		if c.requestID == "req-record" {
			w.taskID = "task-1"
		}
		isUnknown := unknown[c.name] && (c.protocol != "" || c.name != "stream" || errors.Is(err, rudy.UnknownOutcome))
		if isUnknown {
			w.kind, w.unknown = rudy.UnknownOutcome, true
		}
		if c.protocol == "" && c.name == "stream" && !isUnknown {
			t.Error("串流送出後取消且未取得任務，應為結果不明")
		}
		check(t, got.one(t), source, res, err, w)
		if s := got.all()[0]; s.value != "caller-value" || s.err != nil || s.done {
			t.Errorf("context value=%v err=%v done=%v", s.value, s.err, s.done)
		}
	})
}

// wait 在輪詢間隔中取消或逾時。
func TestWaitInterrupted(t *testing.T) {
	t.Parallel()
	for _, deadline := range []bool{false, true} {
		t.Run(fmt.Sprintf("deadline=%v", deadline), func(t *testing.T) {
			t.Parallel()
			var got capture
			f := newAgentFake(t)
			f.hook = func(c *call) bool { c.ok(taskJSON(c.taskID, working)); return true }
			source := f.source(&got)
			ctx, cancel := context.WithCancel(testContext(t))
			defer cancel()
			want := rudy.ErrorKind(0)
			if deadline {
				source.Timeouts.Wait = 400 * time.Millisecond
				want = rudy.Timeout
			} else {
				time.AfterFunc(400*time.Millisecond, cancel)
			}
			res, err := callRecord(ctx, "wait", source, savedRecord(source))
			check(t, got.one(t), source, res, err, expect{op: "wait", requestID: "req-record", taskID: "task-1", kind: want})
			if o := got.one(t); o.Status != rudy.StatusAccepted || o.Duration < 350*time.Millisecond {
				t.Errorf("Status=%q Duration=%v", o.Status, o.Duration)
			}
		})
	}
}

var errCallback = errors.New(secretCallback)

// callbacks 是回呼可能回傳的錯誤。kind 為零代表沒有 Rudy 分類。
var callbacks = []struct {
	name string
	err  error
	kind rudy.ErrorKind
}{
	{"一般錯誤", errCallback, 0},
	{"context.Canceled", context.Canceled, 0},
	{"Rudy 分類", rudy.QuotaExceeded, rudy.QuotaExceeded},
	{"Rudy Error", &rudy.Error{Kind: rudy.PermissionDenied}, rudy.PermissionDenied},
	{"包裝分類", fmt.Errorf("%s: %w", secretCallback, rudy.InvalidRequest), rudy.InvalidRequest},
}

// 串流進行中回呼失敗時結果不明；回呼自帶分類時，主要分類優先。
func TestModelCallbackFailure(t *testing.T) {
	t.Parallel()
	for _, protocol := range []rudy.Protocol{rudy.ChatCompletions, rudy.Responses} {
		for _, tc := range callbacks {
			t.Run(string(protocol)+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				var got capture
				f := newModelFake(t)
				source := f.source(protocol, &got)
				r, err := newModel(source).Stream(testContext(t), modelRequest(), func(context.Context, rudy.Event) error { return tc.err })
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v", err)
				}
				res := fromResponse(r, "")
				w := expect{op: "stream", requestID: "req-1", kind: tc.kind, usage: usageString(r.Usage)}
				if errors.Is(err, rudy.UnknownOutcome) {
					w.unknown = true
					if w.kind == 0 {
						w.kind = rudy.UnknownOutcome
					}
				}
				check(t, got.one(t), source, res, err, w)
			})
		}
	}
	t.Run("狀態已確認", func(t *testing.T) {
		t.Parallel()
		var got capture
		f := newModelFake(t)
		source := f.source(rudy.ChatCompletions, &got)
		r, err := newModel(source).Stream(testContext(t), modelRequest(), func(_ context.Context, e rudy.Event) error {
			if e.Kind == rudy.EventUsage {
				return errCallback
			}
			return nil
		})
		check(t, got.one(t), source, fromResponse(r, ""), err, expect{op: "stream", requestID: "req-1", usage: fullUsage})
		if r.Status != rudy.StatusCompleted {
			t.Errorf("Status=%q", r.Status)
		}
	})
}

func TestAgentCallbackFailure(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"OnTask", "OnEvent", "Subscribe"} {
		for _, tc := range callbacks {
			t.Run(at+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				var got capture
				f := newAgentFake(t)
				source := f.source(&got)
				fail := func(context.Context, rudy.Event) error { return tc.err }
				w := expect{op: "stream", requestID: "req-1", taskID: "task-1", kind: tc.kind}
				var r rudy.Result
				var err error
				switch at {
				case "OnTask":
					r, err = newAgent(source).Stream(testContext(t), agentRequest(), rudy.RunOptions{
						OnTask: func(context.Context, rudy.TaskRecord) error { return tc.err }})
				case "OnEvent":
					r, err = newAgent(source).Stream(testContext(t), agentRequest(), rudy.RunOptions{OnEvent: fail})
				default:
					w.op, w.requestID = "subscribe", "req-record"
					r, err = newAgent(source).Subscribe(testContext(t), savedRecord(source), fail)
				}
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v", err)
				}
				check(t, got.one(t), source, fromResult(r, ""), err, w)
			})
		}
	}
}

// 回呼 panic 時不觀測。
func TestCallbackPanicIsNotObserved(t *testing.T) {
	t.Parallel()
	boom := func(context.Context, rudy.Event) error { panic("callback-boom") }
	cases := map[string]func(t *testing.T, got *capture){
		"model stream": func(t *testing.T, got *capture) {
			newModel(newModelFake(t).source(rudy.ChatCompletions, got)).Stream(testContext(t), modelRequest(), boom)
		},
		"agent OnEvent": func(t *testing.T, got *capture) {
			newAgent(newAgentFake(t).source(got)).Stream(testContext(t), agentRequest(), rudy.RunOptions{OnEvent: boom})
		},
		"agent OnTask": func(t *testing.T, got *capture) {
			newAgent(newAgentFake(t).source(got)).Stream(testContext(t), agentRequest(), rudy.RunOptions{
				OnTask: func(context.Context, rudy.TaskRecord) error { panic("callback-boom") }})
		},
		"subscribe": func(t *testing.T, got *capture) {
			source := newAgentFake(t).source(got)
			newAgent(source).Subscribe(testContext(t), savedRecord(source), boom)
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got capture
			recovered := func() (r any) {
				defer func() { r = recover() }()
				run(t, &got)
				return nil
			}()
			if recovered != "callback-boom" {
				t.Errorf("recover = %v", recovered)
			}
			if n := len(got.all()); n != 0 {
				t.Errorf("觀測 %d 次，預期 0 次", n)
			}
		})
	}
}

// Duration 含回呼。回呼內另呼叫的公開操作各自觀測、各自計數。
func TestNestedOperationAndDuration(t *testing.T) {
	t.Parallel()
	var got capture
	f := newAgentFake(t)
	f.hook = func(c *call) bool {
		if c.op == "get" && c.n == 1 {
			c.fail(503)
			return true
		}
		return false
	}
	source := f.source(&got)
	client := newAgent(source)
	_, err := client.Stream(testContext(t), agentRequest(), rudy.RunOptions{
		OnTask: func(ctx context.Context, record rudy.TaskRecord) error {
			time.Sleep(200 * time.Millisecond)
			_, err := client.Get(ctx, record)
			return err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	all := got.all()
	if len(all) != 2 {
		t.Fatalf("觀測 %d 次，預期 2 次", len(all))
	}
	inner, outer := all[0].o, all[1].o
	if inner.Operation != "get" || inner.Retries != 1 || inner.Failed {
		t.Errorf("內層 %+v", inner)
	}
	if outer.Operation != "stream" || outer.Retries != 0 || outer.Failed || outer.Duration < 200*time.Millisecond {
		t.Errorf("外層 %+v", outer)
	}
}
