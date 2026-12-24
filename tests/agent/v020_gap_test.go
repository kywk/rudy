// RU-28 第二階段：v0.2.0 的 C1、C5、C6 補充約定。
package agent_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/runner"
)

func v020Noted(state, text, artifacts string) string {
	s := `{"id":"` + taskID + `","contextId":"ctx-synthetic","status":{"state":"` + state +
		`","message":{"messageId":"note-1","role":"ROLE_AGENT","parts":[{"text":` + string(marshal(text)) + `}]}}`
	if artifacts != "" {
		s += `,"artifacts":` + artifacts
	}
	return s + `}`
}

// 補查後只有狀態訊息文字：符合 Schema 視為通過，沿用 VerifyOutput。
func TestV020CompleteStatusText(t *testing.T) {
	plain := v020Task("TASK_STATE_COMPLETED", "")
	matching := v020Noted("TASK_STATE_COMPLETED", `{"answer":42}`, "")
	wrong := v020Noted("TASK_STATE_COMPLETED", `{"answer":41}`, "")
	prose := v020Noted("TASK_STATE_COMPLETED", "合成說明文字", "")
	verified := rudy.CheckResult{Status: rudy.Verified}
	invalid := rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputInvalid}
	mismatch := rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputMismatch}
	each(t, func(t *testing.T, b binding) {
		for _, tc := range []struct {
			name      string
			send, get string
			schema    rudy.CheckResult
			kinds     []rudy.ErrorKind
		}{
			{"查件文字符合", plain, matching, verified, nil},
			{"送件與查件文字都符合", matching, matching, verified, nil},
			{"送件不符而查件符合", wrong, matching, verified, nil},
			{"查件文字不符", plain, wrong, mismatch, []rudy.ErrorKind{rudy.VerificationFailed}},
			{"查件文字不是 JSON", plain, prose, invalid, []rudy.ErrorKind{rudy.InvalidResponse}},
			{"只有送件文字符合", matching, plain, invalid, []rudy.ErrorKind{rudy.InvalidResponse}},
		} {
			for _, streaming := range []bool{false, true} {
				t.Run(tc.name+map[bool]string{true: "/串流", false: "/送件"}[streaming], func(t *testing.T) {
					f := newStreamFake(t, b, nil)
					f.on(func(c *call) {
						switch c.op {
						case opSend:
							c.ok(`{"task":` + tc.send + `}`)
						case opStream:
							c.stream().send(`{"task":` + tc.send + `}`)
						case opGet:
							c.ok(tc.get)
						}
					})
					source := f.source()
					opts := rudy.RunOptions{}
					if streaming {
						opts.OnEvent = (&recorder{}).event
					}
					r := v020Do(testContext(t), f, source, v020Schema, opts, nil)
					if tc.kinds == nil {
						if r.err != nil {
							t.Errorf("%v", r.err)
						}
					} else {
						assertKinds(t, r.err, tc.kinds...)
					}
					if r.res.Verification.Schema != tc.schema {
						t.Errorf("結構 %+v，應為 %+v", r.res.Verification.Schema, tc.schema)
					}
					v020Keeps(t, f, source, r.res)
					r.onTaskOnce(t)
					v020Counts(t, f, map[bool]int{false: 1}[streaming], map[bool]int{true: 1}[streaming], 1)
				})
			}
		}
	})
}

// 補查失敗或狀態不符：結構重設為 unverified，整體回到回條的狀態。
func TestV020CompleteResetsSchema(t *testing.T) {
	receipt := rudy.CheckResult{Status: rudy.Unverified, Reason: rudy.ReasonReceiptMissing}
	want := rudy.Verification{Status: rudy.Unverified, Reason: rudy.ReasonReceiptMissing, Receipt: receipt,
		Schema: rudy.CheckResult{Status: rudy.Unverified}}
	each(t, func(t *testing.T, b binding) {
		for _, send := range []string{v020Task("TASK_STATE_COMPLETED", ""), v020Noted("TASK_STATE_COMPLETED", `{"answer":41}`, "")} {
			for _, get := range []handler{func(c *call) { c.plain(403) }, func(c *call) { c.ok(v020Task("TASK_STATE_WORKING", "")) }} {
				for _, streaming := range []bool{false, true} {
					f := newStreamFake(t, b, nil)
					f.on(func(c *call) {
						switch c.op {
						case opSend:
							c.ok(`{"task":` + send + `}`)
						case opStream:
							c.stream().send(`{"task":` + send + `}`)
						case opGet:
							get(c)
						}
					})
					opts := rudy.RunOptions{}
					if streaming {
						opts.OnEvent = (&recorder{}).event
					}
					r := v020Do(testContext(t), f, f.source(), v020Schema, opts, nil)
					// 保留的是送件或串流的原結果，不是失敗查件留下的內容。
					if noted := strings.Contains(send, "note-1"); noted != (r.res.Text == `{"answer":41}`) {
						t.Errorf("原結果的文字 %q", r.res.Text)
					}
					if string(r.res.Metadata["a2a.contextId"]) != `"ctx-synthetic"` {
						t.Errorf("原結果的 Metadata：%s", r.res.Metadata["a2a.contextId"])
					}
					if r.err == nil || errors.Is(r.err, rudy.UnknownOutcome) {
						t.Errorf("%v", r.err)
					}
					if r.res.Verification != want {
						t.Errorf("驗證 %+v，應為 %+v", r.res.Verification, want)
					}
					if len(f.ops(opGet)) != 1 {
						t.Errorf("查件 %d 次", len(f.ops(opGet)))
					}
				}
			}
		}
	})
}

// 串流已完成且沒有成果、有 OutputSchema，回呼回傳錯誤時補查 0 次。
// 回呼刻意回傳 Rudy 的分類，確認不會被當成來源中斷或結構失敗。
func TestV020CompleteCallbackFailure(t *testing.T) {
	completedTask := `{"task":` + v020Task("TASK_STATE_COMPLETED", "") + `}`
	working := taskEvent("TASK_STATE_WORKING")
	done := statusEvent("TASK_STATE_COMPLETED", "")
	failures := []error{errors.New("合成回呼失敗"), rudy.Unavailable, rudy.Timeout, rudy.InvalidResponse,
		&rudy.Error{Kind: rudy.InvalidResponse, SourceCode: rudy.ReasonOutputInvalid}}
	each(t, func(t *testing.T, b binding) {
		for _, tc := range []struct {
			name   string
			events []string
			task   bool // 由 OnTask 回傳錯誤，否則由第 n 次 OnEvent。
			n      int
		}{
			{"OnTask/完成事件", []string{completedTask}, true, 0},
			{"OnTask/受理事件", []string{working, done}, true, 0},
			{"OnEvent/完成事件", []string{completedTask}, false, 1},
			{"OnEvent/最後的狀態事件", []string{working, done}, false, 2},
			{"OnEvent/受理事件", []string{working, done}, false, 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, failure := range failures {
					f := newStreamFake(t, b, nil)
					f.on(func(c *call) {
						if c.op == opGet {
							v020Get(v020Data)(c)
							return
						}
						emit(tc.events...)(c)
					})
					rec := &recorder{}
					var onTask func() error
					if tc.task {
						onTask = func() error { return failure }
					} else {
						rec.onEvent = func(n int) error {
							if n == tc.n {
								return failure
							}
							return nil
						}
					}
					r := v020Do(testContext(t), f, f.source(), v020Schema, rudy.RunOptions{OnEvent: rec.event}, onTask)
					if r.err != failure {
						t.Errorf("應原樣回傳回呼錯誤 %v，實際 %v", failure, r.err)
					}
					if len(r.res.Data) != 0 {
						t.Errorf("不得有補查成果：%s", r.res.Data)
					}
					v020Counts(t, f, 0, 1, 0)
				}
			})
		}
		t.Run("回呼內取消呼叫端", func(t *testing.T) {
			f := newStreamFake(t, b, emit(completedTask))
			ctx, cancel := context.WithCancel(testContext(t))
			defer cancel()
			r := v020Do(ctx, f, f.source(), v020Schema, rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error {
				cancel()
				return nil
			}}, nil)
			if !errors.Is(r.err, context.Canceled) || errors.Is(r.err, rudy.UnknownOutcome) || r.res.Status != rudy.StatusCompleted {
				t.Errorf("%q, %v", r.res.Status, r.err)
			}
			v020Counts(t, f, 0, 1, 0)
		})
	})
}

// 受理後串流中斷，等待時取得的完成狀態不再補查。
func TestV020CompleteAfterInterrupt(t *testing.T) {
	each(t, func(t *testing.T, b binding) {
		for _, schema := range []string{"", v020Schema} {
			f := newStreamFake(t, b, nil)
			f.on(func(c *call) {
				if c.op == opGet {
					v020Get("")(c)
					return
				}
				c.stream().send(taskEvent("TASK_STATE_WORKING"))
				abort()
			})
			source := f.source()
			r := v020Do(testContext(t), f, source, schema, rudy.RunOptions{OnEvent: (&recorder{}).event}, nil)
			if schema == "" && r.err != nil {
				t.Errorf("%v", r.err)
			}
			if schema != "" {
				assertKinds(t, r.err, rudy.InvalidResponse)
			}
			v020Keeps(t, f, source, r.res)
			v020Counts(t, f, 0, 1, 1)
		}
	})
}

// C1 補充：A2A 串流超限視為中斷，Run 改用查件；查件另受一般回應上限限制。
func TestV020RunStreamOverflow(t *testing.T) {
	over := func(size int64) handler {
		return func(c *call) {
			s := c.stream()
			s.send(taskEvent("TASK_STATE_WORKING"))
			line := append(append([]byte(":"), v020Blank[:4094]...), '\n')
			for n := int64(0); n <= size; n += int64(len(line)) {
				if _, err := c.w.Write(line); err != nil {
					return
				}
			}
			s.send(statusEvent("TASK_STATE_COMPLETED", ""))
		}
	}
	for _, b := range bindings {
		for _, tc := range []struct {
			name         string
			limit        int64
			stream, get  int64
			getSucceeded bool
		}{
			{"明確上限/查件成功", 64 << 10, 64 << 10, 1 << 10, true},
			{"明確上限/查件也超限", 64 << 10, 64 << 10, 64<<10 + 1, false},
			{"預設上限/查件成功", 0, 256 << 20, 32 << 20, true},
			{"預設上限/查件超過一般上限", 0, 256 << 20, 32<<20 + 1, false},
		} {
			if tc.limit == 0 && b.name != httpJSON.name {
				continue
			}
			t.Run(b.name+"/"+tc.name, func(t *testing.T) {
				f := newStreamFake(t, b, nil)
				f.on(func(c *call) {
					if c.op == opGet {
						body := c.v020Envelope(v020Task("TASK_STATE_COMPLETED", v020Data))
						v020Sized(c, max(tc.get, int64(len(body))), body)
						return
					}
					over(tc.stream)(c)
				})
				source := f.source()
				source.Network.MaxResponseBytes = tc.limit
				tasks := 0
				res, err := runner.Runner{}.Run(v020Context(t), source, v020Request(v020Schema), rudy.RunOptions{
					OnEvent: func(context.Context, rudy.Event) error { return nil },
					OnTask:  func(context.Context, rudy.TaskRecord) error { tasks++; return nil },
				})
				if tc.getSucceeded {
					if err != nil || res.Status != rudy.StatusCompleted || string(res.Data) != `{"answer":42}` {
						t.Errorf("應由查件完成：%q, %v", res.Status, err)
					}
				} else {
					assertKinds(t, err, rudy.InvalidResponse)
					assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", b.protocol, rudy.StatusAccepted))
				}
				if tasks != 1 {
					t.Errorf("OnTask %d 次", tasks)
				}
				v020Counts(t, f, 0, 1, 1)
			})
		}
		t.Run(b.name+"/受理前超限", func(t *testing.T) {
			f := newStreamFake(t, b, func(c *call) { c.stream().write(":" + strings.Repeat("x", 128<<10) + "\n") })
			source := f.source()
			source.Network.MaxResponseBytes = 64 << 10
			res, err := runner.Runner{}.Run(testContext(t), source, v020Request(""),
				rudy.RunOptions{OnEvent: (&recorder{}).event})
			assertKinds(t, err, rudy.Unavailable, rudy.UnknownOutcome)
			assertStatus(t, res.Status, rudy.StatusUnknown)
			v020Counts(t, f, 0, 1, 0)
		})
	}
}

// C6 補充：4xx 明確拒絕仍依狀態碼分類。
func TestV020DeepErrorBody(t *testing.T) {
	body := []byte(`{"error":{"details":` + strings.Repeat("[", 20000) + strings.Repeat("]", 20000) + `}}`)
	each(t, func(t *testing.T, b binding) {
		for status, kind := range map[int]rudy.ErrorKind{400: rudy.InvalidRequest, 401: rudy.AuthenticationFailed, 403: rudy.PermissionDenied, 429: rudy.RateLimited} {
			f := newFake(t, b)
			f.on(func(c *call) { writeJSON(c.w, status, body) })
			res, err := newClient(t, f.source()).Send(testContext(t), newRequest())
			assertKinds(t, err, kind)
			assertStatus(t, res.Status, rudy.StatusRejected)
			f.assertCounts(t, 0, 1, 0, 0)
		}
	})
}

// 串流最後一筆事件沒有空行、巢狀過深，仍是格式錯誤而非中斷。
func TestV020DeepFinalEventWithoutBlankLine(t *testing.T) {
	each(t, func(t *testing.T, b binding) {
		f := newStreamFake(t, b, func(c *call) {
			s := c.stream()
			s.send(taskEvent("TASK_STATE_WORKING"))
			s.write("data: " + s.envelope(`{"task":{"metadata":`+strings.Repeat("[", 20000)))
		})
		res, err := newClient(t, f.source()).Stream(testContext(t), newRequest(), rudy.RunOptions{})
		assertKinds(t, err, rudy.InvalidResponse)
		assertStatus(t, res.Status, rudy.StatusAccepted)
		f.assertStreamCounts(t, 1, 1, 0)
	})
}
