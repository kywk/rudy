package rudytest

import (
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

// Model 模擬 OpenAI 相容端點。
type Model struct{ *Server }

// ModelReply 是一次推論的回覆。用量為 nil 時不回報。
type ModelReply struct {
	Text         string
	Refusal      string
	ToolCalls    []model.ToolCall
	InputTokens  *int64
	OutputTokens *int64
}

// NewModel 啟動模擬端點，protocol 為 ChatCompletions 或 Responses。
// Source 已宣告串流、工具與 JSON Schema 能力。
func NewModel(tb testing.TB, protocol rudy.Protocol) *Model { return &Model{start(tb)} }

// Reply 排定之後各次推論的回覆。用完後回覆文字 ok，不回報用量。
// 同一回覆可用於一般與串流推論，串流時文字與工具參數分段送出。
func (m *Model) Reply(replies ...ModelReply) {}
