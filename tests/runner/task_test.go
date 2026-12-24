package runner_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

var remote = []rudy.SourceKind{rudy.SourceAgent, rudy.SourceCorgi}

// each 對兩種有任務的來源與兩種執行方式各跑一次。
func each(t *testing.T, f func(t *testing.T, kind rudy.SourceKind, streaming bool, opts rudy.RunOptions)) {
	t.Helper()
	for _, kind := range remote {
		for _, mode := range modes {
			t.Run(string(kind)+"/"+mode.name, func(t *testing.T) {
				t.Parallel()
				f(t, kind, mode.name == "stream", mode.opts)
			})
		}
	}
}

// A17：取得任務識別碼後、開始等待前呼叫 OnTask 恰好一次。回覆已結束的任務時仍呼叫。
func TestOnTaskBeforeWaiting(t *testing.T) {
	t.Parallel()
	for name, working := range map[string]int{"執行中": 2, "立即完成": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, kind rudy.SourceKind, streaming bool, opts rudy.RunOptions) {
				m := ready(t, kind, reply{working: working})
				var records []rudy.TaskRecord
				var order []string
				gets := -1
				opts.OnTask = func(_ context.Context, r rudy.TaskRecord) error {
					records, order, gets = append(records, r), append(order, "task"), m.Count(rudytest.Get)
					return nil
				}
				if streaming {
					opts.OnEvent = func(context.Context, rudy.Event) error { order = append(order, "event"); return nil }
				}
				res, err := run(t.Context(), m.source, request("task"), opts)
				completed(t, res, err)
				if len(records) != 1 || gets != 0 || order[0] != "task" || slices.Index(order[1:], "task") >= 0 {
					t.Fatalf("OnTask %d 次，當時查件 %d，順序 %v", len(records), gets, order)
				}
				r := records[0]
				if r.TaskID != "task-1" || r.TaskID != res.TaskID || r.MessageID != "msg-task" || r.SourceID != m.source.ID || r.Target.Kind != kind {
					t.Errorf("紀錄 %+v", r)
				}
				if res.Task == nil || res.Task.TaskID != "task-1" || res.Task.Status != rudy.StatusCompleted {
					t.Errorf("結果紀錄 %+v", res.Task)
				}
			})
		})
	}
}

// Corgi 的 Send 立即得知完成時（重送已完成的訊息）先查件再呼叫 OnTask，仍恰好一次。
func TestOnTaskAfterImmediateCompletion(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]bool{"查件成功": false, "查件失敗": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := ready(t, rudy.SourceCorgi)
			first, err := run(t.Context(), m.source, request("again"), rudy.RunOptions{})
			completed(t, first, err)
			before := m.Count(rudytest.Get)
			if fail {
				m.Fail(rudytest.Get, rudytest.Forbidden())
			}
			calls, gets := 0, 0
			res, err := run(t.Context(), m.source, request("again"), rudy.RunOptions{
				OnTask: func(_ context.Context, r rudy.TaskRecord) error {
					calls, gets = calls+1, m.Count(rudytest.Get)-before
					if r.TaskID != "task-1" || r.Status != rudy.StatusCompleted {
						t.Errorf("紀錄 %+v", r)
					}
					return nil
				}})
			if fail {
				wantKind(t, err, rudy.PermissionDenied, "")
			} else {
				completed(t, res, err)
			}
			if calls != 1 || gets != 1 || res.Status != rudy.StatusCompleted || len(m.corgi.TaskIDs()) != 1 {
				t.Errorf("OnTask %d 次，當時查件 %d 次：%+v", calls, gets, res)
			}
		})
	}
}

// 模型與立即訊息沒有任務，不呼叫 OnTask。
func TestOnTaskWithoutTask(t *testing.T) {
	t.Parallel()
	for _, kind := range []rudy.SourceKind{rudy.SourceModel, rudy.SourceAgent} {
		for _, mode := range modes {
			t.Run(string(kind)+"/"+mode.name, func(t *testing.T) {
				t.Parallel()
				m := newMock(t, kind)
				if m.agent != nil {
					m.agent.Reply(rudytest.TaskReply{Message: output})
				} else {
					m.reply(reply{})
				}
				opts := mode.opts
				opts.OnTask = func(context.Context, rudy.TaskRecord) error { t.Error("不應呼叫 OnTask"); return nil }
				res, err := run(t.Context(), m.source, request("direct"), opts)
				completed(t, res, err)
				if res.Task != nil || m.Count(rudytest.Get) != 0 {
					t.Errorf("Task %+v", res.Task)
				}
			})
		}
	}
}

// 回呼失敗時停止，原樣回傳該錯誤與目前結果，不等待、不取消、不重送。
func TestCallbackFailureStops(t *testing.T) {
	t.Parallel()
	// 回呼自行回傳 Unavailable 或 Timeout 時也不得當成串流中斷而改以查件接手。
	for name, tc := range map[string]struct {
		callback string
		err      error
	}{
		"task": {"task", errors.New("合成回呼錯誤")}, "event": {"event", errors.New("合成回呼錯誤")},
		"event 回傳 Unavailable": {"event", &rudy.Error{Kind: rudy.Unavailable}},
		"event 回傳 Timeout":     {"event", &rudy.Error{Kind: rudy.Timeout}},
	} {
		callback, sentinel := tc.callback, tc.err
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, kind rudy.SourceKind, streaming bool, opts rudy.RunOptions) {
				if callback == "event" && !streaming {
					t.Skip("沒有事件")
				}
				m := ready(t, kind, reply{working: 100})
				events := 0
				if streaming {
					opts.OnEvent = func(context.Context, rudy.Event) error {
						events++
						if callback == "event" {
							return sentinel
						}
						return nil
					}
				}
				if callback == "task" {
					opts.OnTask = func(context.Context, rudy.TaskRecord) error { return sentinel }
				}
				res, err := run(t.Context(), m.source, request("stop"), opts)
				if err != sentinel {
					t.Errorf("應原樣回傳回呼錯誤：%v", err)
				}
				if res.TaskID != "task-1" || res.Task == nil || res.Status != rudy.StatusAccepted {
					t.Errorf("應保留目前結果：%+v", res)
				}
				if callback == "event" && events != 1 || callback == "task" && events != 0 {
					t.Errorf("事件 %d 次", events)
				}
				if m.works() != 1 || m.Count(rudytest.Get)+m.Count(rudytest.Cancel)+m.Count(rudytest.Subscribe) != 0 {
					t.Errorf("查件 %d，取消 %d", m.Count(rudytest.Get), m.Count(rudytest.Cancel))
				}
			})
		})
	}
}

// 模型串流的回呼失敗同樣交還，不重新推論。
func TestModelCallbackFailure(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("合成回呼錯誤")
	m := ready(t, rudy.SourceModel)
	res, err := run(t.Context(), m.source, request("stop"),
		rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { return sentinel }})
	if !errors.Is(err, sentinel) || res.Status == rudy.StatusNotSent || m.works() != 1 {
		t.Errorf("%+v, %v，推論 %d 次", res, err, m.works())
	}
}

type ctxKey struct{}

// 回呼的 context 帶有呼叫端的值，期限與取消也只來自呼叫端。
func TestCallbackContext(t *testing.T) {
	t.Parallel()
	for name, deadline := range map[string]time.Duration{"沒有期限": 0, "呼叫端期限": time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, kind rudy.SourceKind, streaming bool, opts rudy.RunOptions) {
				m := ready(t, kind, reply{working: 1})
				m.source.Timeouts = rudy.Timeouts{Wait: time.Minute, Send: 20 * time.Second, Query: 20 * time.Second, StreamIdle: 20 * time.Second}
				ctx := context.WithValue(context.Background(), ctxKey{}, "caller")
				var want time.Time
				if deadline != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, deadline)
					defer cancel()
					want, _ = ctx.Deadline()
				}
				calls := 0
				inspect := func(got context.Context) {
					calls++
					at, ok := got.Deadline()
					if got.Value(ctxKey{}) != "caller" || got.Err() != nil || ok != (deadline != 0) || !at.Equal(want) {
						t.Errorf("回呼 context：值 %v，期限 %v %v，錯誤 %v", got.Value(ctxKey{}), at, ok, got.Err())
					}
				}
				opts.OnTask = func(c context.Context, _ rudy.TaskRecord) error { inspect(c); return nil }
				if streaming {
					opts.OnEvent = func(c context.Context, _ rudy.Event) error { inspect(c); return nil }
				}
				res, err := run(ctx, m.source, request("ctx"), opts)
				completed(t, res, err)
				if calls == 0 {
					t.Error("沒有回呼")
				}
			})
		})
	}
}
