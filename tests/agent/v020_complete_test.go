// RU-28：C5「已完成但沒有成果的外部 Agent 任務查件一次」的黑箱驗收，
// 只依 docs/tracking/v1/v0.2.0.md，經 runner.Runner 呼叫。
package agent_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/runner"
)

const (
	v020Schema = `{"type":"object","required":["answer"],"properties":{"answer":{"const":42}}}`
	v020Data   = `[{"artifactId":"a1","parts":[{"data":{"answer":42},"mediaType":"application/json"}]}]`
	v020Wrong  = `[{"artifactId":"a1","parts":[{"data":{"answer":41},"mediaType":"application/json"}]}]`
)

// v020Omitted 是約定中三種「沒有成果」的寫法。
var v020Omitted = []struct{ name, artifacts string }{{"缺少", ""}, {"null", "null"}, {"空陣列", "[]"}}

func v020Task(state, artifacts string) string {
	s := taskJSON(taskID, state)
	if artifacts != "" {
		s = s[:len(s)-1] + `,"artifacts":` + artifacts + `}`
	}
	return s
}

// v020Fake 的送件回覆 send 包成 {"task":…}，查件由 get 處理。
func v020Fake(t *testing.T, b binding, send string, get handler) *fake {
	t.Helper()
	f := newFake(t, b)
	f.on(func(c *call) {
		switch c.op {
		case opSend:
			c.ok(`{"task":` + send + `}`)
		case opGet:
			get(c)
		default:
			c.succeed()
		}
	})
	return f
}

func v020Get(artifacts string) handler {
	return func(c *call) { c.ok(v020Task("TASK_STATE_COMPLETED", artifacts)) }
}

func v020Counts(t *testing.T, f *fake, sends, streams, gets int) {
	t.Helper()
	got := map[opKind]int{}
	for _, c := range f.ops() {
		got[c.op]++
	}
	for op, want := range map[opKind]int{opSend: sends, opStream: streams, opGet: gets, opCancel: 0, opSubscribe: 0, opOther: 0} {
		if got[op] != want {
			t.Errorf("%s 請求 %d 次，預期 %d 次", op, got[op], want)
		}
	}
}

func v020Request(schema string) rudy.Request {
	r := newRequest()
	if schema != "" {
		r.OutputSchema = []byte(schema)
	}
	return r
}

type v020Run struct {
	res    rudy.Result
	err    error
	tasks  []rudy.TaskRecord
	before []int // 每次 OnTask 被呼叫時，已收到的查件次數。
}

func v020Do(ctx context.Context, f *fake, source rudy.Source, schema string, opts rudy.RunOptions, onTask func() error) *v020Run {
	out := &v020Run{}
	opts.OnTask = func(_ context.Context, r rudy.TaskRecord) error {
		out.tasks = append(out.tasks, r)
		out.before = append(out.before, len(f.ops(opGet)))
		if onTask != nil {
			return onTask()
		}
		return nil
	}
	out.res, out.err = runner.Runner{}.Run(ctx, source, v020Request(schema), opts)
	return out
}

// onTaskOnce 要求 OnTask 恰好一次、先於任何查件，且紀錄帶任務識別碼。
func (r *v020Run) onTaskOnce(t *testing.T) {
	t.Helper()
	if len(r.tasks) != 1 {
		t.Errorf("OnTask 呼叫 %d 次，應為 1 次", len(r.tasks))
		return
	}
	if r.before[0] != 0 || r.tasks[0].TaskID != taskID {
		t.Errorf("OnTask 應在查件前收到任務紀錄：查件 %d 次，%s", r.before[0], marshal(r.tasks[0]))
	}
}

func v020Keeps(t *testing.T, f *fake, source rudy.Source, res rudy.Result) {
	t.Helper()
	assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", f.b.protocol, rudy.StatusCompleted))
}

var (
	v020Missing  = rudy.CheckResult{Status: rudy.Unverified, Reason: rudy.ReasonReceiptMissing}
	v020Verified = rudy.CheckResult{Status: rudy.Verified}
)

// 補查成功：三種省略寫法、有無 Schema。
func TestV020CompleteFetched(t *testing.T) {
	each(t, func(t *testing.T, b binding) {
		for _, omitted := range v020Omitted {
			for _, schema := range []string{"", v020Schema} {
				t.Run(omitted.name+"/schema="+map[bool]string{true: "有", false: "無"}[schema != ""], func(t *testing.T) {
					f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", omitted.artifacts), v020Get(v020Data))
					source := f.source()
					r := v020Do(testContext(t), f, source, schema, rudy.RunOptions{}, nil)
					if r.err != nil || r.res.Status != rudy.StatusCompleted || string(r.res.Data) != `{"answer":42}` {
						t.Errorf("應取得補查的成果：%+v, %v", r.res, r.err)
					}
					if r.res.Verification.Receipt != v020Missing {
						t.Errorf("回條 %+v", r.res.Verification.Receipt)
					}
					if schema != "" && r.res.Verification.Schema != v020Verified {
						t.Errorf("結構 %+v", r.res.Verification.Schema)
					}
					v020Keeps(t, f, source, r.res)
					r.onTaskOnce(t)
					v020Counts(t, f, 1, 0, 1)
				})
			}
		}
		t.Run("文字成果", func(t *testing.T) {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), v020Get(`[{"artifactId":"a1","parts":[{"text":"`+secretReply+`"}]}]`))
			r := v020Do(testContext(t), f, f.source(), "", rudy.RunOptions{}, nil)
			if r.err != nil || r.res.Text != secretReply {
				t.Errorf("%+v, %v", r.res, r.err)
			}
			v020Counts(t, f, 1, 0, 1)
		})
		t.Run("沒有 OnTask", func(t *testing.T) {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), v020Get(v020Data))
			res, err := runner.Runner{}.Run(testContext(t), f.source(), v020Request(""), rudy.RunOptions{})
			if err != nil || string(res.Data) != `{"answer":42}` {
				t.Errorf("%+v, %v", res, err)
			}
			v020Counts(t, f, 1, 0, 1)
		})
		t.Run("成果不符 Schema", func(t *testing.T) {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), v020Get(v020Wrong))
			source := f.source()
			r := v020Do(testContext(t), f, source, v020Schema, rudy.RunOptions{}, nil)
			assertKinds(t, r.err, rudy.VerificationFailed)
			if r.err != nil && sourceError(t, r.err).SourceCode != rudy.ReasonOutputMismatch {
				t.Errorf("代碼 %q", sourceError(t, r.err).SourceCode)
			}
			v020Keeps(t, f, source, r.res)
			v020Counts(t, f, 1, 0, 1)
		})
	})
}

// 補查後仍沒有成果。
func TestV020CompleteStillEmpty(t *testing.T) {
	each(t, func(t *testing.T, b binding) {
		for _, omitted := range v020Omitted {
			t.Run(omitted.name, func(t *testing.T) {
				for _, schema := range []string{"", v020Schema} {
					f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), v020Get(omitted.artifacts))
					source := f.source()
					r := v020Do(testContext(t), f, source, schema, rudy.RunOptions{}, nil)
					if schema == "" {
						if r.err != nil || r.res.Text != "" || len(r.res.Data) != 0 {
							t.Errorf("沒有 Schema 應為 completed 且無錯誤：%+v, %v", r.res, r.err)
						}
					} else {
						assertKinds(t, r.err, rudy.InvalidResponse)
						if r.res.Verification.Schema != (rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputInvalid}) {
							t.Errorf("結構 %+v", r.res.Verification.Schema)
						}
					}
					v020Keeps(t, f, source, r.res)
					r.onTaskOnce(t)
					v020Counts(t, f, 1, 0, 1)
				}
			})
		}
	})
}

// 補查失敗：保留 completed 與紀錄，回傳查件錯誤，不含 UnknownOutcome，不重送。
func TestV020CompleteQueryFails(t *testing.T) {
	cases := []struct {
		name string
		get  handler
		edit func(*rudy.Source)
		kind rudy.ErrorKind
		gets int
	}{
		{"403 不重試", func(c *call) { c.plain(403) }, nil, rudy.PermissionDenied, 1},
		{"401", func(c *call) { c.plain(401) }, nil, rudy.AuthenticationFailed, 1},
		{"503 重試到上限", func(c *call) { c.plain(503) }, nil, rudy.Unavailable, 3},
		{"503 停用重試", func(c *call) { c.plain(503) }, func(s *rudy.Source) { s.MaxReadRetries = new(int(0)) }, rudy.Unavailable, 1},
		{"逾時", func(c *call) { c.hang() }, func(s *rudy.Source) {
			s.MaxReadRetries, s.Timeouts.Query = new(int(0)), 200*time.Millisecond
		}, rudy.Timeout, 1},
		{"回應無法解析", func(c *call) { writeJSON(c.w, 200, []byte(`{`)) }, nil, rudy.InvalidResponse, 1},
	}
	each(t, func(t *testing.T, b binding) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				for _, schema := range []string{"", v020Schema} {
					f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), tc.get)
					source := f.source()
					if tc.edit != nil {
						tc.edit(&source)
					}
					r := v020Do(testContext(t), f, source, schema, rudy.RunOptions{}, nil)
					// assertKinds 要求恰好一種分類，因此也排除 UnknownOutcome。
					assertKinds(t, r.err, tc.kind)
					assertNoLeak(t, r.err)
					v020Keeps(t, f, source, r.res)
					r.onTaskOnce(t)
					v020Counts(t, f, 1, 0, tc.gets)
				}
			})
		}
		t.Run("503 一次後成功並計入重試", func(t *testing.T) {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), func(c *call) {
				if c.n == 1 {
					c.plain(503)
					return
				}
				v020Get(v020Data)(c)
			})
			source, seen := f.source(), &v020Observer{}
			source.Runtime.Observer = seen
			r := v020Do(testContext(t), f, source, "", rudy.RunOptions{}, nil)
			if r.err != nil || string(r.res.Data) != `{"answer":42}` {
				t.Errorf("%+v, %v", r.res, r.err)
			}
			v020Counts(t, f, 1, 0, 2)
			if len(seen.all) != 1 || seen.all[0].Operation != "run" || seen.all[0].Retries != 1 {
				t.Errorf("觀測 %+v", seen.all)
			}
		})
	})
}

type v020Observer struct{ all []rudy.Observation }

func (o *v020Observer) Observe(_ context.Context, x rudy.Observation) { o.all = append(o.all, x) }

// 補查得到其他狀態：保留原結果並回報 InvalidResponse。
func TestV020CompleteQueryOtherState(t *testing.T) {
	states := []string{"TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_FAILED", "TASK_STATE_CANCELED",
		"TASK_STATE_REJECTED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_AUTH_REQUIRED"}
	each(t, func(t *testing.T, b binding) {
		for _, state := range states {
			t.Run(state, func(t *testing.T) {
				t.Parallel()
				for _, schema := range []string{"", v020Schema} {
					f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), func(c *call) { c.ok(v020Task(state, v020Data)) })
					source := f.source()
					r := v020Do(testContext(t), f, source, schema, rudy.RunOptions{}, nil)
					assertKinds(t, r.err, rudy.InvalidResponse)
					v020Keeps(t, f, source, r.res)
					if len(r.res.Data) != 0 || r.res.Text != "" {
						t.Errorf("不得採用其他狀態的成果：%+v", r.res)
					}
					v020Counts(t, f, 1, 0, 1)
				}
			})
		}
		t.Run("別的任務", func(t *testing.T) {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), func(c *call) {
				c.ok(`{"id":"task-other","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":` + v020Data + `}`)
			})
			source := f.source()
			r := v020Do(testContext(t), f, source, "", rudy.RunOptions{}, nil)
			assertKinds(t, r.err, rudy.InvalidResponse)
			v020Keeps(t, f, source, r.res)
			if len(r.res.Data) != 0 {
				t.Errorf("不得採用別的任務成果：%s", r.res.Data)
			}
			v020Counts(t, f, 1, 0, 1)
		})
	})
}

// OnTask 失敗時不查件；呼叫端在 OnTask 內取消時也不得送出查件。
func TestV020CompleteOnTask(t *testing.T) {
	each(t, func(t *testing.T, b binding) {
		for _, schema := range []string{"", v020Schema} {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), v020Get(v020Data))
			source := f.source()
			failure := errors.New("合成保存失敗")
			r := v020Do(testContext(t), f, source, schema, rudy.RunOptions{}, func() error { return failure })
			if !errors.Is(r.err, failure) || errors.Is(r.err, rudy.UnknownOutcome) {
				t.Errorf("應原樣回傳回呼錯誤：%v", r.err)
			}
			v020Keeps(t, f, source, r.res)
			r.onTaskOnce(t)
			v020Counts(t, f, 1, 0, 0)
		}
		f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), v020Get(v020Data))
		source := f.source()
		ctx, cancel := context.WithCancel(testContext(t))
		defer cancel()
		r := v020Do(ctx, f, source, "", rudy.RunOptions{}, func() error { cancel(); return nil })
		if !errors.Is(r.err, context.Canceled) || errors.Is(r.err, rudy.UnknownOutcome) {
			t.Errorf("取消應回傳 context.Canceled：%v", r.err)
		}
		v020Keeps(t, f, source, r.res)
		v020Counts(t, f, 1, 0, 0)
	})
}

// 不符條件者不補查：有成果、未完成、立即訊息、送件後由等待取得的完成狀態。
func TestV020CompleteNotApplicable(t *testing.T) {
	each(t, func(t *testing.T, b binding) {
		t.Run("送件已附成果", func(t *testing.T) {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", v020Data), v020Get(v020Data))
			r := v020Do(testContext(t), f, f.source(), v020Schema, rudy.RunOptions{}, nil)
			if r.err != nil {
				t.Errorf("%v", r.err)
			}
			v020Counts(t, f, 1, 0, 0)
		})
		for _, state := range []string{"TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_REJECTED"} {
			t.Run(state, func(t *testing.T) {
				f := v020Fake(t, b, v020Task(state, ""), v020Get(v020Data))
				v020Do(testContext(t), f, f.source(), "", rudy.RunOptions{}, nil)
				v020Counts(t, f, 1, 0, 0)
			})
		}
		t.Run("立即訊息", func(t *testing.T) {
			for _, schema := range []string{"", v020Schema} {
				f := newFake(t, b)
				f.on(func(c *call) {
					c.ok(`{"message":{"messageId":"reply-1","role":"ROLE_AGENT","parts":[{"text":"合成立即回覆"}]}}`)
				})
				r := v020Do(testContext(t), f, f.source(), schema, rudy.RunOptions{}, nil)
				if len(r.tasks) != 0 {
					t.Errorf("立即訊息不呼叫 OnTask：%d", len(r.tasks))
				}
				if schema == "" && r.err != nil {
					t.Errorf("%v", r.err)
				}
				if schema != "" {
					assertKinds(t, r.err, rudy.InvalidResponse)
				}
				v020Counts(t, f, 1, 0, 0)
			}
		})
		// 約定的條件是「送件或串流回報 completed」，等待取得的完成狀態本身就是查件。
		t.Run("受理後等待到無成果", func(t *testing.T) {
			for _, schema := range []string{"", v020Schema} {
				f := v020Fake(t, b, v020Task("TASK_STATE_WORKING", ""), v020Get(""))
				r := v020Do(testContext(t), f, f.source(), schema, rudy.RunOptions{}, nil)
				if schema == "" && r.err != nil {
					t.Errorf("%v", r.err)
				}
				if schema != "" {
					assertKinds(t, r.err, rudy.InvalidResponse)
				}
				v020Counts(t, f, 1, 0, 1)
			}
		})
	})
}

// agent.Send 與 agent.Stream 行為不變，不補查。
func TestV020CompleteDirectClientUnchanged(t *testing.T) {
	each(t, func(t *testing.T, b binding) {
		for _, schema := range []string{"", v020Schema} {
			f := v020Fake(t, b, v020Task("TASK_STATE_COMPLETED", ""), v020Get(v020Data))
			res, err := newClient(t, f.source()).Send(testContext(t), v020Request(schema))
			if schema == "" && err != nil || schema != "" && !errors.Is(err, rudy.InvalidResponse) || len(res.Data) != 0 {
				t.Errorf("Send：%+v, %v", res, err)
			}
			v020Counts(t, f, 1, 0, 0)

			s := newStreamFake(t, b, emit(`{"task":`+v020Task("TASK_STATE_COMPLETED", "")+`}`))
			res, err = newClient(t, s.source()).Stream(testContext(t), v020Request(schema), rudy.RunOptions{OnEvent: (&recorder{}).event})
			if schema == "" && err != nil || schema != "" && !errors.Is(err, rudy.InvalidResponse) || len(res.Data) != 0 {
				t.Errorf("Stream：%+v, %v", res, err)
			}
			v020Counts(t, s, 0, 1, 0)
		}
	})
}

// 串流回報 completed。
func TestV020CompleteStream(t *testing.T) {
	completedTask := `{"task":` + v020Task("TASK_STATE_COMPLETED", "") + `}`
	working := taskEvent("TASK_STATE_WORKING")
	done := `{"statusUpdate":{"taskId":"` + taskID + `","contextId":"ctx-synthetic","status":{"state":"TASK_STATE_COMPLETED"}}}`
	data := artifactEvent("a1", false, `{"data":{"answer":42},"mediaType":"application/json"}`)

	each(t, func(t *testing.T, b binding) {
		do := func(t *testing.T, schema string, get handler, onTask func() error, events ...string) (*fake, rudy.Source, *v020Run, *recorder) {
			f := newStreamFake(t, b, nil)
			f.on(func(c *call) {
				if c.op == opGet {
					get(c)
					return
				}
				emit(events...)(c)
			})
			source, rec := f.source(), &recorder{}
			r := v020Do(testContext(t), f, source, schema, rudy.RunOptions{OnEvent: rec.event}, onTask)
			return f, source, r, rec
		}
		for name, events := range map[string][]string{"完成的任務事件": {completedTask}, "狀態更新完成": {working, done}} {
			t.Run(name, func(t *testing.T) {
				for _, schema := range []string{"", v020Schema} {
					f, source, r, rec := do(t, schema, v020Get(v020Data), nil, events...)
					if r.err != nil || r.res.Status != rudy.StatusCompleted || string(r.res.Data) != `{"answer":42}` {
						t.Errorf("%+v, %v", r.res, r.err)
					}
					v020Keeps(t, f, source, r.res)
					r.onTaskOnce(t)
					v020Counts(t, f, 0, 1, 1)
					// 補查的成果不得另外變成串流事件。
					if len(rec.events) != len(events) {
						t.Errorf("事件 %d 個，應為 %d 個", len(rec.events), len(events))
					}
				}
			})
		}
		t.Run("串流已有成果", func(t *testing.T) {
			f, _, r, _ := do(t, v020Schema, v020Get(v020Data), nil, working, data, done)
			if r.err != nil || string(r.res.Data) != `{"answer":42}` {
				t.Errorf("%+v, %v", r.res, r.err)
			}
			v020Counts(t, f, 0, 1, 0)
		})
		t.Run("仍無成果", func(t *testing.T) {
			for _, schema := range []string{"", v020Schema} {
				f, source, r, _ := do(t, schema, v020Get("[]"), nil, completedTask)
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
		t.Run("補查失敗與狀態不符", func(t *testing.T) {
			for _, tc := range []struct {
				get  handler
				kind rudy.ErrorKind
			}{
				{func(c *call) { c.plain(http.StatusForbidden) }, rudy.PermissionDenied},
				{func(c *call) { c.ok(v020Task("TASK_STATE_WORKING", "")) }, rudy.InvalidResponse},
			} {
				f, source, r, _ := do(t, v020Schema, tc.get, nil, completedTask)
				assertKinds(t, r.err, tc.kind)
				v020Keeps(t, f, source, r.res)
				v020Counts(t, f, 0, 1, 1)
			}
		})
		t.Run("OnTask 失敗", func(t *testing.T) {
			failure := errors.New("合成保存失敗")
			f, _, r, _ := do(t, "", v020Get(v020Data), func() error { return failure }, completedTask)
			if !errors.Is(r.err, failure) || len(r.tasks) != 1 {
				t.Errorf("%v，OnTask %d 次", r.err, len(r.tasks))
			}
			v020Counts(t, f, 0, 1, 0)
		})
		t.Run("立即訊息", func(t *testing.T) {
			f, _, r, _ := do(t, "", v020Get(v020Data), nil, `{"message":{"messageId":"reply-1","role":"ROLE_AGENT","parts":[{"text":"合成立即回覆"}]}}`)
			if r.err != nil || len(r.tasks) != 0 {
				t.Errorf("%v，OnTask %d 次", r.err, len(r.tasks))
			}
			v020Counts(t, f, 0, 1, 0)
		})
		t.Run("事件順序", func(t *testing.T) {
			f := newStreamFake(t, b, nil)
			var order []string
			f.on(func(c *call) {
				if c.op == opGet {
					v020Get(v020Data)(c)
					return
				}
				emit(working, done)(c)
			})
			_, err := runner.Runner{}.Run(testContext(t), f.source(), v020Request(""), rudy.RunOptions{
				OnTask: func(context.Context, rudy.TaskRecord) error {
					order = append(order, "task", map[int]string{0: "尚未查件"}[len(f.ops(opGet))])
					return nil
				},
				OnEvent: func(context.Context, rudy.Event) error { order = append(order, "event"); return nil },
			})
			if err != nil || !slices.Contains(order, "尚未查件") {
				t.Errorf("%v %v", order, err)
			}
			t.Logf("回呼順序：%q", order)
		})
	})
}
