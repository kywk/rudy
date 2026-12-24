package agent

import (
	"context"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
)

// fetchCard 每次重新取得名片，核對成功後供送件沿用。
func (c *Client) fetchCard(ctx context.Context) (*a2a.Card, error) {
	if c.cardErr != nil {
		return nil, c.cardErr
	}
	var card a2a.Card
	err := c.policy.Do(ctx, retry.Discover, func(ctx context.Context) (err error) {
		card, err = c.cards.Fetch(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	c.card.Store(&card)
	return &card, nil
}

// prepare 核對請求與名片並固定目的地。串流須由名片宣告。失敗時尚未送件。
func (c *Client) prepare(ctx context.Context, req rudy.Request, streaming bool) (rudy.Target, error) {
	target := rudy.Target{Kind: rudy.SourceAgent, Protocol: c.source.Protocol, Endpoint: c.source.Endpoint}
	if err := a2a.Validate(req); err != nil {
		return target, err
	}
	if c.source.ReceiptPolicy == rudy.ReceiptRequired {
		return target, &rudy.Error{Kind: rudy.UnsupportedCapability, Reason: "agent receipts cannot be verified"}
	}
	card := c.card.Load()
	if card == nil && (streaming || c.source.Protocol == "" || c.source.CardTrust != rudy.CardTrust{}) {
		var err error
		if card, err = c.fetchCard(ctx); err != nil {
			return target, err
		}
	}
	if card == nil {
		return target, nil
	}
	if card.Extensions {
		return target, &rudy.Error{Kind: rudy.UnsupportedCapability, Reason: "agent requires protocol extensions"}
	}
	if streaming && !card.Streaming {
		return target, &rudy.Error{Kind: rudy.UnsupportedCapability, Reason: "agent does not support streaming"}
	}
	if !card.Accepts(req.Attachments) {
		return target, &rudy.Error{Kind: rudy.UnsupportedCapability, Reason: "attachment type is not supported"}
	}
	target.Protocol, target.Tenant = card.Protocol, card.Tenant
	return target, nil
}

func (c *Client) send(ctx context.Context, req rudy.Request) (rudy.Result, error) {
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

func (c *Client) record(target rudy.Target, req rudy.Request, id string, status rudy.Status) rudy.TaskRecord {
	return rudy.TaskRecord{RequestID: req.RequestID, SourceID: c.source.ID, SourceVersion: c.source.Version,
		Target: target, MessageID: req.MessageID, TaskID: id, Status: status}
}

// settle 為送件結果附上任務紀錄。未送件與立即訊息沒有紀錄。
func (c *Client) settle(result rudy.Result, err error, target rudy.Target, req rudy.Request) (rudy.Result, error) {
	if result.Status == rudy.StatusNotSent || result.TaskID == "" && result.Status == rudy.StatusCompleted {
		return result, err
	}
	record := c.record(target, req, result.TaskID, result.Status)
	if result.Status == rudy.StatusUnknown {
		// 在 Policy.Do 之外補上 UnknownOutcome，分類不保留合併後的取消錯誤。
		_, err = retry.LostResponse(record, err)
	}
	result.Task = &record
	return result, err
}

// markReceipt 依政策標示已完成的結果。A2A 1.0 沒有標準回條，不會標為已驗證。
func (c *Client) markReceipt(result rudy.Result) rudy.Result {
	if result.Status != rudy.StatusCompleted {
		return result
	}
	check := rudy.CheckResult{Status: rudy.Unverified, Reason: rudy.ReasonReceiptMissing}
	switch c.source.ReceiptPolicy {
	case rudy.ReceiptRequired:
		check.Status = rudy.VerificationFailedStatus
	case rudy.ReceiptDisabled:
		check.Reason = rudy.ReasonReceiptDisabled
	}
	result.Verification.Status, result.Verification.Reason, result.Verification.Receipt = check.Status, check.Reason, check
	return result
}

// verify 標示回條並驗證結構化成果。
func (c *Client) verify(result rudy.Result, err error, req rudy.Request) (rudy.Result, error) {
	result = c.markReceipt(result)
	if err == nil {
		result, err = rudy.VerifyOutput(result, req.OutputSchema)
	}
	return result, err
}
