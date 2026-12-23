package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

type resolver struct{ calls atomic.Int32 }

func (r *resolver) Resolve(context.Context, string) (string, error) {
	r.calls.Add(1)
	return "synthetic", nil
}

// open 啟動含部署前綴的模擬端點，回傳用戶端、請求計數及憑證解析器。
func open(t *testing.T, protocol rudy.Protocol, edit func(*rudy.Source), handler http.HandlerFunc) (*Client, *atomic.Int32, *resolver) {
	t.Helper()
	count, credentials := new(atomic.Int32), new(resolver)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	endpoint := server.URL + "/deploy/v1"
	source := rudy.Source{ID: "test", Version: "1", Kind: rudy.SourceModel, Endpoint: endpoint, Protocol: protocol, Model: "m",
		CredentialRef: "key", Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{endpoint}, Allowlist: []string{"127.0.0.1"}},
		Runtime: rudy.Runtime{Credentials: credentials}}
	if edit != nil {
		edit(&source)
	}
	client, err := New(source)
	if err != nil {
		t.Fatal(err)
	}
	return client, count, credentials
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "trace-1")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func text(s string) Request { return Request{Request: rudy.Request{Input: rudy.Input{Text: s}}} }

func TestGenerate(t *testing.T) {
	const (
		chat = rudy.ChatCompletions
		resp = rudy.Responses
	)
	withSchema := text("hi")
	withSchema.OutputSchema = []byte(`{"type":"object"}`)
	for name, test := range map[string]struct {
		protocol rudy.Protocol
		req      Request
		code     int
		body     string
		status   rudy.Status
		kind     rudy.ErrorKind // 零值表示無錯誤。
		source   string
		check    func(Response) bool
	}{
		"chat text": {chat, text("hi"), 200, ` {"id":"a","model":"m1","choices":[{"finish_reason":"stop","message":{"content":"ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":0}}` + "\n",
			rudy.StatusCompleted, 0, "", func(r Response) bool {
				u := r.Usage
				return r.Text == "ok" && r.ID == "a" && r.Model == "m1" && r.FinishReason == "stop" && string(r.RawOutput[:2]) == " {" &&
					*u.InputTokens.Value == 2 && *u.OutputTokens.Value == 0 && u.TotalTokens.Value == nil && u.TotalTokens.Source == rudy.Unknown &&
					r.Verification.Schema.Status == rudy.Unverified
			}},
		"chat tools": {chat, text("hi"), 200, `{"choices":[{"finish_reason":"tool_calls","message":{"content":null,"tool_calls":[{"id":"c","function":{"name":"f","arguments":"{x"}}]}}]}`,
			rudy.StatusCompleted, 0, "", func(r Response) bool { return len(r.ToolCalls) == 1 && r.ToolCalls[0] == ToolCall{"c", "f", "{x"} }},
		"chat refusal": {chat, withSchema, 200, `{"choices":[{"finish_reason":"stop","message":{"refusal":"no"}}]}`,
			rudy.StatusCompleted, 0, "", func(r Response) bool { return r.Refusal == "no" && r.Data == nil }},
		"chat length": {chat, text("hi"), 200, `{"choices":[{"finish_reason":"length","message":{"content":"par"}}]}`,
			rudy.StatusFailed, rudy.InvalidResponse, "max_output_tokens", func(r Response) bool { return r.Text == "par" }},
		"chat filter": {chat, text("hi"), 200, `{"choices":[{"finish_reason":"content_filter","message":{"content":"par"}}]}`,
			rudy.StatusFailed, rudy.InvalidResponse, "content_filter", nil},
		"chat unknown finish": {chat, text("hi"), 200, `{"choices":[{"finish_reason":"other","message":{"content":"par"}}]}`,
			rudy.StatusUnknown, rudy.InvalidResponse, "", func(r Response) bool { return r.Text == "par" }},
		"chat mistyped":  {chat, text("hi"), 200, `{"choices":[{"finish_reason":"stop","message":{"content":[1]}}]}`, rudy.StatusUnknown, rudy.InvalidResponse, "", nil},
		"chat no choice": {chat, text("hi"), 200, `{"choices":[]}`, rudy.StatusUnknown, rudy.InvalidResponse, "", nil},
		"chat data":      {chat, withSchema, 200, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"n\":1.00}"}}]}`, rudy.StatusCompleted, 0, "", func(r Response) bool { return string(r.Data) == `{"n":1.00}` }},
		"chat bad data":  {chat, withSchema, 200, `{"choices":[{"finish_reason":"stop","message":{"content":"{"}}]}`, rudy.StatusCompleted, rudy.InvalidResponse, "", func(r Response) bool { return r.Text == "{" && r.Data == nil }},
		"responses text": {resp, text("hi"), 200, `{"id":"b","status":"completed","output":[{"type":"reasoning","content":[{"type":"reasoning_text"}]},{"type":"message","content":[{"type":"output_text","text":"o"},{"type":"output_text","text":"k"}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}`,
			rudy.StatusCompleted, 0, "", func(r Response) bool {
				return r.Text == "ok" && r.ID == "b" && r.FinishReason == "completed" && *r.Usage.TotalTokens.Value == 3
			}},
		"responses tools": {resp, withSchema, 200, `{"status":"completed","output":[{"type":"function_call","id":"item","call_id":"c","name":"f","arguments":"{}"}]}`,
			rudy.StatusCompleted, 0, "", func(r Response) bool { return len(r.ToolCalls) == 1 && r.ToolCalls[0] == ToolCall{"c", "f", "{}"} }},
		"responses refusal": {resp, text("hi"), 200, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"no"}]}]}`,
			rudy.StatusCompleted, 0, "", func(r Response) bool { return r.Refusal == "no" }},
		"responses incomplete": {resp, text("hi"), 200, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"par"}]}]}`,
			rudy.StatusFailed, rudy.InvalidResponse, "max_output_tokens", func(r Response) bool { return r.Text == "par" }},
		"responses failed":       {resp, text("hi"), 200, `{"status":"failed","error":{"code":"rate_limit_exceeded","message":"secret"}}`, rudy.StatusFailed, rudy.RateLimited, "rate_limit_exceeded", nil},
		"responses failed other": {resp, text("hi"), 200, `{"status":"failed","error":{"code":"novel"}}`, rudy.StatusFailed, rudy.Unavailable, "novel", nil},
		"responses pending":      {resp, text("hi"), 200, `{"status":"in_progress","output":[]}`, rudy.StatusUnknown, rudy.InvalidResponse, "", nil},
		"quota":                  {chat, text("hi"), 429, `{"error":{"code":"insufficient_quota"}}`, rudy.StatusRejected, rudy.QuotaExceeded, "insufficient_quota", nil},
		"rejected html":          {resp, text("hi"), 400, `<html>`, rudy.StatusRejected, rudy.InvalidRequest, "", nil},
		"not implemented":        {resp, text("hi"), 501, ``, rudy.StatusRejected, rudy.UnsupportedCapability, "", nil},
		"request timeout":        {chat, text("hi"), 408, `{}`, rudy.StatusUnknown, rudy.Timeout, "", nil},
		"server error":           {resp, text("hi"), 503, `{"error":{"code":"busy"}}`, rudy.StatusUnknown, rudy.Unavailable, "busy", nil},
		"html":                   {resp, text("hi"), 200, `<html>`, rudy.StatusUnknown, rudy.InvalidResponse, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, count, _ := open(t, test.protocol, func(s *rudy.Source) { s.Capabilities = []rudy.Capability{rudy.CapabilityJSONSchema} },
				func(w http.ResponseWriter, r *http.Request) {
					want := "/deploy/v1/responses"
					if test.protocol == chat {
						want = "/deploy/v1/chat/completions"
					}
					if r.URL.Path != want || r.Header.Get("Authorization") != "Bearer synthetic" {
						t.Errorf("path %s, authorization %q", r.URL.Path, r.Header.Get("Authorization"))
					}
					reply(test.code, test.body)(w, r)
				})
			got, err := client.Generate(t.Context(), test.req)
			if got.Status != test.status || count.Load() != 1 {
				t.Fatalf("status %s, %d requests, err %v", got.Status, count.Load(), err)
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
				if !errors.Is(err, test.kind) || !errors.As(err, &detail) || detail.HTTPStatus != test.code || detail.SourceCode != test.source || detail.TraceID != "trace-1" {
					t.Fatalf("err %v, detail %+v", err, detail)
				}
			}
			if test.check != nil && !test.check(got) {
				t.Fatalf("unexpected reply %+v", got)
			}
		})
	}
}

// 送件前即可判斷的問題不得取得憑證或連線。
func TestGenerateRejectsLocally(t *testing.T) {
	client, count, credentials := open(t, rudy.Responses, func(s *rudy.Source) { s.Capabilities = []rudy.Capability{rudy.CapabilityImageInput} }, reply(200, `{}`))
	attach := func(mediaType string) rudy.Request {
		return rudy.Request{Input: rudy.Input{Text: "a"}, Attachments: []rudy.Attachment{{MediaType: mediaType}}}
	}
	for name, test := range map[string]struct {
		req  Request
		kind rudy.ErrorKind
	}{
		"schema":       {Request{Request: rudy.Request{Input: rudy.Input{Text: "a"}, OutputSchema: []byte(`{}`)}}, rudy.UnsupportedCapability},
		"pdf":          {Request{Request: attach("application/pdf")}, rudy.UnsupportedCapability},
		"audio":        {Request{Request: attach("audio/wav")}, rudy.UnsupportedCapability},
		"empty image":  {Request{Request: attach("image/png")}, rudy.InvalidRequest},
		"metadata":     {Request{Request: rudy.Request{Input: rudy.Input{Text: "a"}, Metadata: map[string]json.RawMessage{"k": nil}}}, rudy.UnsupportedCapability},
		"tools":        {Request{Request: text("a").Request, Tools: []Tool{{Name: "f"}}}, rudy.UnsupportedCapability},
		"tool results": {Request{Request: text("a").Request, Turns: []Turn{{Results: []ToolResult{{}}}}}, rudy.UnsupportedCapability},
		"no input":     {Request{}, rudy.InvalidRequest},
		"both inputs":  {Request{Request: rudy.Request{Input: rudy.Input{Text: "a", JSON: []byte(`1`)}}}, rudy.InvalidRequest},
		"invalid json": {Request{Request: rudy.Request{Input: rudy.Input{JSON: []byte(`{`)}}}, rudy.InvalidRequest},
	} {
		got, err := client.Generate(t.Context(), test.req)
		if got.Status != rudy.StatusNotSent || !errors.Is(err, test.kind) {
			t.Errorf("%s: status %s, err %v", name, got.Status, err)
		}
	}
	if got, err := client.Stream(t.Context(), text("a"), nil); got.Status != rudy.StatusNotSent || !errors.Is(err, rudy.UnsupportedCapability) {
		t.Errorf("stream: status %s, err %v", got.Status, err)
	}
	if count.Load() != 0 || credentials.calls.Load() != 0 {
		t.Fatalf("%d requests, %d credentials", count.Load(), credentials.calls.Load())
	}
}

func TestGenerateInterrupted(t *testing.T) {
	hang := func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
	check := func(t *testing.T, got Response, err error, status rudy.Status, count, want int32, targets ...error) {
		t.Helper()
		if got.Status != status || count != want || errors.Is(err, rudy.UnknownOutcome) != (status == rudy.StatusUnknown) {
			t.Fatalf("status %s, %d requests, err %v", got.Status, count, err)
		}
		for _, target := range targets {
			if !errors.Is(err, target) {
				t.Fatalf("err %v is not %v", err, target)
			}
		}
	}
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		client, count, _ := open(t, rudy.Responses, nil, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			cancel()
			<-r.Context().Done()
		})
		got, err := client.Generate(ctx, text("hi"))
		check(t, got, err, rudy.StatusUnknown, count.Load(), 1, context.Canceled)
		got, err = client.Generate(ctx, text("hi"))
		check(t, got, err, rudy.StatusNotSent, count.Load(), 1, context.Canceled)
	})
	t.Run("timeout", func(t *testing.T) {
		client, count, _ := open(t, rudy.ChatCompletions, func(s *rudy.Source) { s.Timeouts.Inference = 200 * time.Millisecond }, hang)
		got, err := client.Generate(t.Context(), text("hi"))
		check(t, got, err, rudy.StatusUnknown, count.Load(), 1, rudy.Timeout)
	})
	t.Run("truncated", func(t *testing.T) {
		client, count, _ := open(t, rudy.ChatCompletions, nil, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			reply(200, `{"choices":`)(w, r)
		})
		got, err := client.Generate(t.Context(), text("hi"))
		check(t, got, err, rudy.StatusUnknown, count.Load(), 1, rudy.Unavailable)
	})
	t.Run("redirect", func(t *testing.T) {
		client, count, _ := open(t, rudy.Responses, nil, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/other")
			reply(307, "")(w, r)
		})
		got, err := client.Generate(t.Context(), text("hi"))
		check(t, got, err, rudy.StatusUnknown, count.Load(), 1, rudy.EndpointDenied)
	})
	t.Run("refused", func(t *testing.T) {
		server := httptest.NewServer(nil)
		server.Close()
		client, count, _ := open(t, rudy.Responses, func(s *rudy.Source) {
			s.Endpoint, s.Network.PrivateHTTPEndpoints = server.URL, []string{server.URL}
		}, hang)
		got, err := client.Generate(t.Context(), text("hi"))
		check(t, got, err, rudy.StatusNotSent, count.Load(), 0, rudy.Unavailable)
	})
	// TLS 交握失敗時尚未送出請求。
	t.Run("untrusted TLS", func(t *testing.T) {
		var count atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { count.Add(1) }))
		defer server.Close()
		client, _, _ := open(t, rudy.Responses, func(s *rudy.Source) { s.Endpoint = server.URL }, hang)
		got, err := client.Generate(t.Context(), text("hi"))
		check(t, got, err, rudy.StatusNotSent, count.Load(), 0, rudy.InvalidConfig)
	})
}

func TestModels(t *testing.T) {
	const list = `{"object":"list","data":[{"id":"m","owned_by":"o"}]}`
	for name, test := range map[string]struct {
		codes []int // 依序回覆，最後一項重複使用。
		body  string
		want  int32
		kind  rudy.ErrorKind
	}{
		"ok":           {[]int{200}, list, 1, 0},
		"retry":        {[]int{503, 200}, list, 2, 0},
		"exhausted":    {[]int{503}, list, 3, rudy.Unavailable},
		"missing":      {[]int{404}, ``, 1, rudy.UnsupportedCapability},
		"no method":    {[]int{405}, ``, 1, rudy.UnsupportedCapability},
		"unauthorized": {[]int{401}, `{}`, 1, rudy.AuthenticationFailed},
		"malformed":    {[]int{200}, `{"object":"list"}`, 1, rudy.InvalidResponse},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var n atomic.Int32
			client, count, _ := open(t, rudy.Responses, nil, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/deploy/v1/models" {
					t.Errorf("%s %s", r.Method, r.URL.Path)
				}
				reply(test.codes[min(int(n.Add(1)), len(test.codes))-1], test.body)(w, r)
			})
			infos, err := client.Discover(t.Context())
			if count.Load() != test.want {
				t.Fatalf("%d requests, err %v", count.Load(), err)
			}
			if test.kind == 0 {
				if err != nil || len(infos) != 1 || infos[0] != (Info{"m", "o"}) {
					t.Fatalf("infos %v, err %v", infos, err)
				}
			} else if !errors.Is(err, test.kind) || !errors.Is(client.CheckConnection(t.Context()), test.kind) {
				t.Fatalf("err %v", err)
			}
		})
	}
}

func TestProbe(t *testing.T) {
	client, count, _ := open(t, rudy.Responses, nil, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"store":false`) {
			t.Errorf("body %s", body)
		}
		reply(200, `{"status":"completed","output":[]}`)(w, r)
	})
	if got, err := client.Probe(t.Context()); err != nil || got.Status != rudy.StatusCompleted || count.Load() != 1 {
		t.Fatalf("status %s, %d requests, err %v", got.Status, count.Load(), err)
	}
}

func TestNew(t *testing.T) {
	if _, err := New(rudy.Source{ID: "a", Version: "1", Kind: rudy.SourceAgent, Endpoint: "https://agent.invalid"}); !errors.Is(err, rudy.InvalidConfig) {
		t.Fatal(err)
	}
	client, count, credentials := open(t, rudy.Responses, func(s *rudy.Source) { s.Capabilities = []rudy.Capability{rudy.CapabilityTools} }, reply(200, `{}`))
	client.Capabilities()[0] = rudy.CapabilityStreaming
	if got := client.Capabilities(); len(got) != 1 || got[0] != rudy.CapabilityTools || count.Load() != 0 || credentials.calls.Load() != 0 {
		t.Fatalf("capabilities %v, %d requests", got, count.Load())
	}
}
