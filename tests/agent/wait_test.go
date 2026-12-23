// RU-11：Wait 的輪詢間隔與停止條件，任何情況都不送取消（A11）。
package agent_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// polling 前 working 次回 working，之後回 final。
func polling(working int, final string) handler {
	return func(c *call) {
		if c.n <= working {
			c.ok(taskJSON(c.taskID, "TASK_STATE_WORKING"))
			return
		}
		c.ok(final)
	}
}

func TestWaitTerminal(t *testing.T) {
	t.Parallel()
	for _, s := range states {
		if s.status == rudy.StatusAccepted {
			continue
		}
		t.Run(s.state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				f.on(polling(2, fullTask(s.state, "", rawArtifacts, "")))
				source := f.source()
				record := savedRecord(source, rudy.StatusAccepted)
				res, err := newClient(t, source).Wait(testContext(t), record)
				if err != nil {
					t.Fatalf("Wait: %v", err)
				}
				record.Status = s.status
				assertRecord(t, res, record)
				assertOutput(t, res, "甲乙\n丙", rawData, rawArtifacts)
				assertMetadata(t, res, "a2a.state", `"`+s.state+`"`)
				assertUnverified(t, res)
				assertNoStop(t, res.Task.Stop)
				f.assertCounts(t, 0, 0, 3, 0)
				for _, c := range f.ops(opGet) {
					assertNoHistory(t, c)
				}
			})
		})
	}
}

// 未結束的工作中狀態繼續等待。
func TestWaitThroughSubmitted(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) {
			state := []string{"TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED"}
			c.ok(taskJSON(c.taskID, state[min(c.n, len(state))-1]))
		})
		source := needCard(f.source())
		res, err := newClient(t, source).Wait(testContext(t), savedRecord(f.source(), rudy.StatusAccepted))
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		assertStatus(t, res.Status, rudy.StatusCompleted)
		f.assertCounts(t, 0, 0, 3, 0)
	})
}

// assertGaps 核對查件間隔。下限防止過快輪詢，上限容許排程延遲。
func assertGaps(t *testing.T, start time.Time, calls []*call, want ...time.Duration) {
	t.Helper()
	if len(calls) != len(want)+1 {
		t.Fatalf("查件 %d 次，預期 %d 次", len(calls), len(want)+1)
	}
	if d := calls[0].at.Sub(start); d > 200*time.Millisecond {
		t.Errorf("首次查件延遲 %v，應立即查詢", d)
	}
	for i, w := range want {
		gap := calls[i+1].at.Sub(calls[i].at)
		upper := w + w/4 + 200*time.Millisecond
		if gap < w-w/20 || gap > upper {
			t.Errorf("第 %d 個間隔 %v，預期約 %v", i+1, gap, w)
		}
	}
}

func TestWaitBackoff(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(polling(4, taskJSON(taskID, "TASK_STATE_COMPLETED")))
		source := f.source()
		client := newClient(t, source)
		start := time.Now()
		if _, err := client.Wait(testContext(t), savedRecord(source, rudy.StatusAccepted)); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		assertGaps(t, start, f.ops(opGet), 250*time.Millisecond, 500*time.Millisecond, time.Second, 2*time.Second)
	})
}

// 間隔上限 10 秒，需要約 26 秒。
func TestWaitBackoffCap(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("-short 略過長時間輪詢")
	}
	f := newFake(t, httpJSON)
	f.on(polling(7, taskJSON(taskID, "TASK_STATE_COMPLETED")))
	source := f.source()
	client := newClient(t, source)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := client.Wait(ctx, savedRecord(source, rudy.StatusAccepted)); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	calls := f.ops(opGet)
	if len(calls) != 8 {
		t.Fatalf("查件 %d 次", len(calls))
	}
	if d := calls[0].at.Sub(start); d > 200*time.Millisecond {
		t.Errorf("首次查件延遲 %v", d)
	}
	if gap := calls[6].at.Sub(calls[5].at); gap < 7600*time.Millisecond || gap > 9500*time.Millisecond {
		t.Errorf("第 6 個間隔 %v，預期約 8s", gap)
	}
	if gap := calls[7].at.Sub(calls[6].at); gap < 9500*time.Millisecond || gap > 12*time.Second {
		t.Errorf("第 7 個間隔 %v，預期上限 10s", gap)
	}
}

func TestWaitNeedsInput(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"TASK_STATE_INPUT_REQUIRED", "TASK_STATE_AUTH_REQUIRED"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				f.on(polling(1, fullTask(state, secretReply, "", "")))
				source := f.source()
				record := savedRecord(source, rudy.StatusAccepted)
				res, err := newClient(t, source).Wait(testContext(t), record)
				assertKinds(t, err, rudy.UnsupportedCapability)
				assertNoLeak(t, err)
				if got := sourceError(t, err).SourceCode; got != state {
					t.Errorf("SourceCode = %q", got)
				}
				assertRecord(t, res, record)
				assertMetadata(t, res, "a2a.state", `"`+state+`"`)
				if res.Text != secretReply {
					t.Errorf("Text = %q，應帶狀態訊息", res.Text)
				}
				f.assertCounts(t, 0, 0, 2, 0)
			})
		})
	}
}

// 單次查件失敗即回傳，不自行繼續輪詢。
func TestWaitQueryFailure(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		fail     handler
		retries  *int
		attempts int // 失敗那次查件的請求數。
		kind     rudy.ErrorKind
	}{
		{"撤權", status(403), nil, 1, rudy.PermissionDenied},
		{"任務不存在", func(c *call) { c.named(namedErrors[4]) }, nil, 1, rudy.InvalidRequest},
		{"503 重試耗盡", status(503), nil, 3, rudy.Unavailable},
		{"503 停用重試", status(503), new(0), 1, rudy.Unavailable},
		{"識別碼不符", func(c *call) { c.ok(taskJSON("task-other", "TASK_STATE_COMPLETED")) }, nil, 1, rudy.InvalidResponse},
		{"未知狀態", func(c *call) { c.ok(taskJSON(c.taskID, "TASK_STATE_PAUSED_SYNTHETIC")) }, nil, 1, rudy.InvalidResponse},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				f.on(func(call *call) {
					if call.n <= 2 {
						call.ok(taskJSON(call.taskID, "TASK_STATE_WORKING"))
						return
					}
					c.fail(call)
				})
				source := f.source()
				source.MaxReadRetries = c.retries
				record := savedRecord(source, rudy.StatusAccepted)
				res, err := newClient(t, source).Wait(testContext(t), record)
				assertKinds(t, err, c.kind)
				assertNoLeak(t, err)
				assertRecord(t, res, record)
				f.assertCounts(t, 0, 0, 2+c.attempts, 0)
			})
		})
	}
}

// 暫時性錯誤在單次查件的重試內恢復時繼續等待。
func TestWaitContinuesAfterRetry(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) {
			switch c.n {
			case 1:
				c.ok(taskJSON(c.taskID, "TASK_STATE_WORKING"))
			case 2:
				c.plain(503)
			default:
				c.succeed()
			}
		})
		source := f.source()
		res, err := newClient(t, source).Wait(testContext(t), savedRecord(source, rudy.StatusAccepted))
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		assertStatus(t, res.Status, rudy.StatusCompleted)
		f.assertCounts(t, 0, 0, 3, 0)
	})
}

// 等待期限到為 Timeout，不送取消。呼叫端期限較早時優先。
func TestWaitDeadline(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		wait, caller time.Duration
		hang         bool
	}{
		"Timeouts.Wait": {wait: 900 * time.Millisecond, caller: 15 * time.Second},
		"呼叫端期限較早":       {wait: 15 * time.Second, caller: 900 * time.Millisecond},
		"只有呼叫端期限":       {caller: 900 * time.Millisecond},
		"查件停住":          {wait: 900 * time.Millisecond, caller: 15 * time.Second, hang: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				f.on(func(call *call) {
					if c.hang && call.n > 1 {
						call.hang()
						return
					}
					call.ok(taskJSON(call.taskID, "TASK_STATE_WORKING"))
				})
				source := f.source()
				source.Timeouts.Wait = c.wait
				record := savedRecord(source, rudy.StatusAccepted)
				client := newClient(t, source)
				ctx, cancel := context.WithTimeout(t.Context(), c.caller)
				defer cancel()
				start := time.Now()
				res, err := client.Wait(ctx, record)
				elapsed := time.Since(start)
				assertKinds(t, err, rudy.Timeout)
				assertRecord(t, res, record)
				if elapsed < 800*time.Millisecond || elapsed > 3*time.Second {
					t.Errorf("耗時 %v，預期約 900ms", elapsed)
				}
				if n := len(f.ops(opGet)); n < 2 || n > 3 {
					t.Errorf("查件 %d 次", n)
				}
				if n := len(f.ops(opCancel, opSend, opOther)); n != 0 {
					t.Errorf("出現 %d 個非查件請求", n)
				}
			})
		})
	}
}

// 呼叫端取消立即結束本機等待，不送取消。
func TestWaitCallerCancel(t *testing.T) {
	t.Parallel()
	for name, hang := range map[string]bool{"間隔中": false, "查件中": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				ctx, cancel := context.WithCancel(testContext(t))
				defer cancel()
				cancelled := make(chan time.Time, 1)
				stop := func() { cancelled <- time.Now(); cancel() }
				f.on(func(c *call) {
					// 第四次查件後的間隔是 2 秒，取消須打斷它。
					if c.n == 4 {
						if hang {
							stop()
							c.hang()
							return
						}
						time.AfterFunc(200*time.Millisecond, stop)
					}
					c.ok(taskJSON(c.taskID, "TASK_STATE_WORKING"))
				})
				source := f.source()
				record := savedRecord(source, rudy.StatusAccepted)
				res, err := newClient(t, source).Wait(ctx, record)
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v", err)
				}
				if d := time.Since(<-cancelled); d > 800*time.Millisecond {
					t.Errorf("取消後 %v 才返回", d)
				}
				assertKinds(t, err)
				assertRecord(t, res, record)
				f.assertCounts(t, 0, 0, 4, 0)
			})
		})
	}
}

func TestWaitAlreadyCancelled(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		record := savedRecord(source, rudy.StatusAccepted)
		ctx, cancel := context.WithCancel(testContext(t))
		cancel()
		res, err := newClient(t, source).Wait(ctx, record)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
		assertRecord(t, res, record)
		f.assertNoConnections(t)
	})
}
