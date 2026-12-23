package agent

import (
	"context"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
)

// 等待期間的查件間隔由 minPoll 起倍增。
const (
	minPoll = 250 * time.Millisecond
	maxPoll = 10 * time.Second
)

// check 在取得憑證與連線前核對紀錄屬於目前來源，並固定查件的目的地。
// 來源版本可以不同，但不可改向另一個端點查件。
func (c *Client) check(record rudy.TaskRecord) (rudy.Target, error) {
	target := record.Target
	if record.SourceID != c.source.ID {
		return target, &rudy.Error{Kind: rudy.InvalidRequest, Reason: "record belongs to another source"}
	}
	if target.Kind != rudy.SourceAgent || !a2a.SameEndpoint(target.Endpoint, c.source.Endpoint) ||
		target.Protocol != rudy.A2AHTTPJSON && target.Protocol != rudy.A2AJSONRPC ||
		c.source.Protocol != "" && target.Protocol != c.source.Protocol {
		return target, &rudy.Error{Kind: rudy.EndpointDenied, Reason: "record targets another endpoint"}
	}
	return target, nil
}

func (c *Client) checkTask(record rudy.TaskRecord) (rudy.Target, error) {
	target, err := c.check(record)
	if err == nil && record.TaskID == "" {
		err = &rudy.Error{Kind: rudy.InvalidRequest, Reason: "record has no task ID"}
	}
	return target, err
}

// keep 回傳紀錄中已確認的狀態與識別碼。
func keep(record rudy.TaskRecord) rudy.Result {
	result := a2a.NewResult(record.Status)
	result.TaskID, result.Task = record.TaskID, &record
	return result
}

// adopt 採用該任務的回覆並更新紀錄。狀態無法辨識時保留紀錄原值。
func adopt(record rudy.TaskRecord, result rudy.Result) rudy.Result {
	if _, known := a2a.State(result); known {
		record.Status = result.Status
	}
	result.Status, result.Task = record.Status, &record
	return result
}

// needsAction 說明停在需要輸入或授權的任務，繼續等待不會有進展。
func needsAction(result rudy.Result) error {
	state, _ := a2a.State(result)
	if !a2a.NeedsAction(state) {
		return nil
	}
	return &rudy.Error{Kind: rudy.UnsupportedCapability, SourceCode: state, Reason: "task requires caller action"}
}

func (c *Client) get(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return keep(record), err
	}
	var reply rudy.Result
	var status rudy.Status
	err = c.policy.Do(ctx, retry.Query, func(ctx context.Context) (err error) {
		reply, status, err = c.api.Get(ctx, target, record.TaskID)
		return err
	})
	if status != rudy.StatusAccepted {
		return keep(record), err
	}
	return adopt(record, reply), err
}

func (c *Client) wait(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	ctx, cancel := c.policy.WaitContext(ctx)
	defer cancel()
	for delay := minPoll; ; delay = min(2*delay, maxPoll) {
		result, err := c.get(ctx, record)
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

func (c *Client) recover(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	if record.TaskID != "" || record.MessageID == "" {
		return c.get(ctx, record)
	}
	if _, err := c.check(record); err != nil {
		return keep(record), err
	}
	record.Status = rudy.StatusUnknown
	_, err := retry.LostResponse(record, rudy.UnsupportedCapability)
	return keep(record), err
}

func (c *Client) cancel(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return keep(record), err
	}
	var reply rudy.Result
	status := rudy.StatusNotSent
	err = c.policy.Do(ctx, retry.CancelTask, func(ctx context.Context) (err error) {
		reply, status, err = c.api.Cancel(ctx, target, record.TaskID)
		return err
	})
	switch status {
	case rudy.StatusAccepted:
		record.Stop.CancelAccepted = new(true)
		return adopt(record, reply), err
	case rudy.StatusRejected:
		// 先前已受理是確認過的事實，再次取消被拒不改寫。
		if record.Stop.CancelAccepted == nil {
			record.Stop.CancelAccepted = new(false)
		}
	case rudy.StatusUnknown:
		// 任務已受理，不明的是取消結果。以空白紀錄補上 UnknownOutcome，不影響任務狀態。
		_, err = retry.LostResponse(rudy.TaskRecord{}, err)
	}
	return keep(record), err
}
