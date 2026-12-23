package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

func streaming(s *rudy.Source) {
	s.Capabilities = []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityJSONSchema}
}

// sse 送出各筆資料後執行 after，nil 表示正常結束。
func sse(after func(http.ResponseWriter, *http.Request), data ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "trace-1")
		for _, d := range data {
			fmt.Fprintf(w, "data: %s\n\n", d)
		}
		w.(http.Flusher).Flush()
		if after != nil {
			after(w, r)
		}
	}
}

func hang(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func abort(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

const (
	chatText  = `{"id":"a","model":"m1","choices":[{"index":0,"delta":{"role":"assistant","content":"o"}}]}`
	chatStop  = `{"choices":[{"index":0,"delta":{"content":"k"},"finish_reason":"stop"}]}`
	chatUsage = `{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":0}}`
	respText  = `{"type":"response.output_text.delta","output_index":0,"delta":"ok"}`
)

func TestStream(t *testing.T) {
	const (
		chat = rudy.ChatCompletions
		resp = rudy.Responses
	)
	calls := []ToolCall{{"c0", "f", `{"a":1}`}, {"c1", "g", `{}`}}
	withSchema := text("hi")
	withSchema.OutputSchema = []byte(`{}`)
	for name, test := range map[string]struct {
		protocol rudy.Protocol
		req      Request
		after    func(http.ResponseWriter, *http.Request)
		data     []string
		events   string // 依序的事件種類。
		status   rudy.Status
		kind     rudy.ErrorKind
		source   string
		check    func(Response) bool
	}{
		"chat text": {chat, text("hi"), nil, []string{chatText, chatStop, chatUsage, "[DONE]"}, "text_delta text_delta usage", rudy.StatusCompleted, 0, "",
			func(r Response) bool {
				return r.Text == "ok" && r.ID == "a" && r.Model == "m1" && r.FinishReason == "stop" && r.RawOutput == nil &&
					*r.Usage.InputTokens.Value == 2 && r.Usage.TotalTokens.Source == rudy.Unknown
			}},
		"chat tools": {chat, text("hi"), nil, []string{
			`{"choices":[{"delta":{"role":"assistant","content":null}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c1","function":{"name":"g","arguments":""}},{"index":0,"id":"c0","function":{"name":"f","arguments":"{\"a\""}}]}}]}`,
			`{"choices":[{"delta":{"content":"x","tool_calls":[{"index":0,"id":"c0","function":{"arguments":":1}"}},{"index":1,"function":{"arguments":"{}"}}]}}],"usage":{"total_tokens":1}}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		}, "protocol tool_call_delta tool_call_delta text_delta tool_call_delta tool_call_delta usage protocol", rudy.StatusCompleted, 0, "",
			func(r Response) bool { return r.Text == "x" && reflect.DeepEqual(r.ToolCalls, calls) }},
		"chat refusal": {chat, withSchema, nil, []string{`{"choices":[{"delta":{"refusal":"no"},"finish_reason":"stop"}]}`}, "protocol", rudy.StatusCompleted, 0, "",
			func(r Response) bool { return r.Refusal == "no" && r.Data == nil }},
		"chat data": {chat, withSchema, nil, []string{`{"choices":[{"delta":{"content":"{}"},"finish_reason":"stop"}]}`}, "text_delta", rudy.StatusCompleted, 0, "",
			func(r Response) bool { return string(r.Data) == "{}" }},
		"chat bad data": {chat, withSchema, nil, []string{chatStop}, "text_delta", rudy.StatusCompleted, rudy.InvalidResponse, "", nil},
		"chat length": {chat, text("hi"), nil, []string{`{"choices":[{"delta":{"content":"par"},"finish_reason":"length"}]}`, chatUsage}, "text_delta usage", rudy.StatusFailed, rudy.InvalidResponse, "max_output_tokens",
			func(r Response) bool { return r.Text == "par" }},
		"chat EOF":            {chat, text("hi"), nil, []string{chatText}, "text_delta", rudy.StatusUnknown, rudy.InvalidResponse, "", func(r Response) bool { return r.Text == "o" }},
		"chat done only":      {chat, text("hi"), nil, []string{chatText, "[DONE]"}, "text_delta", rudy.StatusUnknown, rudy.InvalidResponse, "", nil},
		"chat cut":            {chat, text("hi"), abort, []string{chatText}, "text_delta", rudy.StatusUnknown, rudy.Unavailable, "-", func(r Response) bool { return r.Text == "o" }},
		"chat cut after stop": {chat, text("hi"), abort, []string{chatText, chatStop}, "text_delta text_delta", rudy.StatusCompleted, rudy.Unavailable, "-", func(r Response) bool { return r.Text == "ok" }},
		"chat idle":           {chat, text("hi"), hang, []string{chatText}, "text_delta", rudy.StatusUnknown, rudy.Timeout, "-", func(r Response) bool { return r.Text == "o" }},
		"chat mistyped":       {chat, text("hi"), nil, []string{chatText, `{"choices":[{"delta":{"content":1}}]}`}, "text_delta", rudy.StatusUnknown, rudy.InvalidResponse, "", nil},
		"chat no tool index":  {chat, text("hi"), nil, []string{`{"choices":[{"delta":{"tool_calls":[{"id":"c"}]}}]}`}, "", rudy.StatusUnknown, rudy.InvalidResponse, "", nil},
		"chat error": {chat, text("hi"), nil, []string{chatText, `{"error":{"message":"secret","type":"x","code":429}}`}, "text_delta protocol", rudy.StatusFailed, rudy.RateLimited, "429",
			func(r Response) bool { return r.Text == "o" }},
		"chat error reason": {chat, text("hi"), nil, []string{`{"error":{"message":"secret","code":"server_error"},"choices":[{"delta":{"content":""},"finish_reason":"error"}]}`}, "protocol", rudy.StatusFailed, rudy.Unavailable, "server_error", nil},
		"chat error type":   {chat, text("hi"), nil, []string{`{"error":{"message":"secret","type":"insufficient_quota","code":null}}`}, "protocol", rudy.StatusFailed, rudy.QuotaExceeded, "insufficient_quota", nil},

		"responses text": {resp, text("hi"), hang, []string{
			`{"type":"response.created","response":{"id":"b","model":"m2","status":"in_progress"}}`, respText,
			`{"type":"response.completed","response":{"id":"b", "status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"total_tokens":3}}}`,
		}, "protocol text_delta usage", rudy.StatusCompleted, 0, "", func(r Response) bool {
			return r.Text == "ok" && r.ID == "b" && r.Model == "m2" && r.FinishReason == "completed" && *r.Usage.TotalTokens.Value == 3 && strings.HasPrefix(string(r.RawOutput), `{"id":"b", `)
		}},
		"responses tools without output": {resp, text("hi"), nil, []string{
			`{"type":"response.output_item.added","output_index":3,"item":{"type":"function_call","id":"item","call_id":"c1","name":"g","arguments":""}}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"item","call_id":"c0","name":"f","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"a\""}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"delta":":1}"}`,
			`{"type":"response.function_call_arguments.done","output_index":1,"arguments":"{\"a\":1}"}`,
			`{"type":"response.output_item.done","output_index":3,"item":{"type":"function_call","call_id":"c1","name":"g","arguments":"{}"}}`,
			`{"type":"response.completed","response":{"status":"completed","output":[]}}`,
		}, "tool_call_delta tool_call_delta tool_call_delta tool_call_delta protocol tool_call_delta protocol", rudy.StatusCompleted, 0, "",
			func(r Response) bool { return reflect.DeepEqual(r.ToolCalls, calls) }},
		"responses refusal": {resp, text("hi"), nil, []string{`{"type":"response.refusal.delta","delta":"no"}`, `{"type":"response.completed","response":{"status":"completed"}}`}, "protocol protocol", rudy.StatusCompleted, 0, "",
			func(r Response) bool { return r.Refusal == "no" }},
		"responses incomplete": {resp, text("hi"), nil, []string{respText, `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`}, "text_delta protocol",
			rudy.StatusFailed, rudy.InvalidResponse, "max_output_tokens", func(r Response) bool { return r.Text == "ok" }},
		"responses failed": {resp, text("hi"), nil, []string{respText, `{"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"secret"},"output":[]}}`}, "text_delta protocol",
			rudy.StatusFailed, rudy.RateLimited, "rate_limit_exceeded", func(r Response) bool { return r.Text == "ok" }},
		"responses error": {resp, text("hi"), nil, []string{respText, `{"type":"error","code":"insufficient_quota","message":"secret"}`}, "text_delta protocol",
			rudy.StatusFailed, rudy.QuotaExceeded, "insufficient_quota", func(r Response) bool { return r.Text == "ok" }},
		"responses broken end": {resp, text("hi"), nil, []string{respText, `{"type":"response.completed","response":{"output":1}}`}, "text_delta protocol", rudy.StatusUnknown, rudy.InvalidResponse, "", func(r Response) bool { return r.Text == "ok" }},
		"responses EOF":        {resp, text("hi"), nil, []string{respText}, "text_delta", rudy.StatusUnknown, rudy.InvalidResponse, "", func(r Response) bool { return r.Text == "ok" }},
		"responses odd delta":  {resp, text("hi"), nil, []string{`{"type":"response.other.delta","delta":{}}`, `{"type":"response.completed","response":{"output":[]}}`}, "protocol protocol", rudy.StatusCompleted, 0, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, count, _ := open(t, test.protocol, func(s *rudy.Source) {
				streaming(s)
				if strings.HasSuffix(name, "idle") {
					s.Timeouts.StreamIdle = 300 * time.Millisecond
				}
			}, sse(test.after, test.data...))
			req := test.req
			req.RequestID = "r"
			var kinds []string
			got, err := client.Stream(t.Context(), req, func(_ context.Context, e rudy.Event) error {
				kinds = append(kinds, string(e.Kind))
				if e.RequestID != "r" || !strings.Contains("\n"+strings.Join(test.data, "\n")+"\n", "\n"+string(e.Raw)+"\n") || (e.ProtocolEvent == "") != (test.protocol == chat) {
					t.Errorf("event %+v, raw %q", e, e.Raw)
				}
				return nil
			})
			if got.Status != test.status || count.Load() != 1 || strings.Join(kinds, " ") != test.events {
				t.Fatalf("status %s, %d requests, events %v, err %v", got.Status, count.Load(), kinds, err)
			}
			if errors.Is(err, rudy.UnknownOutcome) != (test.status == rudy.StatusUnknown) {
				t.Fatalf("status %s, err %v", got.Status, err)
			}
			if test.kind == 0 {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var detail *rudy.Error
				if !errors.Is(err, test.kind) || !errors.As(err, &detail) || strings.Contains(err.Error(), "secret") {
					t.Fatalf("err %v", err)
				}
				// "-" 表示連線問題，沒有來源代碼。
				if test.source != "-" && (detail.SourceCode != test.source || detail.TraceID != "trace-1") {
					t.Fatalf("detail %+v", detail)
				}
			}
			if test.check != nil && !test.check(got) {
				t.Fatalf("unexpected reply %+v", got)
			}
		})
	}
}

func TestStreamRequest(t *testing.T) {
	for protocol, want := range map[rudy.Protocol][]string{
		rudy.ChatCompletions: {`"stream":true`, `"include_usage":true`},
		rudy.Responses:       {`"stream":true`, `"store":false`},
	} {
		client, count, _ := open(t, protocol, streaming, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			for _, s := range want {
				if !strings.Contains(string(body), s) {
					t.Errorf("%s: body %s", protocol, body)
				}
			}
			reply(429, `{"error":{"code":"busy","message":"secret"}}`)(w, r)
		})
		got, err := client.Stream(t.Context(), text("hi"), nil)
		if got.Status != rudy.StatusRejected || !errors.Is(err, rudy.RateLimited) || errors.Is(err, rudy.UnknownOutcome) || count.Load() != 1 {
			t.Fatalf("status %s, %d requests, err %v", got.Status, count.Load(), err)
		}
	}
}

func TestStreamCallback(t *testing.T) {
	failed := errors.New("callback")
	t.Run("before end", func(t *testing.T) {
		client, _, _ := open(t, rudy.ChatCompletions, streaming, sse(hang, chatText))
		got, err := client.Stream(t.Context(), text("hi"), func(context.Context, rudy.Event) error { return failed })
		if got.Status != rudy.StatusUnknown || got.Text != "o" || !errors.Is(err, failed) || !errors.Is(err, rudy.UnknownOutcome) || errors.Is(err, rudy.InvalidResponse) {
			t.Fatalf("status %s, err %v", got.Status, err)
		}
	})
	t.Run("after end", func(t *testing.T) {
		client, _, _ := open(t, rudy.ChatCompletions, streaming, sse(hang, chatText, chatStop, chatUsage))
		got, err := client.Stream(t.Context(), text("hi"), func(_ context.Context, e rudy.Event) error {
			if e.Kind == rudy.EventUsage {
				return failed
			}
			return nil
		})
		if got.Status != rudy.StatusCompleted || got.Text != "ok" || !errors.Is(err, failed) || errors.Is(err, rudy.UnknownOutcome) {
			t.Fatalf("status %s, err %v", got.Status, err)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		client, _, _ := open(t, rudy.Responses, streaming, sse(hang, respText))
		// 自訂取消原因不得誤判為逾時。
		got, err := client.Stream(ctx, text("hi"), func(context.Context, rudy.Event) error { cancel(context.DeadlineExceeded); return nil })
		if got.Status != rudy.StatusUnknown || got.Text != "ok" || !errors.Is(err, context.Canceled) || !errors.Is(err, rudy.UnknownOutcome) || errors.Is(err, rudy.Timeout) {
			t.Fatalf("status %s, err %v", got.Status, err)
		}
	})
	t.Run("overall deadline", func(t *testing.T) {
		client, _, _ := open(t, rudy.Responses, func(s *rudy.Source) { streaming(s); s.Timeouts.Inference = 300 * time.Millisecond }, sse(hang, respText))
		got, err := client.Stream(t.Context(), text("hi"), func(ctx context.Context, _ rudy.Event) error { <-ctx.Done(); return ctx.Err() })
		if got.Status != rudy.StatusUnknown || !errors.Is(err, rudy.Timeout) || !errors.Is(err, rudy.UnknownOutcome) {
			t.Fatalf("status %s, err %v", got.Status, err)
		}
	})
	// 回呼處理時間不算閒置，保活註解則延長等待。
	t.Run("not idle", func(t *testing.T) {
		client, _, _ := open(t, rudy.ChatCompletions, func(s *rudy.Source) { streaming(s); s.Timeouts.StreamIdle = 400 * time.Millisecond },
			sse(func(w http.ResponseWriter, _ *http.Request) {
				for range 6 {
					time.Sleep(200 * time.Millisecond)
					io.WriteString(w, ": ping\n\n")
					w.(http.Flusher).Flush()
				}
				fmt.Fprintf(w, "data: %s\n\n", chatStop)
			}, chatText))
		first := true
		got, err := client.Stream(t.Context(), text("hi"), func(context.Context, rudy.Event) error {
			if first {
				first = false
				time.Sleep(600 * time.Millisecond)
			}
			return nil
		})
		if err != nil || got.Text != "ok" {
			t.Fatalf("status %s, err %v", got.Status, err)
		}
	})
}
