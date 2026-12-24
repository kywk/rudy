package corgi

import (
	"context"
	"errors"
	"io"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
	sdk "github.com/whippet/corgi/sdks/go"
)

// errIdle 只作為取消原因，用來區分閒置逾時與呼叫端取消。
var errIdle = errors.New("stream idle")

// eventBody 回報收到的位元組，並記下讀取錯誤以區分中斷與格式錯誤。
type eventBody struct {
	io.ReadCloser
	active func()
	err    error
}

func (b *eventBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 && b.active != nil {
		b.active()
	}
	if err != nil {
		b.err = err
	}
	return n, err
}

// events 是已開啟的事件串流，不可並行使用，結束時須呼叫 close。
type events struct {
	*a2a.Assembly
	ex     *exchange
	stream *sdk.EventStream
	policy retry.Policy
	ctx    context.Context
	cancel context.CancelCauseFunc
	status rudy.Status // 尚未取得任務時的送件結果。
}

// open 開啟一次串流。ctx 只限制到收到標頭為止，live 限制整個串流。失敗時 Status 說明送件結果。
func (c *Client) open(ctx, live context.Context, base rudy.Result, start func(context.Context) (*sdk.EventStream, error)) (*events, rudy.Status, error) {
	live, cancel := context.WithCancelCause(live)
	unhook := context.AfterFunc(ctx, func() { cancel(nil) })
	ex := &exchange{task: true, streaming: true}
	stream, err := start(ex.observe(live))
	if ex.events == nil {
		defer cancel(nil)
		defer unhook()
		if err := ex.outcome(ctx, err); err != nil {
			return nil, ex.delivery(), err
		}
		status, err := a2a.Fault(ex.status, ex.header, ex.body)
		if err == nil {
			err = ex.fail(rudy.InvalidResponse)
		}
		return nil, status, err
	}
	e := &events{Assembly: a2a.NewAssembly(base), ex: ex, stream: stream, policy: c.policy, ctx: live, cancel: cancel, status: rudy.StatusUnknown}
	if !unhook() {
		// 取得標頭的同時期限已到，連線正在取消。
		e.close()
		return nil, rudy.StatusUnknown, ctx.Err()
	}
	return e, rudy.StatusAccepted, nil
}

// close 中斷連線，不影響遠端任務。
func (e *events) close() {
	e.cancel(nil)
	e.ex.events.Close()
}

// result 回傳目前彙整的結果。沒有任務時不採用任何內容，立即訊息也一樣。
func (e *events) result() rudy.Result {
	if id, _ := e.Task(); id == "" {
		return a2a.NewResult(e.status)
	}
	return e.Result()
}

// next 等待並彙整下一筆事件。發生錯誤時不可再呼叫。
func (e *events) next() (rudy.Event, error) {
	raw, err := e.read()
	if err != nil {
		return rudy.Event{}, err
	}
	if status, err := a2a.Fault(e.ex.status, e.ex.header, raw); err != nil {
		e.status = status
		return rudy.Event{}, err
	}
	event, ok := e.Apply(raw)
	if !ok || event.ProtocolEvent == "message" && event.TaskID == "" {
		return rudy.Event{}, e.ex.fail(rudy.InvalidResponse)
	}
	return event, nil
}

// read 只在等待來源時計算閒置，呼叫端處理事件的時間不計入。
func (e *events) read() ([]byte, error) {
	if err := e.interrupted(); err != nil {
		return nil, err
	}
	waiting, active, stop := e.policy.StreamContext(e.ctx)
	unhook := context.AfterFunc(waiting, func() { e.cancel(errIdle) })
	defer func() { unhook(); stop() }()
	body := e.ex.events
	body.active = active
	raw, err := e.stream.NextRaw()
	if err == nil {
		return raw, nil
	}
	if !errors.Is(err, body.err) {
		return nil, e.ex.fail(rudy.InvalidResponse)
	}
	if err := e.interrupted(); err != nil {
		return nil, err
	}
	return nil, e.ex.fail(rudy.Unavailable)
}

func (e *events) interrupted() error {
	if context.Cause(e.ctx) == errIdle {
		return context.DeadlineExceeded
	}
	return e.ctx.Err()
}

// sendStream 送件並讀到任務結束。ctx 供回呼使用，live 供 Rudy 的請求使用，另加整體期限。
func (c *Client) sendStream(ctx, live context.Context, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	result := a2a.NewResult(rudy.StatusNotSent)
	if err := validate(req); err != nil {
		return result, err
	}
	if !opts.RemoteDeadline.IsZero() {
		return result, refused(rudy.UnsupportedCapability, "remote deadline is not supported")
	}
	live, cancel := c.policy.WaitContext(live)
	defer cancel()
	first, err := c.authorize(live)
	if err != nil {
		return result, err
	}
	s, err := c.prepare(first, req, true)
	if err != nil {
		return result, err
	}
	var e *events
	status := rudy.StatusNotSent
	err = c.policy.Do(first, retry.Send, func(opening context.Context) (err error) {
		e, status, err = c.open(opening, first, a2a.NewResult(rudy.StatusUnknown), func(ctx context.Context) (*sdk.EventStream, error) {
			return c.api.StreamMessage(ctx, s.agent, s.body)
		})
		return err
	})
	if err != nil {
		return c.settle(a2a.NewResult(status), err, s)
	}
	onTask := func(id string, status rudy.Status) error {
		if opts.OnTask == nil {
			return nil
		}
		return opts.OnTask(ctx, c.record(s, id, status))
	}
	ended, err, failed := follow(ctx, e, req.RequestID, onTask, opts.OnEvent)
	result, err = c.settle(e.result(), err, s)
	switch {
	case failed != nil && err != nil:
		// 尚未取得任務識別碼，受理情況仍不明。
		return result, errors.Join(failed, err)
	case failed != nil:
		return result, failed
	case !ended:
		return result, err
	}
	return c.conclude(live, result)
}

// subscribe 的 ctx 與 live 同 sendStream。
func (c *Client) subscribe(ctx, live context.Context, record rudy.TaskRecord, onEvent func(context.Context, rudy.Event) error) (rudy.Result, error) {
	live, cancel := c.policy.WaitContext(live)
	defer cancel()
	first, err := c.begin(live, record)
	if err != nil {
		return keep(record), err
	}
	// 唯讀操作可重試，但取得標頭的期限與送件相同。
	policy := c.policy
	policy.Timeouts.Query = policy.Timeouts.Send
	base := a2a.NewResult(record.Status)
	base.TaskID = record.TaskID
	var e *events
	err = policy.Do(first, retry.Query, func(opening context.Context) (err error) {
		e, _, err = c.open(opening, first, base, func(ctx context.Context) (*sdk.EventStream, error) {
			return c.api.SubscribeToTask(ctx, published(record.Target), record.TaskID)
		})
		return err
	})
	if err != nil {
		return keep(record), err
	}
	ended, err, failed := follow(ctx, e, record.RequestID, nil, onEvent)
	result, _ := present(e.result())
	record.Status = result.Status
	result.Task = &record
	if failed != nil {
		return result, failed
	}
	if !ended {
		return result, err
	}
	return c.conclude(live, result)
}

// conclude 在串流得知任務結束後重新取得憑證並查件。
func (c *Client) conclude(ctx context.Context, known rudy.Result) (rudy.Result, error) {
	ctx, err := c.begin(ctx, *known.Task)
	if err != nil {
		return known, err
	}
	return c.finish(ctx, known)
}

// follow 依序交付事件，直到任務結束、需要呼叫端處理或中斷。
// 來源錯誤已分類，回呼的錯誤原樣分開回傳。
func follow(ctx context.Context, e *events, requestID string, onTask func(string, rudy.Status) error, onEvent func(context.Context, rudy.Event) error) (ended bool, source, callback error) {
	defer e.close()
	for {
		event, err := e.next()
		// 即使該筆事件格式不符，只要已取得識別碼就要先保存。
		if id, status := e.Task(); id != "" && onTask != nil {
			if err := onTask(id, status); err != nil {
				return false, nil, err
			}
			onTask = nil
		}
		if err != nil {
			return false, retry.Classify(err), nil
		}
		if onEvent != nil {
			event.RequestID = requestID
			if err := onEvent(ctx, event); err != nil {
				return false, nil, err
			}
		}
		if e.Done() {
			err := needsAction(e.result())
			return err == nil, err, nil
		}
	}
}
