package agent

import (
	"context"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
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

// adopt 採用該任務的回覆並更新紀錄。狀態無法辨識時保留紀錄原值。
func adopt(record rudy.TaskRecord, result rudy.Result) rudy.Result {
	if _, known := a2a.State(result); known {
		record.Status = result.Status
	}
	result.Status, result.Task = record.Status, &record
	return result
}

func (c *Client) get(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return a2a.Keep(record), err
	}
	var reply rudy.Result
	var status rudy.Status
	err = c.policy.Do(ctx, retry.Query, func(ctx context.Context) (err error) {
		reply, status, err = c.api.Get(ctx, target, record.TaskID)
		return err
	})
	if status != rudy.StatusAccepted {
		return a2a.Keep(record), err
	}
	return adopt(record, reply), err
}

func (c *Client) wait(ctx context.Context, record rudy.TaskRecord) (result rudy.Result, err error) {
	ctx, cancel := c.policy.WaitContext(ctx)
	defer cancel()
	err = retry.Poll(ctx, func() (bool, error) {
		if result, err = c.get(ctx, record); err != nil || result.Status != rudy.StatusAccepted {
			return true, err
		}
		record = *result.Task
		return false, a2a.ActionRequired(result)
	})
	return result, err
}

func (c *Client) recover(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	if record.TaskID != "" || record.MessageID == "" {
		return c.get(ctx, record)
	}
	if _, err := c.check(record); err != nil {
		return a2a.Keep(record), err
	}
	record.Status = rudy.StatusUnknown
	_, err := retry.LostResponse(record, rudy.UnsupportedCapability)
	return a2a.Keep(record), err
}

func (c *Client) cancel(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return a2a.Keep(record), err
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
	return a2a.Keep(record), err
}
