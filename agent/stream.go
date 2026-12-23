package agent

import (
	"context"
	"errors"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
)

// stream 開啟一次串流並讀到任務結束。ctx 供回呼使用，live 供 Rudy 的請求使用，另加整體期限。
func (c *Client) stream(ctx, live context.Context, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	if !opts.RemoteDeadline.IsZero() {
		return a2a.NewResult(rudy.StatusNotSent), &rudy.Error{Kind: rudy.UnsupportedCapability, Reason: "remote deadline is not supported"}
	}
	live, cancel := c.policy.WaitContext(live)
	defer cancel()
	target, err := c.prepare(live, req, true)
	if err != nil {
		return a2a.NewResult(rudy.StatusNotSent), err
	}
	var events *a2a.Stream
	status := rudy.StatusNotSent
	err = c.policy.Do(live, retry.Send, func(opening context.Context) (err error) {
		events, status, err = c.api.Stream(opening, live, c.policy, target, req)
		return err
	})
	if err != nil {
		return c.settle(a2a.NewResult(status), err, target, req)
	}
	onTask := func(id string, status rudy.Status) error {
		if opts.OnTask == nil {
			return nil
		}
		return opts.OnTask(ctx, c.record(target, req, id, status))
	}
	result, err, failed := follow(ctx, events, req.RequestID, onTask, opts.OnEvent)
	result, err = c.settle(result, err, target, req)
	if failed == nil {
		return result, err
	}
	if err != nil {
		// 尚未取得任務識別碼，受理情況仍不明。
		return result, errors.Join(failed, err)
	}
	return result, failed
}

// subscribe 的 ctx 與 live 同 stream。
func (c *Client) subscribe(ctx, live context.Context, record rudy.TaskRecord, onEvent func(context.Context, rudy.Event) error) (rudy.Result, error) {
	target, err := c.checkTask(record)
	if err != nil {
		return keep(record), err
	}
	live, cancel := c.policy.WaitContext(live)
	defer cancel()
	// 唯讀操作可重試，但取得標頭的期限與送件相同。
	opening := c.policy
	opening.Timeouts.Query = opening.Timeouts.Send
	var events *a2a.Stream
	err = opening.Do(live, retry.Query, func(ctx context.Context) (err error) {
		events, err = c.api.Subscribe(ctx, live, c.policy, target, record)
		return err
	})
	if err != nil {
		return keep(record), err
	}
	result, err, failed := follow(ctx, events, record.RequestID, nil, onEvent)
	record.Status = result.Status
	result.Task = &record
	if failed != nil {
		return result, failed
	}
	return result, err
}

// follow 依序交付事件並回傳彙整的結果。來源錯誤已分類，回呼的錯誤原樣分開回傳。
func follow(ctx context.Context, events *a2a.Stream, requestID string, onTask func(string, rudy.Status) error, onEvent func(context.Context, rudy.Event) error) (result rudy.Result, source, callback error) {
	defer events.Close()
	for {
		event, err := events.Next()
		// 即使該筆事件格式不符，只要已取得識別碼就要先保存。
		if id, status := events.Task(); id != "" && onTask != nil {
			if err := onTask(id, status); err != nil {
				return events.Result(), nil, err
			}
			onTask = nil
		}
		if err != nil {
			return events.Result(), retry.Classify(err), nil
		}
		if onEvent != nil {
			event.RequestID = requestID
			if err := onEvent(ctx, event); err != nil {
				return events.Result(), nil, err
			}
		}
		if events.Done() {
			result = events.Result()
			return result, needsAction(result), nil
		}
	}
}
