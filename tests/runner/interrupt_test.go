package runner_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

// 取得任務識別碼後串流中斷或閒置，改以查件等待最終結果，不再交付事件。
func TestStreamInterruptedWaitsForResult(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		events    int
		setup     func(*testing.T, *mock)
		delivered int
	}{
		{"首筆後中斷", 1, func(_ *testing.T, m *mock) { m.Fail(rudytest.Stream, rudytest.Interrupt(1)) }, 1},
		{"兩筆後中斷", 2, func(_ *testing.T, m *mock) { m.Fail(rudytest.Stream, rudytest.Interrupt(2)) }, 2},
		{"閒置逾時", 1, func(t *testing.T, m *mock) {
			m.source.Timeouts.StreamIdle = 500 * time.Millisecond
			m.stallStream(t)
		}, 1},
	} {
		for _, kind := range remote {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				t.Parallel()
				m := ready(t, kind, reply{working: 1})
				tc.setup(t, m)
				events, tasks := 0, 0
				res, err := run(t.Context(), m.source, request("cut"), rudy.RunOptions{
					OnTask:  func(context.Context, rudy.TaskRecord) error { tasks++; return nil },
					OnEvent: func(context.Context, rudy.Event) error { events++; return nil },
				})
				completed(t, res, err)
				if events != tc.delivered || tasks != 1 {
					t.Errorf("事件 %d，OnTask %d", events, tasks)
				}
				if m.Count(rudytest.Stream) != 1 || m.Count(rudytest.Send)+m.Count(rudytest.Subscribe)+m.Count(rudytest.Cancel) != 0 || m.Count(rudytest.Get) == 0 {
					t.Errorf("Stream %d，Send %d，Subscribe %d，Get %d", m.Count(rudytest.Stream), m.Count(rudytest.Send),
						m.Count(rudytest.Subscribe), m.Count(rudytest.Get))
				}
			})
		}
	}
}

// 取得任務識別碼前中斷，結果不明，不查件。
func TestStreamInterruptedBeforeTask(t *testing.T) {
	t.Parallel()
	for _, kind := range remote {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			m := ready(t, kind)
			m.Fail(rudytest.Stream, rudytest.Interrupt(0))
			res, err := run(t.Context(), m.source, request("early"), rudy.RunOptions{OnEvent: ignore})
			wantKind(t, err, rudy.UnknownOutcome, "")
			if res.Status != rudy.StatusUnknown || m.works() != 1 || m.Count(rudytest.Get)+m.Count(rudytest.Lookup) != 0 {
				t.Errorf("%+v，查件 %d", res, m.Count(rudytest.Get))
			}
		})
	}
}

// 回呼中呼叫端取消時不接手查件。
func TestStreamCanceledByCaller(t *testing.T) {
	t.Parallel()
	for _, kind := range remote {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			m := ready(t, kind, reply{working: 100})
			m.stallStream(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res, err := run(ctx, m.source, request("cancel"),
				rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { cancel(); return nil }})
			if !errors.Is(err, context.Canceled) || res.Status != rudy.StatusAccepted || res.TaskID != "task-1" {
				t.Errorf("%+v, %v", res, err)
			}
			if m.Count(rudytest.Get)+m.Count(rudytest.Cancel) != 0 {
				t.Errorf("查件 %d，取消 %d", m.Count(rudytest.Get), m.Count(rudytest.Cancel))
			}
		})
	}
}

// 需要輸入或授權、查件失敗、期限與取消，結果同各管道的 Wait。串流接手查件時亦同。
func TestWaitOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply reply
		setup func(*mock)
		limit time.Duration // Timeouts.Wait。
		stop  time.Duration // 呼叫端取消時間。
		kind  error
		code  string
	}{
		{name: "需要輸入", reply: reply{state: "TASK_STATE_INPUT_REQUIRED"}, kind: rudy.UnsupportedCapability, code: "TASK_STATE_INPUT_REQUIRED"},
		{name: "需要授權", reply: reply{state: "TASK_STATE_AUTH_REQUIRED"}, kind: rudy.UnsupportedCapability, code: "TASK_STATE_AUTH_REQUIRED"},
		{name: "查件失敗", reply: reply{working: 100}, setup: func(m *mock) { m.Fail(rudytest.Get, rudytest.Forbidden()) }, kind: rudy.PermissionDenied},
		{name: "等待期限", reply: reply{working: 100}, limit: 600 * time.Millisecond, kind: rudy.Timeout},
		{name: "呼叫端取消", reply: reply{working: 100}, stop: 600 * time.Millisecond, kind: context.Canceled},
	} {
		for _, kind := range remote {
			for _, path := range []string{"send", "stream", "interrupted"} {
				// 狀態類案例在串流中由事件得知，由各管道的串流案例驗證。
				if path == "stream" {
					continue
				}
				if kind == rudy.SourceCorgi && tc.reply.state != "" && path == "interrupted" {
					continue
				}
				t.Run(tc.name+"/"+string(kind)+"/"+path, func(t *testing.T) {
					t.Parallel()
					m := ready(t, kind, tc.reply)
					m.source.Timeouts.Wait = tc.limit
					if tc.setup != nil {
						tc.setup(m)
					}
					opts := rudy.RunOptions{}
					if path == "interrupted" {
						m.Fail(rudytest.Stream, rudytest.Interrupt(1))
						opts.OnEvent = ignore
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if tc.stop != 0 {
						time.AfterFunc(tc.stop, cancel)
					}
					start := time.Now()
					res, err := run(ctx, m.source, request("wait"), opts)
					if !errors.Is(err, tc.kind) || errors.Is(err, rudy.UnknownOutcome) {
						t.Errorf("錯誤 %v，應符合 %v", err, tc.kind)
					}
					if tc.code != "" {
						wantKind(t, err, rudy.UnsupportedCapability, tc.code)
					}
					if res.Status != rudy.StatusAccepted || res.TaskID != "task-1" || res.Task == nil {
						t.Errorf("%+v", res)
					}
					if time.Since(start) > 5*time.Second || m.works() != 1 || m.Count(rudytest.Cancel) != 0 {
						t.Errorf("耗時 %v，送件 %d，取消 %d", time.Since(start), m.works(), m.Count(rudytest.Cancel))
					}
				})
			}
		}
	}
}

// Timeouts.Wait 是串流與後續等待合計的上限。
func TestWaitLimitCoversStream(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		idle time.Duration
	}{{"中斷後查件共用期限", 1200 * time.Millisecond}, {"串流中到期", time.Minute}} {
		for _, kind := range remote {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				t.Parallel()
				m := ready(t, kind, reply{working: 100})
				m.source.Timeouts.Wait, m.source.Timeouts.StreamIdle = 2*time.Second, tc.idle
				m.stallStream(t)
				start := time.Now()
				res, err := run(t.Context(), m.source, request("limit"), rudy.RunOptions{OnEvent: ignore})
				elapsed := time.Since(start)
				wantKind(t, err, rudy.Timeout, "")
				if res.Status != rudy.StatusAccepted || res.TaskID != "task-1" {
					t.Errorf("%+v", res)
				}
				if elapsed < 1800*time.Millisecond || elapsed > 2900*time.Millisecond {
					t.Errorf("耗時 %v，應約 2 秒", elapsed)
				}
			})
		}
	}
}
