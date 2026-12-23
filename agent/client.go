// Package agent 提供直連外部 A2A 1.0 Agent 的送件、查件與取消。
// 任務保存、重新派工與結果採用由消費端決定。
package agent

import (
	"context"

	"github.com/kywk/rudy"
)

// Client 綁定單一 Agent 來源，可並行使用。
type Client struct {
	source rudy.Source
}

// Card 是已依來源設定核對的名片摘要。能力宣告不授予權限。
type Card struct {
	Name       string
	Version    string
	Protocol   rudy.Protocol // 依設定選定的介面。
	Tenant     string
	Streaming  bool
	InputModes []string
	Trust      CardTrust
	Raw        []byte // 名片原始位元組。
}

// CardTrust 說明名片實際通過的核對。兩者皆為 false 時僅信任核准端點，
// 不可宣稱名片已驗證。
type CardTrust struct {
	Signed bool
	Digest bool
}

// New 只檢查設定，不連線、不取得憑證。來源種類不是 Agent 時回報 InvalidConfig。
func New(source rudy.Source) (*Client, error) { return nil, rudy.UnsupportedCapability }

// CheckConnection 重新取得並核對名片，不送件。
func (c *Client) CheckConnection(ctx context.Context) error { return rudy.UnsupportedCapability }

// Discover 重新取得並核對名片，不送件。
func (c *Client) Discover(ctx context.Context) (Card, error) {
	return Card{}, rudy.UnsupportedCapability
}

// Send 送出一次工作並取得首次回覆，不等待任務完成，也不自動重送。
// Agent 立即回覆時 Task 為 nil。受理任務或結果不明時，呼叫端須先保存 Task。
func (c *Client) Send(ctx context.Context, req rudy.Request) (rudy.Result, error) {
	return rudy.Result{}, rudy.UnsupportedCapability
}

// Get 依紀錄查詢原任務一次。失敗時保留紀錄中已確認的狀態。
func (c *Client) Get(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return rudy.Result{}, rudy.UnsupportedCapability
}

// CheckStatus 查詢原任務的目前狀態，只回傳更新後的紀錄。
func (c *Client) CheckStatus(ctx context.Context, record rudy.TaskRecord) (rudy.TaskRecord, error) {
	return record, rudy.UnsupportedCapability
}

// Wait 查詢原任務直到結束、需要人工介入或等待中斷。中斷時不取消遠端任務。
func (c *Client) Wait(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return rudy.Result{}, rudy.UnsupportedCapability
}

// Cancel 要求取消原任務一次，不自動重送。受理取消不代表程序已停止。
func (c *Client) Cancel(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return rudy.Result{}, rudy.UnsupportedCapability
}

// ConfirmStop 回傳已知的停止證據。A2A 1.0 沒有停止或資源回收證據，
// 未確認的欄位維持 nil 並回報 UnsupportedCapability，不連線。
func (c *Client) ConfirmStop(ctx context.Context, record rudy.TaskRecord) (rudy.StopEvidence, error) {
	return record.Stop, rudy.UnsupportedCapability
}

// Recover 有任務識別碼時查詢原任務。A2A 1.0 不能依訊息識別碼查回，
// 缺少任務識別碼時不連線，保留未知受理。
func (c *Client) Recover(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	return rudy.Result{}, rudy.UnsupportedCapability
}

// Stream 送出一次工作並訂閱事件，直到任務結束。名片未宣告串流時不送件。
// OnTask 在首次取得任務識別碼時、任何 OnEvent 之前呼叫一次。
func (c *Client) Stream(ctx context.Context, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	return rudy.Result{Status: rudy.StatusNotSent}, rudy.UnsupportedCapability
}

// Subscribe 重新訂閱原任務的事件，不送件。
func (c *Client) Subscribe(ctx context.Context, record rudy.TaskRecord, onEvent func(context.Context, rudy.Event) error) (rudy.Result, error) {
	return rudy.Result{}, rudy.UnsupportedCapability
}
