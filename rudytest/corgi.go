package rudytest

import (
	"testing"

	"github.com/kywk/rudy"
)

// ReceiptState 決定任務完成時的執行回條。
type ReceiptState int

const (
	ReceiptValid    ReceiptState = iota // 預設，回條符合成果。
	ReceiptMissing                      // 沒有回條。
	ReceiptTampered                     // 回條簽章有效，但不符合成果。
)

// Corgi 依 Corgi v1 契約模擬 Gateway 的消費端介面。只有一個母專案與一個發布別名。
type Corgi struct{ *Server }

// CorgiReply 決定一次受管送件的結果。成果一律為單一 JSON 資料，
// 只有 Text 時送出 {"text": Text}。不支援 Message。
type CorgiReply struct {
	TaskReply
	Receipt ReceiptState
	Usage   *rudy.Usage // 非 nil 時依 usage/v1 回報已知的欄位。
}

// Subproject 是模擬服務保存的子專案。
type Subproject struct {
	ProjectID         string
	ExternalProjectID string
	Name              string
}

// NewCorgi 啟動模擬 Gateway。Source 指向既有母專案與發布別名。
func NewCorgi(tb testing.TB) *Corgi { return &Corgi{start(tb)} }

// SetCard 改變之後取得的名片。
func (c *Corgi) SetCard(state CardState) {}

// Pause 暫停發布別名，新送件被拒，已有任務仍可查詢。
func (c *Corgi) Pause() {}

// Resume 恢復發布別名。
func (c *Corgi) Resume() {}

// Reply 排定之後各次新任務的結果，用完後採零值。同一訊息識別碼重送時沿用原任務，不使用排定的結果。
func (c *Corgi) Reply(replies ...CorgiReply) {}

// ConfirmStop 為已取消的任務加入程序停止證據，released 為 true 時另加入資源釋放證據。
// 任務不存在或尚未取消時測試失敗。
func (c *Corgi) ConfirmStop(taskID string, released bool) {}

// TaskIDs 依建立順序回傳任務識別碼，含回應遺失的任務。
func (c *Corgi) TaskIDs() []string { return nil }

// Subprojects 依建立順序回傳子專案，含回應遺失的子專案。
func (c *Corgi) Subprojects() []Subproject { return nil }
