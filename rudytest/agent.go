package rudytest

import (
	"encoding/json"
	"testing"

	"github.com/kywk/rudy"
)

// CardState 決定名片的簽章狀態。
type CardState int

const (
	CardSigned   CardState = iota // 預設，簽章有效。
	CardUnsigned                  // 沒有簽章。
	CardTampered                  // 簽章後內容遭修改。
)

// Agent 模擬 A2A 1.0 Agent。兩種繫結共用相同行為。
type Agent struct{ *Server }

// TaskReply 決定一次送件的結果。零值為立即完成、文字 ok 的任務。
type TaskReply struct {
	Message string          // 非空時立即回覆訊息，不建立任務，忽略其他欄位。
	Working int             // 送件之後，前幾次查件仍為執行中。
	State   string          // 最後的 A2A 狀態，空值為 TASK_STATE_COMPLETED。
	Text    string          // 成果文字。
	Data    json.RawMessage // 成果 JSON，原樣送出。
}

// NewAgent 啟動模擬 Agent，protocol 為 A2AHTTPJSON 或 A2AJSONRPC。
func NewAgent(tb testing.TB, protocol rudy.Protocol) *Agent { return &Agent{start(tb)} }

// SignedSource 同 Source，另要求名片簽章有效。
func (a *Agent) SignedSource() rudy.Source { return rudy.Source{} }

// SetCard 改變之後取得的名片。
func (a *Agent) SetCard(state CardState) {}

// Reply 排定之後各次送件的結果，用完後採零值。
func (a *Agent) Reply(replies ...TaskReply) {}

// TaskIDs 依建立順序回傳任務識別碼，含回應遺失的任務。
func (a *Agent) TaskIDs() []string { return nil }
