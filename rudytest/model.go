package rudytest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"unicode/utf8"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

// Model 模擬 OpenAI 相容端點。
type Model struct {
	*Server
	protocol rudy.Protocol
	replies  []ModelReply
	served   int
}

// ModelReply 是一次推論的回覆。用量為 nil 時不回報。
type ModelReply struct {
	Text         string
	Refusal      string
	ToolCalls    []model.ToolCall
	InputTokens  *int64
	OutputTokens *int64
}

const modelName = "rudytest-model"

// NewModel 啟動模擬端點，protocol 為 ChatCompletions 或 Responses。
// Source 已宣告串流、工具與 JSON Schema 能力。
func NewModel(tb testing.TB, protocol rudy.Protocol) *Model {
	tb.Helper()
	if protocol != rudy.ChatCompletions && protocol != rudy.Responses {
		tb.Fatalf("rudytest: unsupported model protocol %q", protocol)
	}
	m := &Model{Server: newServer(tb), protocol: protocol}
	m.run(m, func() rudy.Source {
		source := m.newSource(rudy.SourceModel, "/v1")
		source.Protocol, source.Model = protocol, modelName
		source.Capabilities = []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityTools, rudy.CapabilityJSONSchema}
		return source
	})
	return m
}

// Reply 排定之後各次推論的回覆。用完後回覆文字 ok，不回報用量。
// 同一回覆可用於一般與串流推論，串流時文字與工具參數分段送出。
func (m *Model) Reply(replies ...ModelReply) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range replies {
		r.ToolCalls = slices.Clone(r.ToolCalls)
		m.replies = append(m.replies, r)
	}
}

func (m *Model) next() (ModelReply, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.served++
	reply := ModelReply{Text: "ok"}
	if len(m.replies) != 0 {
		reply, m.replies = m.replies[0], m.replies[1:]
	}
	return reply, strconv.Itoa(m.served)
}

func (m *Model) classify(x *exchange) {
	path := "/v1/chat/completions"
	if m.protocol == rudy.Responses {
		path = "/v1/responses"
	}
	switch x.Method + " " + x.URL.Path {
	case "GET /v1/models":
		x.op = Models
	case "POST " + path:
		x.op = Inference
	}
}

func (m *Model) fail(x *exchange, status int) {
	kinds := map[int][2]string{
		http.StatusBadRequest:         {"invalid_request_error", "invalid_request"},
		http.StatusUnauthorized:       {"authentication_error", "invalid_api_key"},
		http.StatusForbidden:          {"permission_error", "permission_denied"},
		http.StatusNotFound:           {"invalid_request_error", "not_found"},
		http.StatusTooManyRequests:    {"rate_limit_error", "rate_limit_exceeded"},
		http.StatusServiceUnavailable: {"server_error", "service_unavailable"},
	}
	x.reply(status, "application/json", marshal(object{"error": object{
		"message": http.StatusText(status), "type": kinds[status][0], "code": kinds[status][1], "param": nil}}))
}

func (m *Model) serve(x *exchange) {
	switch x.op {
	case Models:
		x.reply(http.StatusOK, "application/json", marshal(object{"object": "list", "data": []object{
			{"id": modelName, "object": "model", "created": 0, "owned_by": "rudytest"}}}))
		return
	case Inference:
	default:
		m.fail(x, http.StatusNotFound)
		return
	}
	var in struct {
		Model   string `json:"model"`
		Stream  bool   `json:"stream"`
		Options struct {
			Usage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if json.Unmarshal(x.body, &in) != nil || in.Model == "" {
		m.fail(x, http.StatusBadRequest)
		return
	}
	reply, id := m.next()
	switch {
	case m.protocol == rudy.Responses && in.Stream:
		reply.streamResponse(x, "resp_"+id, in.Model)
	case m.protocol == rudy.Responses:
		x.reply(http.StatusOK, "application/json", marshal(reply.response("resp_"+id, in.Model, "completed", reply.items())))
	case in.Stream:
		reply.streamChat(x, "chatcmpl-"+id, in.Model, in.Options.Usage)
	default:
		x.reply(http.StatusOK, "application/json", marshal(reply.chat("chatcmpl-"+id, in.Model)))
	}
}

// usage 只列已知的項目，兩者都有時才有總數。
func (r ModelReply) usage(input, output string) object {
	if r.InputTokens == nil && r.OutputTokens == nil {
		return nil
	}
	usage := object{}
	if r.InputTokens != nil {
		usage[input] = *r.InputTokens
	}
	if r.OutputTokens != nil {
		usage[output] = *r.OutputTokens
	}
	if len(usage) == 2 {
		usage["total_tokens"] = *r.InputTokens + *r.OutputTokens
	}
	return usage
}

// pieces 將內容分成兩段，不切開字元。
func pieces(s string) []string {
	count, cut := utf8.RuneCountInString(s), 0
	switch count {
	case 0:
		return nil
	case 1:
		return []string{s}
	}
	for range count / 2 {
		_, size := utf8.DecodeRuneInString(s[cut:])
		cut += size
	}
	return []string{s[:cut], s[cut:]}
}
