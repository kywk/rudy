package corgi

import (
	"context"

	"github.com/kywk/rudy"
)

// 下列代碼放在 Verification.Reason 與 Verification.Receipt.Reason。
const (
	ReasonReceiptMissing  = "receipt_missing"          // 已完成，但沒有回條。
	ReasonReceiptInvalid  = "invalid_receipt"          // 簽章、任務或成果摘要不符，或沒有可核對的 JSON 成果。
	ReasonReceiptPartial  = "receipt_partial"          // 回條有效，但成果另有回條未涵蓋的內容。
	ReasonReceiptDisabled = "receipt_disabled"         // 依設定略過。
	ReasonKeysUnavailable = "receipt_keys_unavailable" // 暫時無法取得公鑰，可再次查件。
)

// CodeMessageNotFound 表示 Gateway 目前查無該訊息，不代表未受理。
const CodeMessageNotFound = "message_not_found"

// Send 核對目標後送出一次工作並取得首次回覆，不等待完成，也不自動重送。
// 受理任務或結果不明時，呼叫端須先保存 Task。
func (c *Client) Send(ctx context.Context, req rudy.Request) (rudy.Result, error) {
	panic("not implemented")
}

// Stream 核對目標後送出一次工作並訂閱事件，直到任務結束，再查件取得成果。
// OnTask 在首次取得任務識別碼時、任何 OnEvent 之前呼叫一次。
func (c *Client) Stream(ctx context.Context, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	panic("not implemented")
}

// Subscribe 重新訂閱原任務的事件，不送件。
func (c *Client) Subscribe(ctx context.Context, record rudy.TaskRecord, onEvent func(context.Context, rudy.Event) error) (rudy.Result, error) {
	panic("not implemented")
}

// Get 依紀錄查詢原任務一次。別名暫停不影響。失敗時保留紀錄中已確認的狀態。
func (c *Client) Get(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	panic("not implemented")
}

// CheckStatus 查詢原任務的目前狀態，只回傳更新後的紀錄，不驗證回條。
func (c *Client) CheckStatus(ctx context.Context, record rudy.TaskRecord) (rudy.TaskRecord, error) {
	panic("not implemented")
}

// Wait 查詢原任務直到結束、需要人工介入或等待中斷。中斷時不取消遠端任務。
func (c *Client) Wait(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	panic("not implemented")
}

// Cancel 要求取消原任務一次，不自動重送。受理取消不代表程序已停止。
func (c *Client) Cancel(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	panic("not implemented")
}

// ConfirmStop 查詢 Gateway 目前的停止證據。未確認的欄位維持 nil，不視為錯誤。
func (c *Client) ConfirmStop(ctx context.Context, record rudy.TaskRecord) (rudy.StopEvidence, error) {
	panic("not implemented")
}

// Recover 有任務識別碼時同 Get，否則依訊息識別碼查回後再查件。別名暫停不影響。
// 查無時保留未知受理，不可據此重新派工。
func (c *Client) Recover(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	panic("not implemented")
}
