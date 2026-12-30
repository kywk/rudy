package retry

import (
	"context"
	"errors"
	"sync"
	"time"
)

// errIdle 只作為取消原因，用來區分閒置逾時與呼叫端取消。
var errIdle = errors.New("stream idle")

// Interrupted 回傳串流 context 的中斷原因，尚未中斷時為 nil。
func Interrupted(ctx context.Context) error {
	if context.Cause(ctx) == errIdle {
		return context.DeadlineExceeded
	}
	return ctx.Err()
}

// WatchIdle 開始一段等待來源的閒置計時，逾時以 cancel 中斷串流，原因由 Interrupted 判讀。
// 收到資料時呼叫 activity。取得資料後務必呼叫 stop，呼叫端處理事件的時間才不算閒置。
func (p Policy) WatchIdle(ctx context.Context, cancel context.CancelCauseFunc) (activity, stop func()) {
	waiting, activity, end := p.StreamContext(ctx)
	unhook := context.AfterFunc(waiting, func() { cancel(errIdle) })
	return activity, func() { unhook(); end() }
}

// StreamContext 從開始等待第一筆資料計時。每次收到資料呼叫 activity，
// 結束時務必呼叫 stop。閒置逾時以 context.Cause(ctx) 取得，
// activity 不延長 parent 的整體期限。
func (p Policy) StreamContext(parent context.Context) (ctx context.Context, activity func(), stop context.CancelFunc) {
	idle := p.Timeouts.StreamIdle
	if idle == 0 {
		idle = 60 * time.Second
	}
	ctx, cancel := context.WithCancelCause(parent)
	var mu sync.Mutex
	expires := time.Now().Add(idle)
	timer := time.AfterFunc(idle, func() { cancel(context.DeadlineExceeded) })
	activity = func() {
		mu.Lock()
		defer mu.Unlock()
		// 到期回呼可能已排程，不能再啟動第二個計時器。
		if ctx.Err() != nil || !timer.Stop() {
			return
		}
		now := time.Now()
		if !now.Before(expires) {
			cancel(context.DeadlineExceeded)
			return
		}
		expires = now.Add(idle)
		timer.Reset(idle)
	}
	stop = func() {
		mu.Lock()
		defer mu.Unlock()
		timer.Stop()
		cancel(context.Canceled)
	}
	return ctx, activity, stop
}
