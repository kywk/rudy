// Package observe_test 是 RU-17 的黑箱驗收，只依公開介面與 docs/tracking/p5.md 的觀測約定。
// 全部使用合成資料與本機 httptest 伺服器。
package observe_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// 植入的辨識字一律帶 zzsec，任何觀測輸出都不得出現（A19）。
const (
	secretPrefix      = "zzsec"
	secretInstruction = "zzsec-instruction"
	secretInput       = "zzsec-input"
	secretAttachment  = "zzsec-attachment"
	secretFileName    = "zzsec-filename"
	secretMetadata    = "zzsec-metadata"
	secretHeader      = "zzsec-header"
	secretKey         = "zzsec-credential"
	secretOutput      = "zzsec-output"
	secretArgs        = "zzsec-toolargs"
	secretEcho        = "zzsec-errorbody"
	secretCode        = "zzsec_errorcode"
	secretTrace       = "zzsec-trace"
	secretCallback    = "zzsec-callback"
	secretPath        = "zzsec-url"

	modelName = "synthetic-model"
	credRef   = "synthetic-ref"
)

// ---- 觀測收集 ----

type ctxKey struct{}

type seen struct {
	o     rudy.Observation
	value any
	err   error
	done  bool
	gid   string
}

type capture struct {
	mu   sync.Mutex
	list []seen
}

func (c *capture) Observe(ctx context.Context, o rudy.Observation) {
	s := seen{o: o, value: ctx.Value(ctxKey{}), err: ctx.Err(), gid: goid()}
	select {
	case <-ctx.Done():
		s.done = true
	default:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, s)
}

func (c *capture) all() []seen {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.list)
}

// one 要求恰好觀測一次。
func (c *capture) one(t *testing.T) rudy.Observation {
	t.Helper()
	all := c.all()
	if len(all) != 1 {
		t.Fatalf("觀測 %d 次，預期 1 次：%+v", len(all), all)
	}
	return all[0].o
}

type observerFunc func(context.Context, rudy.Observation)

func (f observerFunc) Observe(ctx context.Context, o rudy.Observation) { f(ctx, o) }

type resolverFunc func() (string, error)

func (f resolverFunc) Resolve(context.Context, string) (string, error) { return f() }

func goid() string {
	buf := make([]byte, 64)
	return strings.Fields(string(buf[:runtime.Stack(buf, false)]))[1]
}

// ---- 用量表示 ----

func measure[T any](m rudy.Measurement[T]) string {
	if m.Value == nil {
		return "-/" + string(m.Source)
	}
	return fmt.Sprintf("%v/%s", *m.Value, m.Source)
}

func usageString(u rudy.Usage) string {
	return "in=" + measure(u.InputTokens) + " out=" + measure(u.OutputTokens) +
		" total=" + measure(u.TotalTokens) + " cost=" + measure(u.Cost)
}

const (
	noUsage   = "in=-/unknown out=-/unknown total=-/unknown cost=-/unknown"
	fullUsage = "in=11/reported out=7/reported total=18/reported cost=-/unknown"
)

// ---- 斷言 ----

type outcome struct {
	status       rudy.Status
	verification rudy.VerificationStatus
	taskID       string
	usage        rudy.Usage
	dump         string // 回傳值全文，用來比較停用與啟用觀測。
}

type expect struct {
	op, requestID, taskID string
	kind                  rudy.ErrorKind
	unknown               bool
	retries               int
	usage                 string // 空字串代表全部未知。
}

// kindOf 依約定由錯誤推出 ErrorKind：主要分類優先，UnknownOutcome 殿後。
func kindOf(err error) rudy.ErrorKind {
	var detail *rudy.Error
	if errors.As(err, &detail) && detail.Kind != 0 && detail.Kind != rudy.UnknownOutcome {
		return detail.Kind
	}
	for k := rudy.InvalidConfig; k <= rudy.UnknownOutcome; k++ {
		if errors.Is(err, k) {
			return k
		}
	}
	return 0
}

func check(t *testing.T, o rudy.Observation, source rudy.Source, res outcome, err error, w expect) {
	t.Helper()
	if w.usage == "" {
		w.usage = noUsage
	}
	got := fmt.Sprintf("op=%s request=%s task=%s source=%s kind=%s status=%s verification=%s failed=%v error=%d unknown=%v retries=%d usage=[%s]",
		o.Operation, o.RequestID, o.TaskID, o.SourceID, o.Kind, o.Status, o.Verification, o.Failed, o.ErrorKind, o.OutcomeUnknown, o.Retries, usageString(o.Usage))
	want := fmt.Sprintf("op=%s request=%s task=%s source=%s kind=%s status=%s verification=%s failed=%v error=%d unknown=%v retries=%d usage=[%s]",
		w.op, w.requestID, w.taskID, source.ID, source.Kind, res.status, res.verification, err != nil, w.kind, w.unknown, w.retries, w.usage)
	if got != want {
		t.Errorf("觀測不符（err=%v）\n得到 %s\n預期 %s", err, got, want)
	}
	if o.OutcomeUnknown != errors.Is(err, rudy.UnknownOutcome) {
		t.Errorf("OutcomeUnknown=%v 與錯誤不一致: %v", o.OutcomeUnknown, err)
	}
	if o.Duration <= 0 {
		t.Errorf("Duration = %v", o.Duration)
	}
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func writeJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(body)
}

func startServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewUnstartedServer(h)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.Start()
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) }) // 後進先出，先放行再關閉。
	return server, release
}

func baseSource(serverURL, path string, obs rudy.Observer) rudy.Source {
	endpoint := serverURL + "/" + secretPath + path
	return rudy.Source{
		Version: "3", Endpoint: endpoint, CredentialRef: credRef,
		Network: rudy.NetworkPolicy{
			Allowlist:            []string{"127.0.0.1"},
			PrivateHTTPEndpoints: []string{endpoint, serverURL + "/.well-known/agent-card.json"},
			Headers:              http.Header{"X-Synthetic": {secretHeader}},
		},
		Runtime: rudy.Runtime{Credentials: rudy.MemoryResolver{credRef: secretKey}, Observer: obs},
	}
}

// ---- 模型端點 ----

type tokens struct{ in, out, total *int64 }

func fullTokens() *tokens { return &tokens{new(int64(11)), new(int64(7)), new(int64(18))} }

// modelFake 的欄位須在第一個請求前設定。
type modelFake struct {
	server  *httptest.Server
	release chan struct{}
	n       atomic.Int32
	hook    func(w http.ResponseWriter, r *http.Request, n int) bool // 回傳 true 表示已處理。
	tokens  *tokens
	tool    bool
	refusal bool
	cut     bool
}

func newModelFake(t *testing.T) *modelFake {
	t.Helper()
	f := &modelFake{tokens: fullTokens()}
	f.server, f.release = startServer(t, f.serve)
	return f
}

func (f *modelFake) count() int { return int(f.n.Load()) }

func (f *modelFake) source(protocol rudy.Protocol, obs rudy.Observer) rudy.Source {
	s := baseSource(f.server.URL, "/v1", obs)
	s.ID, s.Kind, s.Protocol, s.Model = "synthetic-model-source", rudy.SourceModel, protocol, modelName
	s.Capabilities = []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityTools}
	return s
}

func (f *modelFake) hang(r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-f.release:
	}
}

func modelError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("X-Request-Id", secretTrace)
	writeJSON(w, status, marshal(map[string]any{"error": map[string]any{
		"code": code, "type": "synthetic_error", "message": secretEcho + " " + secretKey,
	}}))
}

func (f *modelFake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	n := int(f.n.Add(1))
	if f.hook != nil && f.hook(w, r, n) {
		return
	}
	if strings.HasSuffix(r.URL.Path, "/models") {
		writeJSON(w, 200, []byte(`{"object":"list","data":[{"id":"synthetic-a","object":"model","created":1,"owned_by":"o"}]}`))
		return
	}
	var in struct {
		Stream bool `json:"stream"`
	}
	json.Unmarshal(body, &in)
	chat := strings.HasSuffix(r.URL.Path, "/chat/completions")
	switch {
	case !in.Stream && chat:
		writeJSON(w, 200, marshal(f.chatReply()))
	case !in.Stream:
		writeJSON(w, 200, marshal(f.responsesReply()))
	case chat:
		sse(w, f.chatFrames()...)
	default:
		sse(w, f.responsesFrames()...)
	}
}

func (f *modelFake) usage(in, out, total string) map[string]any {
	m := map[string]any{}
	for key, v := range map[string]*int64{in: f.tokens.in, out: f.tokens.out, total: f.tokens.total} {
		if v != nil {
			m[key] = *v
		}
	}
	return m
}

func (f *modelFake) chatReply() map[string]any {
	message := map[string]any{"role": "assistant", "content": secretOutput, "refusal": nil}
	finish := "stop"
	if f.cut {
		finish = "length"
	}
	if f.refusal {
		message["content"], message["refusal"] = nil, secretOutput
	}
	if f.tool {
		finish = "tool_calls"
		message["tool_calls"] = []any{map[string]any{"id": "call-a", "type": "function",
			"function": map[string]any{"name": "lookup", "arguments": `{"q":"` + secretArgs + `"}`}}}
	}
	body := map[string]any{"id": "chatcmpl-1", "object": "chat.completion", "created": 1, "model": modelName,
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}}
	if f.tokens != nil {
		body["usage"] = f.usage("prompt_tokens", "completion_tokens", "total_tokens")
	}
	return body
}

func (f *modelFake) functionCall(arguments, status string) map[string]any {
	return map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call-a", "name": "lookup", "arguments": arguments, "status": status}
}

func (f *modelFake) responsesReply() map[string]any {
	part := map[string]any{"type": "output_text", "text": secretOutput, "annotations": []any{}}
	if f.refusal {
		part = map[string]any{"type": "refusal", "refusal": secretOutput}
	}
	output := []any{map[string]any{"type": "message", "id": "msg_1", "status": "completed", "role": "assistant", "content": []any{part}}}
	if f.tool {
		output = append(output, f.functionCall(`{"q":"`+secretArgs+`"}`, "completed"))
	}
	body := map[string]any{"id": "resp-1", "object": "response", "created_at": 1, "model": modelName, "status": "completed", "output": output}
	if f.cut {
		body["status"], body["incomplete_details"] = "incomplete", map[string]any{"reason": "max_output_tokens"}
	}
	if f.tokens != nil {
		body["usage"] = f.usage("input_tokens", "output_tokens", "total_tokens")
	}
	return body
}

type frame struct{ event, data string }

func sse(w http.ResponseWriter, frames ...frame) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, f := range frames {
		if f.event != "" {
			io.WriteString(w, "event: "+f.event+"\n")
		}
		io.WriteString(w, "data: "+f.data+"\n\n")
	}
	http.NewResponseController(w).Flush()
}

func chatChunk(fields map[string]any) frame {
	body := map[string]any{"id": "chatcmpl-1", "object": "chat.completion.chunk", "created": 1, "model": modelName, "choices": []any{}, "usage": nil}
	for k, v := range fields {
		body[k] = v
	}
	return frame{data: string(marshal(body))}
}

func chatDelta(delta map[string]any, finish any) frame {
	return chatChunk(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
}

// chatPartial 是尚未結束的開頭片段。
func chatPartial() []frame {
	return []frame{chatDelta(map[string]any{"role": "assistant", "content": secretOutput}, nil)}
}

func (f *modelFake) chatFrames() []frame {
	out := chatPartial()
	finish := "stop"
	if f.cut {
		finish = "length"
	}
	if f.tool {
		finish = "tool_calls"
		out = append(out, chatDelta(map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call-a", "type": "function",
			"function": map[string]any{"name": "lookup", "arguments": `{"q":"` + secretArgs + `"}`}}}}, nil))
	}
	out = append(out, chatDelta(map[string]any{}, finish))
	if f.tokens != nil {
		out = append(out, chatChunk(map[string]any{"usage": f.usage("prompt_tokens", "completion_tokens", "total_tokens")}))
	}
	return append(out, frame{data: "[DONE]"})
}

func responsesEvent(seq int, kind string, fields map[string]any) frame {
	body := map[string]any{"type": kind, "sequence_number": seq}
	for k, v := range fields {
		body[k] = v
	}
	return frame{kind, string(marshal(body))}
}

func (f *modelFake) responsesFrames() []frame {
	var out []frame
	add := func(kind string, fields map[string]any) { out = append(out, responsesEvent(len(out), kind, fields)) }
	add("response.created", map[string]any{"response": map[string]any{"id": "resp-1", "object": "response", "created_at": 1, "model": modelName, "status": "in_progress", "output": []any{}}})
	add("response.output_item.added", map[string]any{"output_index": 0, "item": map[string]any{"type": "message", "id": "msg_1", "status": "in_progress", "role": "assistant", "content": []any{}}})
	add("response.output_text.delta", map[string]any{"output_index": 0, "content_index": 0, "item_id": "msg_1", "delta": secretOutput})
	add("response.output_text.done", map[string]any{"output_index": 0, "content_index": 0, "item_id": "msg_1", "text": secretOutput})
	if f.tool {
		args := `{"q":"` + secretArgs + `"}`
		add("response.output_item.added", map[string]any{"output_index": 1, "item": f.functionCall("", "in_progress")})
		add("response.function_call_arguments.delta", map[string]any{"output_index": 1, "item_id": "fc_1", "delta": args})
		add("response.function_call_arguments.done", map[string]any{"output_index": 1, "item_id": "fc_1", "arguments": args})
		add("response.output_item.done", map[string]any{"output_index": 1, "item": f.functionCall(args, "completed")})
	}
	kind := "response.completed"
	if f.cut {
		kind = "response.incomplete"
	}
	add(kind, map[string]any{"response": f.responsesReply()})
	return out
}

// ---- 外部 Agent 端點 ----

const (
	working    = "TASK_STATE_WORKING"
	completed  = "TASK_STATE_COMPLETED"
	canceled   = "TASK_STATE_CANCELED"
	needsInput = "TASK_STATE_INPUT_REQUIRED"
)

type call struct {
	op     string // card、send、stream、get、cancel、subscribe。
	n      int    // 同一操作的第幾次。
	w      http.ResponseWriter
	r      *http.Request
	rpcID  json.RawMessage
	taskID string
	f      *agentFake
}

type agentFake struct {
	server      *httptest.Server
	release     chan struct{}
	mu          sync.Mutex
	counts      map[string]int
	hook        func(c *call) bool // 回傳 true 表示已處理。
	noStreaming bool
	binding     string
}

func newAgentFake(t *testing.T) *agentFake {
	t.Helper()
	f := &agentFake{counts: map[string]int{}, binding: "HTTP+JSON"}
	f.server, f.release = startServer(t, f.serve)
	return f
}

func (f *agentFake) count(ops ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for op, c := range f.counts {
		if len(ops) == 0 || slices.Contains(ops, op) {
			n += c
		}
	}
	return n
}

func (f *agentFake) source(obs rudy.Observer) rudy.Source {
	s := baseSource(f.server.URL, "/a2a", obs)
	s.ID, s.Kind, s.Protocol = "synthetic-agent-source", rudy.SourceAgent, rudy.A2AHTTPJSON
	if f.binding == "JSONRPC" {
		s.Protocol = rudy.A2AJSONRPC
	}
	return s
}

func (f *agentFake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c := &call{w: w, r: r, f: f, op: "other"}
	base := "/" + secretPath + "/a2a"
	rest, under := strings.CutPrefix(r.URL.Path, base)
	switch {
	case r.URL.Path == "/.well-known/agent-card.json":
		c.op = "card"
	case under && rest == "":
		var in struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ID string `json:"id"`
			} `json:"params"`
		}
		json.Unmarshal(body, &in)
		c.rpcID, c.taskID = in.ID, in.Params.ID
		c.op = map[string]string{"SendMessage": "send", "SendStreamingMessage": "stream", "GetTask": "get",
			"CancelTask": "cancel", "SubscribeToTask": "subscribe"}[in.Method]
	case under && rest == "/message:send":
		c.op = "send"
	case under && rest == "/message:stream":
		c.op = "stream"
	case under && strings.HasPrefix(rest, "/tasks/"):
		id := strings.TrimPrefix(rest, "/tasks/")
		if v, ok := strings.CutSuffix(id, ":cancel"); ok {
			c.op, c.taskID = "cancel", v
		} else if v, ok := strings.CutSuffix(id, ":subscribe"); ok {
			c.op, c.taskID = "subscribe", v
		} else {
			c.op, c.taskID = "get", id
		}
	}
	f.mu.Lock()
	f.counts[c.op]++
	c.n = f.counts[c.op]
	f.mu.Unlock()
	if f.hook != nil && f.hook(c) {
		return
	}
	switch c.op {
	case "card":
		writeJSON(w, 200, marshal(map[string]any{
			"name": "synthetic-agent", "version": "1", "description": "合成",
			"supportedInterfaces": []any{map[string]any{"url": f.server.URL + base, "protocolBinding": f.binding, "protocolVersion": "1.0"}},
			"capabilities":        map[string]any{"streaming": !f.noStreaming},
			"defaultInputModes":   []any{"text/plain", "application/json"},
			"defaultOutputModes":  []any{"text/plain", "application/json"},
			"skills":              []any{map[string]any{"id": "s", "name": "s", "description": "s", "tags": []any{"synthetic"}}},
		}))
	case "send":
		c.ok(`{"task":` + taskJSON("task-1", working) + `}`)
	case "get":
		c.ok(taskJSON(c.taskID, completed))
	case "cancel":
		c.ok(taskJSON(c.taskID, canceled))
	case "stream", "subscribe":
		c.events(taskEvent(working), artifactEvent(), statusEvent(completed))
	default:
		writeJSON(w, 404, []byte(`{}`))
	}
}

func taskJSON(id, state string) string {
	s := `{"id":"` + id + `","contextId":"ctx-1","status":{"state":"` + state + `"}`
	if state == completed {
		s += `,"artifacts":[{"artifactId":"a1","parts":[{"text":"` + secretOutput + `"}]}]`
	}
	return s + `}`
}

func taskEvent(state string) string { return `{"task":` + taskJSON("task-1", state) + `}` }

func artifactEvent() string {
	return `{"artifactUpdate":{"taskId":"task-1","contextId":"ctx-1","artifact":{"artifactId":"a1","parts":[{"text":"` + secretOutput + `"}]}}}`
}

func statusEvent(state string) string {
	return `{"statusUpdate":{"taskId":"task-1","contextId":"ctx-1","status":{"state":"` + state + `"}}}`
}

func (c *call) wrap(payload string) string {
	if c.rpcID != nil {
		return `{"jsonrpc":"2.0","id":` + string(c.rpcID) + `,"result":` + payload + `}`
	}
	return payload
}

func (c *call) ok(payload string) { writeJSON(c.w, 200, []byte(c.wrap(payload))) }

func (c *call) events(payloads ...string) {
	c.w.Header().Set("Content-Type", "text/event-stream")
	for _, p := range payloads {
		io.WriteString(c.w, "data: "+c.wrap(p)+"\n\n")
	}
	c.w.(http.Flusher).Flush()
}

func (c *call) fail(status int) {
	writeJSON(c.w, status, marshal(map[string]any{"error": map[string]any{
		"code": status, "status": "SYNTHETIC", "message": secretEcho,
		"details": []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo",
			"reason": strings.ToUpper(secretCode), "domain": "a2a-protocol.org", "metadata": map[string]any{"note": secretEcho}}},
	}}))
}

func (c *call) hang() {
	select {
	case <-c.r.Context().Done():
	case <-c.f.release:
	}
}

func savedRecord(source rudy.Source) rudy.TaskRecord {
	return rudy.TaskRecord{
		RequestID: "req-record", SourceID: source.ID, SourceVersion: source.Version,
		Target:    rudy.Target{Kind: rudy.SourceAgent, Protocol: source.Protocol, Endpoint: source.Endpoint},
		MessageID: "msg-record", TaskID: "task-1", Status: rudy.StatusAccepted,
	}
}
