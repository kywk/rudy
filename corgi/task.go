package corgi

import (
	"context"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/telemetry"
)

// 回條的原因代碼，與根套件相同。
const (
	ReasonReceiptMissing  = rudy.ReasonReceiptMissing
	ReasonReceiptInvalid  = rudy.ReasonReceiptInvalid
	ReasonReceiptPartial  = rudy.ReasonReceiptPartial
	ReasonReceiptDisabled = rudy.ReasonReceiptDisabled
	ReasonKeysUnavailable = rudy.ReasonKeysUnavailable
)

// CodeInputMismatch 表示輸入不符目標的業務契約，尚未送件。
const CodeInputMismatch = "input_contract_mismatch"

// CodeMessageNotFound 表示 Gateway 目前查無該訊息，不代表未受理。
const CodeMessageNotFound = "message_not_found"

// Send 核對目標後送出一次工作並取得首次回覆，不等待完成，也不自動重送。
// 受理任務或結果不明時，呼叫端須先保存 Task。
func (c *Client) Send(ctx context.Context, req rudy.Request) (rudy.Result, error) {
	op := telemetry.Start(ctx, c.source, "send")
	result, err := c.send(op.Context, req)
	if err == nil {
		result, err = rudy.VerifyOutput(result, req.OutputSchema)
	}
	op.End(req.RequestID, result, err)
	return result, err
}

// Stream 核對目標後送出一次工作並訂閱事件，直到任務結束，再查件取得成果。
// OnTask 在首次取得任務識別碼時、任何 OnEvent 之前呼叫一次。
func (c *Client) Stream(ctx context.Context, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	op := telemetry.Start(ctx, c.source, "stream")
	result, err := c.sendStream(ctx, op.Context, req, opts)
	if err == nil {
		result, err = rudy.VerifyOutput(result, req.OutputSchema)
	}
	op.End(req.RequestID, result, err)
	return result, err
}

// Subscribe 重新訂閱原任務的事件，不送件。
func (c *Client) Subscribe(ctx context.Context, record rudy.TaskRecord, onEvent func(context.Context, rudy.Event) error) (rudy.Result, error) {
	return c.onTask(ctx, "subscribe", record, func(live context.Context, record rudy.TaskRecord) (rudy.Result, error) {
		return c.subscribe(ctx, live, record, onEvent)
	})
}

// Get 依紀錄查詢原任務一次。別名暫停不影響。失敗時保留紀錄中已確認的狀態。
func (c *Client) Get(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return c.onTask(ctx, "get", record, c.get)
}

// CheckStatus 查詢原任務的目前狀態，只回傳更新後的紀錄，不驗證回條。
func (c *Client) CheckStatus(ctx context.Context, record rudy.TaskRecord) (rudy.TaskRecord, error) {
	return c.onStatus(ctx, "check_status", record)
}

// Wait 查詢原任務直到結束、需要人工介入或等待中斷。中斷時不取消遠端任務。
func (c *Client) Wait(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return c.onTask(ctx, "wait", record, c.wait)
}

// Cancel 要求取消原任務一次，不自動重送。受理取消不代表程序已停止。
func (c *Client) Cancel(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return c.onTask(ctx, "cancel", record, c.cancel)
}

// ConfirmStop 查詢 Gateway 目前的停止證據。未確認的欄位維持 nil，不視為錯誤。
func (c *Client) ConfirmStop(ctx context.Context, record rudy.TaskRecord) (rudy.StopEvidence, error) {
	updated, err := c.onStatus(ctx, "confirm_stop", record)
	if err != nil {
		return record.Stop, err
	}
	return updated.Stop, nil
}

// Recover 有任務識別碼時同 Get，否則依訊息識別碼查回後再查件。別名暫停不影響。
// 查無時保留未知受理，不可據此重新派工。
func (c *Client) Recover(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return c.onTask(ctx, "recover", record, c.recover)
}

// onTask 觀測一次以任務紀錄進行的操作。
func (c *Client) onTask(ctx context.Context, name string, record rudy.TaskRecord, run func(context.Context, rudy.TaskRecord) (rudy.Result, error)) (rudy.Result, error) {
	op := telemetry.Start(ctx, c.source, name)
	result, err := run(op.Context, record)
	op.End(record.RequestID, result, err)
	return result, err
}

// onStatus 觀測一次只更新紀錄的操作。用量與驗證狀態沒有交給呼叫端，也不列入觀測。
func (c *Client) onStatus(ctx context.Context, name string, record rudy.TaskRecord) (rudy.TaskRecord, error) {
	op := telemetry.Start(ctx, c.source, name)
	updated, err := c.inspectTask(op.Context, record)
	op.End(record.RequestID, rudy.Result{Status: updated.Status, TaskID: record.TaskID}, err)
	return updated, err
}
