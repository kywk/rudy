// Package model_test 是 RU-08 的黑箱驗收，只依公開介面與 docs/tracking/p2.md 的行為約定。
// 全部使用合成資料與本機 httptest 伺服器。
package model_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

const (
	secretKey    = "synthetic-credential-7f3a91"
	secretPrompt = "合成業務指示-甲案"
	secretInput  = "合成業務輸入-乙案"
	secretReply  = "合成業務回覆-丙案"
	secretEcho   = "合成來源錯誤全文-丁案"
	modelName    = "synthetic-model"
)

// ---- 合成伺服器 ----

type record struct {
	method, path, query string
	header              http.Header
	body                []byte
	at                  time.Time
}

type fake struct {
	server  *httptest.Server
	conns   atomic.Int32
	release chan struct{} // 測試結束時放行仍在等待的處理器。
	mu      sync.Mutex
	records []record
}

// handler 的 n 為第幾次請求，從 1 起算。請求本文已讀完。
type handler func(w http.ResponseWriter, r *http.Request, n int, body []byte)

func newFake(t *testing.T, h handler) *fake {
	t.Helper()
	f := &fake{release: make(chan struct{})}
	f.server = httptest.NewUnstartedServer(f.handle(h))
	f.server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			f.conns.Add(1)
		}
	}
	f.server.Start()
	t.Cleanup(f.server.Close)
	t.Cleanup(func() { close(f.release) }) // Cleanup 後進先出，先放行再關閉。
	return f
}

func (f *fake) handle(h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sentinel" {
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.records = append(f.records, record{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), body, time.Now()})
		n := len(f.records)
		f.mu.Unlock()
		if h != nil {
			h(w, r, n, body)
		}
	})
}

// hang 讓處理器停住，直到用戶端斷線或測試結束。
func (f *fake) hang(r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-f.release:
	}
}

// endpoint 帶部署前綴，用來核對路徑不重複加版本。
func (f *fake) endpoint() string { return f.server.URL + "/deploy/v1" }

func (f *fake) requests() []record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.records)
}

func (f *fake) count() int { return len(f.requests()) }

// assertNoConnections 先送一個自己的哨兵請求。伺服器依序接受連線，
// 哨兵完成後，較早的連線必定已計數，總數應只有哨兵這一條。
func (f *fake) assertNoConnections(t *testing.T) {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get(f.server.URL + "/sentinel")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := f.conns.Load(); got != 1 {
		t.Errorf("預期零連線，實際多了 %d 條", got-1)
	}
}

func writeJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(body)
}

func reply(status int, body []byte) handler {
	return func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) { writeJSON(w, status, body) }
}

// ---- 來源與用戶端 ----

type resolver struct {
	calls atomic.Int32
	value func(n int) (string, error)
}

func (r *resolver) Resolve(context.Context, string) (string, error) {
	n := int(r.calls.Add(1))
	if r.value != nil {
		return r.value(n)
	}
	return secretKey, nil
}

func newSource(endpoint string, protocol rudy.Protocol, caps ...rudy.Capability) rudy.Source {
	return rudy.Source{
		ID: "synthetic", Version: "1", Kind: rudy.SourceModel,
		Endpoint: endpoint, Protocol: protocol, Model: modelName, Capabilities: caps,
		CredentialRef: "synthetic-ref",
		Network: rudy.NetworkPolicy{
			Allowlist:            []string{"127.0.0.1"},
			PrivateHTTPEndpoints: []string{endpoint},
		},
		Runtime: rudy.Runtime{Credentials: &resolver{}},
	}
}

func newClient(t *testing.T, source rudy.Source) *model.Client {
	t.Helper()
	c, err := model.New(source)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c == nil {
		t.Fatal("New 回傳 nil 用戶端")
	}
	return c
}

func textRequest() model.Request {
	return model.Request{Request: rudy.Request{Instruction: secretPrompt, Input: rudy.Input{Text: secretInput}}}
}

var allCapabilities = []rudy.Capability{
	rudy.CapabilityStreaming, rudy.CapabilityTools, rudy.CapabilityImageInput,
	rudy.CapabilityFileInput, rudy.CapabilityJSONSchema,
}

// ---- 兩種協定 ----

type usage struct{ input, output, total *int64 }

func fullUsage() *usage { return &usage{new(int64(11)), new(int64(7)), new(int64(18))} }

type answer struct {
	text    string
	refusal string
	cut     string // 空字串為正常結束，另可為 max_output_tokens、content_filter。
	usage   *usage // nil 表示來源未提供用量。
}

type protocol struct {
	name     string
	protocol rudy.Protocol
	path     string
	reply    func(answer) []byte
	// userText 取出請求中的使用者文字。
	userText func(map[string]any) string
}

var protocols = []protocol{
	{"chat", rudy.ChatCompletions, "/deploy/v1/chat/completions", chatReply, chatUserText},
	{"responses", rudy.Responses, "/deploy/v1/responses", responsesReply, responsesUserText},
}

// each 對兩種協定各跑一次子測試並平行執行。
func each(t *testing.T, run func(t *testing.T, p protocol)) {
	t.Helper()
	for _, p := range protocols {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			run(t, p)
		})
	}
}

func marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func usageMap(u *usage, in, out, total string) map[string]any {
	m := map[string]any{}
	for key, v := range map[string]*int64{in: u.input, out: u.output, total: u.total} {
		if v != nil {
			m[key] = *v
		}
	}
	return m
}

func chatReply(a answer) []byte {
	message := map[string]any{"role": "assistant", "content": a.text, "refusal": nil}
	if a.refusal != "" {
		message["content"], message["refusal"] = nil, a.refusal
	}
	finish := "stop"
	switch a.cut {
	case "max_output_tokens":
		finish = "length"
	case "content_filter":
		finish = "content_filter"
	}
	body := map[string]any{
		"id": "chatcmpl-synthetic", "object": "chat.completion", "created": 1, "model": modelName,
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
	}
	if a.usage != nil {
		body["usage"] = usageMap(a.usage, "prompt_tokens", "completion_tokens", "total_tokens")
	}
	return marshal(body)
}

func responsesReply(a answer) []byte {
	part := map[string]any{"type": "output_text", "text": a.text, "annotations": []any{}}
	if a.refusal != "" {
		part = map[string]any{"type": "refusal", "refusal": a.refusal}
	}
	body := map[string]any{
		"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName, "status": "completed",
		"output": []any{
			map[string]any{"type": "reasoning", "id": "rs_synthetic", "summary": []any{}},
			map[string]any{"type": "message", "id": "msg_synthetic", "status": "completed", "role": "assistant", "content": []any{part}},
		},
	}
	if a.cut != "" {
		body["status"] = "incomplete"
		body["incomplete_details"] = map[string]any{"reason": a.cut}
	}
	if a.usage != nil {
		body["usage"] = usageMap(a.usage, "input_tokens", "output_tokens", "total_tokens")
	}
	return marshal(body)
}

// contentText 接受字串或文字片段陣列兩種合法寫法。
func contentText(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var out strings.Builder
		for _, part := range c {
			if m, ok := part.(map[string]any); ok {
				s, _ := m["text"].(string)
				out.WriteString(s)
			}
		}
		return out.String()
	}
	return ""
}

func chatUserText(body map[string]any) string {
	messages, _ := body["messages"].([]any)
	for _, raw := range messages {
		if m, ok := raw.(map[string]any); ok && m["role"] == "user" {
			return contentText(m["content"])
		}
	}
	return ""
}

func responsesUserText(body map[string]any) string {
	if s, ok := body["input"].(string); ok {
		return s
	}
	items, _ := body["input"].([]any)
	for _, raw := range items {
		if m, ok := raw.(map[string]any); ok && m["role"] == "user" {
			return contentText(m["content"])
		}
	}
	return ""
}

func decode(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("請求本文不是 JSON 物件: %v", err)
	}
	return m
}

// ---- 斷言 ----

// assertKinds 要求 err 恰好符合列出的分類，不多不少。
func assertKinds(t *testing.T, err error, want ...rudy.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Errorf("預期分類 %v，實際沒有錯誤", want)
		return
	}
	for k := rudy.InvalidConfig; k <= rudy.UnknownOutcome; k++ {
		if got, expected := errors.Is(err, k), slices.Contains(want, k); got != expected {
			t.Errorf("errors.Is(err, %v) = %v，預期 %v", k, got, expected)
		}
	}
}

func assertStatus(t *testing.T, got, want rudy.Status) {
	t.Helper()
	if got != want {
		t.Errorf("Status = %q，預期 %q", got, want)
	}
}

func sourceError(t *testing.T, err error) *rudy.Error {
	t.Helper()
	var detail *rudy.Error
	if !errors.As(err, &detail) {
		t.Fatalf("errors.As 取不到 *rudy.Error: %v", err)
	}
	return detail
}

// assertNoLeak 走訪整條錯誤鏈，任何一層都不得帶出合成金鑰或業務文字。
func assertNoLeak(t *testing.T, err error, extra ...string) {
	t.Helper()
	secrets := append([]string{secretKey, secretPrompt, secretInput, secretReply, secretEcho}, extra...)
	var walk func(error)
	walk = func(err error) {
		if err == nil {
			return
		}
		texts := []string{err.Error()}
		if d, ok := err.(*rudy.Error); ok {
			texts = append(texts, d.Reason, d.SourceCode, d.TraceID)
		}
		for _, text := range texts {
			for _, secret := range secrets {
				if strings.Contains(text, secret) {
					t.Errorf("錯誤字串帶出敏感內容 %q（型別 %T）", secret, err)
				}
			}
		}
		switch wrapped := err.(type) {
		case interface{ Unwrap() error }:
			walk(wrapped.Unwrap())
		case interface{ Unwrap() []error }:
			for _, child := range wrapped.Unwrap() {
				walk(child)
			}
		}
	}
	walk(err)
}

func assertMeasure(t *testing.T, name string, got rudy.Measurement[int64], want *int64) {
	t.Helper()
	switch {
	case want == nil:
		if got.Value != nil || got.Source != "" && got.Source != rudy.Unknown {
			t.Errorf("%s 應為未知，實際 value=%v source=%q", name, got.Value != nil, got.Source)
		}
	case got.Value == nil:
		t.Errorf("%s 缺值，預期 %d", name, *want)
	case *got.Value != *want || got.Source != rudy.Reported:
		t.Errorf("%s = %d (%q)，預期 %d (reported)", name, *got.Value, got.Source, *want)
	}
}

func assertUsage(t *testing.T, got rudy.Usage, want *usage) {
	t.Helper()
	if want == nil {
		want = &usage{}
	}
	assertMeasure(t, "InputTokens", got.InputTokens, want.input)
	assertMeasure(t, "OutputTokens", got.OutputTokens, want.output)
	assertMeasure(t, "TotalTokens", got.TotalTokens, want.total)
	if got.Cost.Value != nil {
		t.Error("來源未回報費用，Cost 應保留未知")
	}
}
