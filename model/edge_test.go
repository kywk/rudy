package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// 主要行為由 tests/model 的黑箱案例驗收，這裡只補相容端點與計時的邊界。

func open(t *testing.T, protocol rudy.Protocol, idle time.Duration, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	client, err := New(rudy.Source{ID: "test", Version: "1", Kind: rudy.SourceModel, Endpoint: server.URL, Protocol: protocol, Model: "m",
		Capabilities: []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityImageInput}, Timeouts: rudy.Timeouts{StreamIdle: idle},
		Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{server.URL}, Allowlist: []string{"127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func text(s string) Request { return Request{Request: rudy.Request{Input: rudy.Input{Text: s}}} }

func send(w http.ResponseWriter, data ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, d := range data {
		fmt.Fprintf(w, "data: %s\n\n", d)
	}
	w.(http.Flusher).Flush()
}

func TestGenerateEdges(t *testing.T) {
	for name, test := range map[string]struct {
		protocol rudy.Protocol
		code     int
		body     string
		kind     rudy.ErrorKind
		text     string
	}{
		"unknown finish": {rudy.ChatCompletions, 200, `{"choices":[{"finish_reason":"other","message":{"content":"par"}}]}`, rudy.InvalidResponse, "par"},
		"pending":        {rudy.Responses, 200, `{"status":"in_progress","output":[]}`, rudy.InvalidResponse, ""},
		"redirect":       {rudy.Responses, 307, ``, rudy.EndpointDenied, ""},
	} {
		t.Run(name, func(t *testing.T) {
			client := open(t, test.protocol, 0, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Location", "/other")
				w.WriteHeader(test.code)
				io.WriteString(w, test.body)
			})
			got, err := client.Generate(t.Context(), text("hi"))
			if got.Status != rudy.StatusUnknown || got.Text != test.text || !errors.Is(err, test.kind) || !errors.Is(err, rudy.UnknownOutcome) {
				t.Fatalf("status %s, text %q, err %v", got.Status, got.Text, err)
			}
		})
	}
	client := open(t, rudy.Responses, 0, func(http.ResponseWriter, *http.Request) { t.Error("不應送出") })
	req := text("hi")
	req.Attachments = []rudy.Attachment{{MediaType: "image/png"}}
	if got, err := client.Generate(t.Context(), req); got.Status != rudy.StatusNotSent || !errors.Is(err, rudy.InvalidRequest) {
		t.Fatalf("empty attachment: status %s, err %v", got.Status, err)
	}
}

func TestStreamEdges(t *testing.T) {
	const respText = `{"type":"response.output_text.delta","delta":"ok"}`
	for name, test := range map[string]struct {
		protocol rudy.Protocol
		data     []string
		status   rudy.Status
		kind     rudy.ErrorKind // 零值表示無錯誤。
		text     string
	}{
		"tool without index": {rudy.ChatCompletions, []string{`{"choices":[{"delta":{"tool_calls":[{"id":"c"}]}}]}`}, rudy.StatusUnknown, rudy.InvalidResponse, ""},
		"tool changes id": {rudy.ChatCompletions, []string{`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a"}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"b"}]}}]}`}, rudy.StatusUnknown, rudy.InvalidResponse, ""},
		"numeric error": {rudy.ChatCompletions, []string{`{"error":{"message":"secret","code":429}}`}, rudy.StatusFailed, rudy.RateLimited, ""},
		"error type":    {rudy.ChatCompletions, []string{`{"error":{"message":"secret","type":"insufficient_quota","code":null}}`}, rudy.StatusFailed, rudy.QuotaExceeded, ""},
		"error finish":  {rudy.ChatCompletions, []string{`{"error":{"message":"secret","code":"server_error"},"choices":[{"delta":{},"finish_reason":"error"}]}`}, rudy.StatusFailed, rudy.Unavailable, ""},
		"failed limit":  {rudy.Responses, []string{`{"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"secret"}}}`}, rudy.StatusFailed, rudy.RateLimited, ""},
		"broken end":    {rudy.Responses, []string{respText, `{"type":"response.completed","response":{"output":1}}`}, rudy.StatusUnknown, rudy.InvalidResponse, "ok"},
		"odd delta":     {rudy.Responses, []string{`{"type":"response.other.delta","delta":{}}`, respText, `{"type":"response.completed","response":{}}`}, rudy.StatusCompleted, 0, "ok"},
	} {
		t.Run(name, func(t *testing.T) {
			client := open(t, test.protocol, 0, func(w http.ResponseWriter, _ *http.Request) { send(w, test.data...) })
			got, err := client.Stream(t.Context(), text("hi"), nil)
			if got.Status != test.status || got.Text != test.text || errors.Is(err, rudy.UnknownOutcome) != (test.status == rudy.StatusUnknown) {
				t.Fatalf("status %s, text %q, err %v", got.Status, got.Text, err)
			}
			if test.kind == 0 && err != nil || test.kind != 0 && (!errors.Is(err, test.kind) || strings.Contains(err.Error(), "secret")) {
				t.Fatalf("err %v", err)
			}
		})
	}
}

// 自訂取消原因不得誤判為逾時。
func TestStreamCancelCause(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	client := open(t, rudy.ChatCompletions, 0, func(w http.ResponseWriter, r *http.Request) {
		send(w, `{"choices":[{"delta":{"content":"o"}}]}`)
		<-r.Context().Done()
	})
	got, err := client.Stream(ctx, text("hi"), func(context.Context, rudy.Event) error { cancel(context.DeadlineExceeded); return nil })
	if got.Status != rudy.StatusUnknown || got.Text != "o" || !errors.Is(err, context.Canceled) || errors.Is(err, rudy.Timeout) {
		t.Fatalf("status %s, err %v", got.Status, err)
	}
}

// 回呼處理時間不算閒置，保活註解則延長等待。
func TestStreamIdleExcludesCallback(t *testing.T) {
	client := open(t, rudy.ChatCompletions, 400*time.Millisecond, func(w http.ResponseWriter, _ *http.Request) {
		send(w, `{"choices":[{"delta":{"content":"o"}}]}`)
		for range 6 {
			time.Sleep(200 * time.Millisecond)
			io.WriteString(w, ": ping\n\n")
			w.(http.Flusher).Flush()
		}
		send(w, `{"choices":[{"delta":{"content":"k"},"finish_reason":"stop"}]}`)
	})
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
}
