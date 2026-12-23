// Package agent 提供直連外部 A2A 1.0 Agent 的送件、查件與取消。
// 任務保存、重新派工與結果採用由消費端決定。
package agent

import (
	"context"
	"slices"
	"sync/atomic"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/transport"
)

// Client 綁定單一 Agent 來源，可並行使用。
type Client struct {
	source  rudy.Source
	policy  retry.Policy
	api     *a2a.Client
	cards   *a2a.Cards
	cardErr error                    // 名片位址未核准，僅在需要名片時回報。
	card    atomic.Pointer[a2a.Card] // 最近一次核對成功的名片。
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
// 名片位址未核准時，由需要名片的操作回報 EndpointDenied。
func New(source rudy.Source) (*Client, error) {
	if source.Kind != rudy.SourceAgent {
		return nil, rudy.InvalidConfig
	}
	client, err := transport.New(source)
	if err != nil {
		return nil, err
	}
	if source.CardTrust.SigningKeyRef != "" && source.Runtime.Credentials == nil {
		return nil, rudy.InvalidConfig
	}
	api, err := a2a.New(source.Endpoint, client)
	if err != nil {
		return nil, err
	}
	c := &Client{source: source, policy: retry.Policy{Timeouts: source.Timeouts, MaxReadRetries: source.MaxReadRetries}, api: api}
	// 名片與 A2A 端點各用一個用戶端，內網 HTTP 的核准範圍才不會互通。
	location := source
	location.Endpoint, location.CardTrust = a2a.CardURL(source), rudy.CardTrust{}
	if client, c.cardErr = transport.New(location); c.cardErr == nil {
		c.cards = a2a.NewCards(source, client)
	}
	return c, nil
}

// CheckConnection 重新取得並核對名片，不送件。
func (c *Client) CheckConnection(ctx context.Context) error {
	_, err := c.fetchCard(ctx)
	return err
}

// Discover 重新取得並核對名片，不送件。
func (c *Client) Discover(ctx context.Context) (Card, error) {
	card, err := c.fetchCard(ctx)
	if err != nil {
		return Card{}, err
	}
	return Card{Name: card.Name, Version: card.Version, Protocol: card.Protocol, Tenant: card.Tenant, Streaming: card.Streaming,
		InputModes: slices.Clone(card.InputModes), Trust: CardTrust{Signed: card.Signed, Digest: card.Digest}, Raw: slices.Clone(card.Raw)}, nil
}

// Send 送出一次工作並取得首次回覆，不等待任務完成，也不自動重送。
// Agent 立即回覆時 Task 為 nil。受理任務或結果不明時，呼叫端須先保存 Task。
func (c *Client) Send(ctx context.Context, req rudy.Request) (rudy.Result, error) {
	result := a2a.NewResult(rudy.StatusNotSent)
	target, err := c.prepare(ctx, req, false)
	if err != nil {
		return result, err
	}
	err = c.policy.Do(ctx, retry.Send, func(ctx context.Context) (err error) {
		result, err = c.api.Send(ctx, target.Protocol, target.Tenant, req)
		return err
	})
	return c.settle(result, err, target, req)
}

// Get 依紀錄查詢原任務一次。失敗時保留紀錄中已確認的狀態。
func (c *Client) Get(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return keep(record), err
	}
	return c.query(ctx, target, record)
}

// CheckStatus 查詢原任務的目前狀態，只回傳更新後的紀錄。
func (c *Client) CheckStatus(ctx context.Context, record rudy.TaskRecord) (rudy.TaskRecord, error) {
	result, err := c.Get(ctx, record)
	return *result.Task, err
}

// Wait 查詢原任務直到結束、需要人工介入或等待中斷。中斷時不取消遠端任務。
func (c *Client) Wait(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	ctx, cancel := c.policy.WaitContext(ctx)
	defer cancel()
	for delay := minPoll; ; delay = min(2*delay, maxPoll) {
		result, err := c.Get(ctx, record)
		if err != nil || result.Status != rudy.StatusAccepted {
			return result, err
		}
		if err := needsAction(result); err != nil {
			return result, err
		}
		if err := retry.Wait(ctx, delay); err != nil {
			return result, err
		}
		record = *result.Task
	}
}

// Cancel 要求取消原任務一次，不自動重送。受理取消不代表程序已停止。
func (c *Client) Cancel(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return keep(record), err
	}
	return c.cancel(ctx, target, record)
}

// ConfirmStop 回傳已知的停止證據。A2A 1.0 沒有停止或資源回收證據，
// 未確認的欄位維持 nil 並回報 UnsupportedCapability，不連線。
func (c *Client) ConfirmStop(ctx context.Context, record rudy.TaskRecord) (rudy.StopEvidence, error) {
	if _, err := c.checkTask(record); err != nil {
		return record.Stop, err
	}
	return record.Stop, rudy.UnsupportedCapability
}

// Recover 有任務識別碼時查詢原任務。A2A 1.0 不能依訊息識別碼查回，
// 缺少任務識別碼時不連線，保留未知受理。
func (c *Client) Recover(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	if record.TaskID != "" || record.MessageID == "" {
		return c.Get(ctx, record)
	}
	if _, err := c.check(record); err != nil {
		return keep(record), err
	}
	record.Status = rudy.StatusUnknown
	_, err := retry.LostResponse(record, rudy.UnsupportedCapability)
	return keep(record), err
}

// Stream 送出一次工作並訂閱事件，直到任務結束。名片未宣告串流時不送件。
// OnTask 在首次取得任務識別碼時、任何 OnEvent 之前呼叫一次。
func (c *Client) Stream(ctx context.Context, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	if !opts.RemoteDeadline.IsZero() {
		return a2a.NewResult(rudy.StatusNotSent), &rudy.Error{Kind: rudy.UnsupportedCapability, Reason: "remote deadline is not supported"}
	}
	live, cancel := c.policy.WaitContext(ctx)
	defer cancel()
	target, err := c.prepare(live, req, true)
	if err != nil {
		return a2a.NewResult(rudy.StatusNotSent), err
	}
	return c.stream(ctx, live, target, req, opts)
}

// Subscribe 重新訂閱原任務的事件，不送件。
func (c *Client) Subscribe(ctx context.Context, record rudy.TaskRecord, onEvent func(context.Context, rudy.Event) error) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return keep(record), err
	}
	live, cancel := c.policy.WaitContext(ctx)
	defer cancel()
	return c.subscribe(ctx, live, target, record, onEvent)
}
