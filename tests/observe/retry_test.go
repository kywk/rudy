// Retries 為重試策略實際再次執行的次數，不含正常輪詢（A06）。
package observe_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// failures 讓指定操作在第 n 次回傳 statuses[n-1]，零或超出範圍走預設回覆。
func failures(op string, statuses ...int) func(*call) bool {
	return func(c *call) bool {
		if c.op != op || c.n > len(statuses) || statuses[c.n-1] == 0 {
			return false
		}
		c.fail(statuses[c.n-1])
		return true
	}
}

func TestModelReadRetries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		statuses []int
		limit    *int
		retries  int
		kind     rudy.ErrorKind
	}{
		{"兩次後成功", []int{503, 429}, nil, 2, 0},
		{"耗盡", []int{503, 503, 503}, nil, 2, rudy.Unavailable},
		{"停用", []int{503}, new(0), 0, rudy.Unavailable},
		{"一次", []int{503, 503}, new(1), 1, rudy.Unavailable},
		{"再試後永久錯誤", []int{503, 401}, nil, 1, rudy.AuthenticationFailed},
		{"不可重試", []int{404}, nil, 0, rudy.UnsupportedCapability},
	}
	eachCase(t, modelCases(), func(t *testing.T, c opCase) {
		if !c.reads {
			return
		}
		for _, tc := range cases {
			var got capture
			f := newModelFake(t)
			f.hook = func(w http.ResponseWriter, _ *http.Request, n int) bool {
				if n > len(tc.statuses) {
					return false
				}
				modelError(w, tc.statuses[n-1], secretCode)
				return true
			}
			source := f.source(c.protocol, &got)
			source.MaxReadRetries = tc.limit
			res, err := c.run(testContext(t), source)
			w := c.expect()
			w.kind, w.retries = tc.kind, tc.retries
			check(t, got.one(t), source, res, err, w)
			if f.count() != tc.retries+1 {
				t.Errorf("%s：請求 %d 次", tc.name, f.count())
			}
		}
	})
}

// 推論不自動重送。
func TestInferenceHasNoRetries(t *testing.T) {
	t.Parallel()
	eachCase(t, modelCases(), func(t *testing.T, c opCase) {
		if c.reads {
			return
		}
		var got capture
		f := newModelFake(t)
		f.hook = func(w http.ResponseWriter, _ *http.Request, _ int) bool { modelError(w, 503, secretCode); return true }
		source := f.source(c.protocol, &got)
		source.MaxReadRetries = new(5)
		c.run(testContext(t), source)
		if o := got.one(t); o.Retries != 0 || f.count() != 1 {
			t.Errorf("Retries=%d 請求 %d 次", o.Retries, f.count())
		}
	})
}

// 退避中因期限或取消而沒有執行的那次不計。
func TestRetryNotExecuted(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"期限不足", "退避中取消"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var got capture
			f := newModelFake(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f.hook = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
				after := "3600"
				if mode == "退避中取消" {
					after = "3"
					time.AfterFunc(300*time.Millisecond, cancel)
				}
				w.Header().Set("Retry-After", after)
				modelError(w, 429, "rate_limit_exceeded")
				return true
			}
			source := f.source(rudy.ChatCompletions, &got)
			start := time.Now()
			err := newModel(source).CheckConnection(ctx)
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("耗時 %v", d)
			}
			check(t, got.one(t), source, outcome{}, err, expect{op: "check_connection", kind: kindOf(err)})
			if f.count() != 1 {
				t.Errorf("請求 %d 次", f.count())
			}
		})
	}
}

// 第二次嘗試在本機取憑證失敗，仍是重試策略執行過的一次。
func TestRetryFailingLocally(t *testing.T) {
	t.Parallel()
	var got capture
	f := newModelFake(t)
	f.hook = func(w http.ResponseWriter, _ *http.Request, _ int) bool { modelError(w, 503, secretCode); return true }
	source := f.source(rudy.ChatCompletions, &got)
	resolved := 0
	source.Runtime.Credentials = resolverFunc(func() (string, error) {
		if resolved++; resolved > 1 {
			return "", errors.New(secretCallback)
		}
		return secretKey, nil
	})
	newModel(source).CheckConnection(testContext(t))
	want := max(f.count()-1, 1) // 每次嘗試各取憑證時，只送出一次但再試了一次。
	if o := got.one(t); o.Retries != want {
		t.Errorf("Retries=%d，預期 %d（請求 %d 次）", o.Retries, want, f.count())
	}
}

func TestAgentRetries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, op string
		hook     func(*call) bool
		needCard bool
		retries  int
		requests int
		failed   bool
	}{
		{"check_connection", "check_connection", failures("card", 503, 503), false, 2, 3, false},
		{"discover 耗盡", "discover", failures("card", 503, 503, 503), false, 2, 3, true},
		{"send 取名片", "send", failures("card", 503), true, 1, 3, false},
		{"send 不重送", "send", failures("send", 503), false, 0, 1, true},
		{"stream 取名片", "stream", failures("card", 503, 503), false, 2, 4, false},
		{"stream 不重送", "stream", failures("stream", 503), false, 0, 2, true},
		{"get", "get", failures("get", 503, 503), false, 2, 3, false},
		{"check_status", "check_status", failures("get", 429), false, 1, 2, false},
		{"recover", "recover", failures("get", 503, 503), false, 2, 3, false},
		{"cancel 不重送", "cancel", failures("cancel", 503), false, 0, 1, true},
		{"subscribe", "subscribe", failures("subscribe", 503, 503), false, 2, 3, false},
		{"wait 耗盡", "wait", func(c *call) bool {
			if c.n == 1 {
				c.ok(taskJSON(c.taskID, working))
			} else {
				c.fail(503)
			}
			return true
		}, false, 2, 4, true},
		// 查件 1 執行中、2 失敗、3 執行中、4 與 5 失敗、6 完成：三次重試，其餘是正常輪詢。
		{"wait 累計", "wait", func(c *call) bool {
			switch c.n {
			case 1, 3:
				c.ok(taskJSON(c.taskID, working))
			case 2, 4, 5:
				c.fail(503)
			default:
				return false
			}
			return true
		}, false, 3, 6, false},
		{"wait 正常輪詢", "wait", func(c *call) bool {
			if c.n > 2 {
				return false
			}
			c.ok(taskJSON(c.taskID, working))
			return true
		}, false, 0, 3, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, c := range agentCases() {
				if c.name != tc.op {
					continue
				}
				var got capture
				f := newAgentFake(t)
				f.hook = tc.hook
				source := f.source(&got)
				if tc.needCard {
					source.Protocol = ""
				}
				_, err := c.run(testContext(t), source)
				o := got.one(t)
				if o.Retries != tc.retries || o.Failed != tc.failed || f.count() != tc.requests {
					t.Errorf("Retries=%d Failed=%v 請求 %d 次，預期 %d、%v、%d（err=%v）",
						o.Retries, o.Failed, f.count(), tc.retries, tc.failed, tc.requests, err)
				}
			}
		})
	}
}

// 同一用戶端的下一次操作重新計數。
func TestRetriesResetPerOperation(t *testing.T) {
	t.Parallel()
	var got capture
	f := newAgentFake(t)
	f.hook = failures("get", 503)
	source := f.source(&got)
	client := newAgent(source)
	for range 2 {
		if _, err := client.Get(testContext(t), savedRecord(source)); err != nil {
			t.Fatal(err)
		}
	}
	all := got.all()
	if len(all) != 2 || all[0].o.Retries != 1 || all[1].o.Retries != 0 {
		t.Errorf("%+v", all)
	}
}

// Duration 從呼叫到回傳，含重試退避與送件前的取名片。
func TestDurationCoversWholeOperation(t *testing.T) {
	t.Parallel()
	t.Run("退避", func(t *testing.T) {
		t.Parallel()
		var got capture
		f := newModelFake(t)
		f.hook = func(w http.ResponseWriter, _ *http.Request, n int) bool {
			if n > 1 {
				return false
			}
			w.Header().Set("Retry-After", "1")
			modelError(w, 429, "rate_limit_exceeded")
			return true
		}
		if err := newModel(f.source(rudy.ChatCompletions, &got)).CheckConnection(testContext(t)); err != nil {
			t.Fatal(err)
		}
		if o := got.one(t); o.Duration < time.Second || o.Retries != 1 {
			t.Errorf("Duration=%v Retries=%d", o.Duration, o.Retries)
		}
	})
	t.Run("取名片", func(t *testing.T) {
		t.Parallel()
		var got capture
		f := newAgentFake(t)
		f.hook = func(c *call) bool {
			if c.op == "card" {
				time.Sleep(200 * time.Millisecond)
			}
			return false
		}
		source := f.source(&got)
		source.Protocol = ""
		if _, err := newAgent(source).Send(testContext(t), agentRequest()); err != nil {
			t.Fatal(err)
		}
		if o := got.one(t); o.Duration < 200*time.Millisecond {
			t.Errorf("Duration=%v", o.Duration)
		}
	})
}
