package retry

import (
	"context"
	"sync"
	"time"
)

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
