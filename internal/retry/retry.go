// Package retry 管理單次操作的期限與重試。連線期限由傳輸層處理。
package retry

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/kywk/rudy"
)

type Operation uint8

const (
	Discover Operation = iota + 1
	Query
	PublicKey
	Inference
	Send
	CreateProject
	CancelTask
)

type Policy struct {
	Timeouts       rudy.Timeouts
	MaxReadRetries *int // nil 額外兩次，零停用。
	jitter         func(time.Duration) time.Duration
}

func (p Policy) limits(op Operation) (time.Duration, int, error) {
	t := p.Timeouts
	var d time.Duration
	var read bool
	switch op {
	case Discover:
		d, read = t.Discover, true
	case Query, PublicKey:
		d, read = t.Query, true
	case Inference:
		d = t.Inference
		if d == 0 {
			d = 120 * time.Second
		}
	case Send, CreateProject, CancelTask:
		d = t.Send
	default:
		return 0, 0, rudy.InvalidRequest
	}
	if d == 0 {
		d = 30 * time.Second
	}
	n := 2
	if p.MaxReadRetries != nil {
		n = *p.MaxReadRetries
	}
	if d < 0 || n < 0 {
		return 0, 0, rudy.InvalidConfig
	}
	if !read {
		n = 0
	}
	return d, n, nil
}

type retriesKey struct{}

// Track 讓使用回傳 context 的 Do 累計重試次數。每次公開操作各自呼叫，
// 巢狀操作才不會計入外層。計數不可並行讀寫。
func Track(ctx context.Context) (context.Context, *int) {
	n := new(int)
	return context.WithValue(ctx, retriesKey{}, n), n
}

// Do 包含退避在內只設定一次期限。call 須遵守 ctx，僅執行一次請求，
// 並在返回前完成讀取。正常查件後的下一次輪詢另呼叫 Do。
func (p Policy) Do(parent context.Context, op Operation, call func(context.Context) error) error {
	d, n, err := p.limits(op)
	if err != nil {
		return Classify(err)
	}
	ctx, cancel := context.WithTimeout(parent, d)
	defer cancel()
	deadline, _ := ctx.Deadline()
	retries, _ := parent.Value(retriesKey{}).(*int)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return Classify(err)
		}
		if !time.Now().Before(deadline) {
			return Classify(context.DeadlineExceeded)
		}
		if attempt > 0 && retries != nil {
			*retries++
		}
		err := Classify(call(ctx))
		if err == nil || attempt >= n || !temporary(err) {
			return err
		}
		if ctx.Err() != nil {
			return Classify(ctx.Err())
		}
		delay := p.backoff(attempt, err)
		if delay >= time.Until(deadline) {
			return err
		}
		if err := Wait(ctx, delay); err != nil {
			return err
		}
	}
}

func temporary(err error) bool {
	if errors.Is(err, rudy.UnknownOutcome) {
		return false
	}
	return errors.Is(err, rudy.Timeout) || errors.Is(err, rudy.Unavailable) || errors.Is(err, rudy.RateLimited)
}

func (p Policy) backoff(attempt int, err error) time.Duration {
	base := 100 * time.Millisecond << min(attempt, 6)
	jitter := p.jitter
	if jitter == nil {
		jitter = rand.N[time.Duration]
	}
	delay := base + jitter(base)
	var detail *rudy.Error
	if errors.As(err, &detail) && detail.RetryAfter != nil {
		delay = max(delay, *detail.RetryAfter)
	}
	return delay
}

// WaitContext 從呼叫端建立，不沿用已結束的送件期限。零值只受 parent 限制。
func (p Policy) WaitContext(parent context.Context) (context.Context, context.CancelFunc) {
	if p.Timeouts.Wait == 0 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, p.Timeouts.Wait)
}

// Wait 用於退避或輪詢間隔。取消只結束本機等待。
func Wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	return Classify(ctx.Err())
}

// 輪詢間隔由 minPoll 起倍增，上限為 maxPoll。
const (
	minPoll = 250 * time.Millisecond
	maxPoll = 10 * time.Second
)

// Poll 立即呼叫一次 check，之後依間隔重複，直到完成、發生錯誤或 ctx 中斷。
func Poll(ctx context.Context, check func() (done bool, err error)) error {
	for delay := minPoll; ; delay = min(2*delay, maxPoll) {
		if done, err := check(); done || err != nil {
			return err
		}
		if err := Wait(ctx, delay); err != nil {
			return err
		}
	}
}

// LostResponse 僅在請求已送出且回應遺失時使用。不可從底層錯誤推斷是否已送出。
func LostResponse(record rudy.TaskRecord, cause error) (rudy.Result, error) {
	err := Classify(cause)
	if record.TaskID == "" && (record.Status == "" || record.Status == rudy.StatusNotSent) {
		record.Status = rudy.StatusUnknown
	}
	if record.TaskID == "" && record.Status == rudy.StatusUnknown && !errors.Is(err, rudy.UnknownOutcome) {
		err = errors.Join(err, &rudy.Error{Kind: rudy.UnknownOutcome, Reason: "acceptance unconfirmed"})
	}
	return rudy.Result{Status: record.Status, TaskID: record.TaskID, Task: &record}, err
}
