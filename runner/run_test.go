package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/rudytest"
)

// 主要行為由 tests/ 的黑箱案例驗收，這裡只補計時、巢狀觀測與錯誤順序的邊界。

type seen struct{ all []rudy.Observation }

func (s *seen) Observe(_ context.Context, o rudy.Observation) { s.all = append(s.all, o) }

var request = rudy.Request{RequestID: "r", MessageID: "m", Input: rudy.Input{JSON: []byte(`{}`)}, OutputSchema: []byte(`{"type":"object"}`)}

func ignore(context.Context, rudy.Event) error { return nil }

// 串流中斷後改以查件等待，已用掉的時間須從等待期限扣除。
func TestWaitBudget(t *testing.T) {
	server := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	server.Reply(rudytest.TaskReply{Working: 1000})
	server.Fail(rudytest.Stream, rudytest.Interrupt(1))
	source := server.Source()
	source.Timeouts.Wait = time.Second
	start := time.Now()
	result, err := Runner{}.Run(t.Context(), source, request, rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error {
		time.Sleep(700 * time.Millisecond)
		return nil
	}})
	if elapsed := time.Since(start); elapsed > 1400*time.Millisecond {
		t.Fatal(elapsed)
	}
	if !errors.Is(err, rudy.Timeout) || result.Status != rudy.StatusAccepted || server.Count(rudytest.Get) == 0 || server.Count(rudytest.Cancel) != 0 {
		t.Fatalf("%+v, %v, %d queries", result, err, server.Count(rudytest.Get))
	}
}

// 回呼與憑證解析器內的 Rudy 操作各自觀測，內部重試計入 run。
func TestNestedObservation(t *testing.T) {
	inner := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	inner.Fail(rudytest.Card, rudytest.Unavailable())
	innerSource, innerSeen := inner.Source(), new(seen)
	innerSource.Runtime.Observer = innerSeen
	client, err := agent.New(innerSource)
	if err != nil {
		t.Fatal(err)
	}
	server := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	server.Reply(rudytest.TaskReply{Working: 1, Data: []byte(`{}`)})
	server.Fail(rudytest.Stream, rudytest.Interrupt(1))
	server.Fail(rudytest.Get, rudytest.Unavailable())
	source, outer := server.Source(), new(seen)
	source.Runtime.Observer = outer
	credentials := source.Runtime.Credentials
	source.Runtime.Credentials = resolver(func(ctx context.Context, ref string) (string, error) {
		if err := client.CheckConnection(ctx); err != nil {
			return "", err
		}
		return credentials.Resolve(ctx, ref)
	})
	result, err := Runner{}.Run(t.Context(), source, request, rudy.RunOptions{
		OnTask: func(ctx context.Context, _ rudy.TaskRecord) error {
			if ctx != t.Context() {
				t.Error("回呼的 context 不是呼叫端原本的")
			}
			return client.CheckConnection(ctx)
		}, OnEvent: ignore})
	if err != nil || result.Verification.Schema.Status != rudy.Verified {
		t.Fatalf("%+v, %v", result, err)
	}
	if len(outer.all) != 1 || outer.all[0].Operation != "run" || outer.all[0].Retries != 1 {
		t.Fatalf("%+v", outer.all)
	}
	// 解析器在取名片、串流與每次查件各執行一次，另有一次 OnTask。
	if want := server.Count(rudytest.Card) + server.Count(rudytest.Stream) + server.Count(rudytest.Get) + 1; len(innerSeen.all) != want || innerSeen.all[0].Retries != 1 {
		t.Fatalf("%d, want %d: %+v", len(innerSeen.all), want, innerSeen.all)
	}
}

type resolver func(context.Context, string) (string, error)

func (r resolver) Resolve(ctx context.Context, ref string) (string, error) { return r(ctx, ref) }

// 回呼自行回傳中斷類錯誤時，不可當成來源中斷而繼續等待。
func TestCallbackError(t *testing.T) {
	server := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	_, err := Runner{}.Run(t.Context(), server.Source(), request, rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { return rudy.Unavailable }})
	if err != rudy.Unavailable || server.Count(rudytest.Get) != 0 {
		t.Fatalf("%v, %d queries", err, server.Count(rudytest.Get))
	}
}

// 回條與結構都不符時先回報回條，兩項結果都保留。
func TestAcceptOrder(t *testing.T) {
	server := rudytest.NewCorgi(t)
	req := request
	req.OutputSchema = []byte(`{"required":["x"]}`)
	for _, working := range []int{0, 1} {
		server.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: working}, Receipt: rudytest.ReceiptMissing})
		req.MessageID += "x"
		result, err := Runner{}.Run(t.Context(), server.Source(), req, rudy.RunOptions{})
		var detail *rudy.Error
		if !errors.As(err, &detail) || detail.Kind != rudy.VerificationFailed || detail.SourceCode != rudy.ReasonReceiptMissing ||
			result.Status != rudy.StatusCompleted || result.Verification.Reason != rudy.ReasonReceiptMissing || result.Verification.Schema.Reason != rudy.ReasonOutputMismatch {
			t.Fatalf("%+v, %v", result.Verification, err)
		}
	}
}

// 外部 Agent 送件即完成卻沒有成果時，先保存任務再查件一次。
func TestOmittedOutput(t *testing.T) {
	const done, artifacts = `"status":{"state":"TASK_STATE_COMPLETED"}`, `,"artifacts":[{"artifactId":"a","parts":[{"data":{"x":1}}]}]`
	task := func(more string) string { return `{"id":"t",` + done + more + `}` }
	schema := request.OutputSchema
	stop := errors.New("stop")
	for name, test := range map[string]struct {
		sent, stored string // 送件與查件回覆的任務，stored 為空時查件回覆 403。
		schema       []byte
		onTask       error
		gets         int32
		data         string
		kind         error
		reason       string // 結構驗證的原因。
	}{
		"補查成功":      {task(""), task(artifacts), schema, nil, 1, `{"x":1}`, nil, ""},
		"沒有 Schema": {task(`,"artifacts":null`), task(artifacts), nil, nil, 1, `{"x":1}`, nil, ""},
		"空陣列":       {task(`,"artifacts":[ ]`), task(artifacts), schema, nil, 1, `{"x":1}`, nil, ""},
		"已有成果":      {task(artifacts), "", schema, nil, 0, `{"x":1}`, nil, ""},
		"格式錯誤":      {task(`,"artifacts":{}`), task(artifacts), schema, nil, 0, "", rudy.InvalidResponse, ""},
		"保存失敗":      {task(""), task(artifacts), nil, stop, 0, "", stop, ""},
		"查件失敗":      {task(""), "", schema, nil, 1, "", rudy.PermissionDenied, ""},
		"狀態不符":      {task(""), `{"id":"t","status":{"state":"TASK_STATE_WORKING"}}`, schema, nil, 1, "", rudy.InvalidResponse, ""},
		"仍無成果":      {task(""), task(""), nil, nil, 1, "", nil, ""},
		"仍無成果且不符":   {task(""), task(""), schema, nil, 1, "", rudy.InvalidResponse, rudy.ReasonOutputInvalid},
	} {
		for _, streaming := range []bool{false, true} {
			t.Run(name+map[bool]string{true: "/串流", false: "/送件"}[streaming], func(t *testing.T) {
				var sends, gets, saved atomic.Int32
				mux := http.NewServeMux()
				server := httptest.NewServer(mux)
				defer server.Close()
				mux.HandleFunc("GET /.well-known/agent-card.json", func(w http.ResponseWriter, _ *http.Request) {
					fmt.Fprintf(w, `{"name":"n","version":"1","capabilities":{"streaming":true},"supportedInterfaces":[{"url":%q,"protocolBinding":"HTTP+JSON","protocolVersion":"1.0"}]}`, server.URL)
				})
				mux.HandleFunc("POST /message:send", func(w http.ResponseWriter, _ *http.Request) {
					sends.Add(1)
					fmt.Fprintf(w, `{"task":%s}`, test.sent)
				})
				mux.HandleFunc("POST /message:stream", func(w http.ResponseWriter, _ *http.Request) {
					sends.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"task\":%s}\n\n", test.sent)
				})
				mux.HandleFunc("GET /tasks/t", func(w http.ResponseWriter, _ *http.Request) {
					if gets.Add(1); saved.Load() != 1 {
						t.Error("查件前沒有保存任務")
					}
					if test.stored == "" {
						w.WriteHeader(http.StatusForbidden)
					}
					fmt.Fprint(w, test.stored)
				})
				source := rudy.Source{ID: "s", Version: "1", Kind: rudy.SourceAgent, Endpoint: server.URL, Protocol: rudy.A2AHTTPJSON,
					Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{server.URL, server.URL + "/.well-known/agent-card.json"}}}
				req := request
				req.OutputSchema = test.schema
				opts := rudy.RunOptions{OnTask: func(context.Context, rudy.TaskRecord) error { saved.Add(1); return test.onTask }}
				if streaming {
					opts.OnEvent = ignore
				}
				result, err := Runner{}.Run(t.Context(), source, req, opts)
				if !errors.Is(err, test.kind) || errors.Is(err, rudy.UnknownOutcome) || sends.Load() != 1 || gets.Load() != test.gets || saved.Load() != 1 {
					t.Fatalf("%v，送件 %d，查件 %d，保存 %d", err, sends.Load(), gets.Load(), saved.Load())
				}
				if result.Status != rudy.StatusCompleted || result.TaskID != "t" || result.Task == nil || result.Task.Status != rudy.StatusCompleted ||
					string(result.Data) != test.data || result.Verification.Schema.Reason != test.reason {
					t.Fatalf("%+v", result)
				}
			})
		}
	}
}
