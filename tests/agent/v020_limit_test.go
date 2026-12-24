// RU-28：C1 回應上限套用於名片、送件、查件與串流。大型案例不平行執行。
package agent_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
)

var v020Blank = bytes.Repeat([]byte(" "), 64<<10)

func v020Fill(w io.Writer, n int64) {
	for n > 0 {
		m := min(n, int64(len(v020Blank)))
		if _, err := w.Write(v020Blank[:m]); err != nil {
			return
		}
		n -= m
	}
}

// v020Sized 回覆恰好 total 位元組的 JSON 物件。
func v020Sized(c *call, total int64, body []byte) {
	c.w.Header().Set("Content-Type", "application/json")
	c.w.Write(body[:len(body)-1])
	v020Fill(c.w, total-int64(len(body)))
	c.w.Write(body[len(body)-1:])
}

func (c *call) v020Envelope(payload string) []byte {
	if c.rpc {
		return []byte(`{"jsonrpc":"2.0","id":` + string(c.rpcID) + `,"result":` + payload + `}`)
	}
	return []byte(payload)
}

func v020Context(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func TestV020DefaultAgentLimit(t *testing.T) {
	const limit = int64(32 << 20)
	for _, b := range bindings {
		for _, tc := range []struct {
			name        string
			limit, size int64
			ok          bool
		}{{"剛好", 0, limit, true}, {"多一", 0, limit + 1, false}, {"-1", -1, limit + 1, true},
			{"正數剛好", 1 << 20, 1 << 20, true}, {"正數多一", 1 << 20, 1<<20 + 1, false}} {
			client := func(t *testing.T, f *fake) *agent.Client {
				source := f.source()
				source.Network.MaxResponseBytes = tc.limit
				source.CardTrust.URL = f.cardURL() // 讓 Send 也取名片。
				return newClient(t, source)
			}
			t.Run(b.name+"/名片/"+tc.name, func(t *testing.T) {
				f := newFake(t, b)
				card := marshal(f.cardDoc())
				f.onCard(func(c *call) { v020Sized(c, tc.size, card) })
				res, err := client(t, f).Send(v020Context(t), newRequest())
				sends := 0
				if tc.ok {
					sends = 1
					if err != nil {
						t.Errorf("%v", err)
					}
				} else {
					assertKinds(t, err, rudy.InvalidResponse)
					assertStatus(t, res.Status, rudy.StatusNotSent)
				}
				f.assertCounts(t, 1, sends, 0, 0)
			})
			t.Run(b.name+"/送件/"+tc.name, func(t *testing.T) {
				f := newFake(t, b)
				f.on(func(c *call) {
					v020Sized(c, tc.size, c.v020Envelope(`{"task":`+taskJSON(taskID, "TASK_STATE_WORKING")+`}`))
				})
				res, err := client(t, f).Send(v020Context(t), newRequest())
				if tc.ok {
					if err != nil || res.Status != rudy.StatusAccepted {
						t.Errorf("%q, %v", res.Status, err)
					}
				} else {
					assertKinds(t, err, rudy.InvalidResponse, rudy.UnknownOutcome)
					assertStatus(t, res.Status, rudy.StatusUnknown)
				}
				f.assertCounts(t, 1, 1, 0, 0)
			})
			t.Run(b.name+"/查件/"+tc.name, func(t *testing.T) {
				f := newFake(t, b)
				c := client(t, f)
				sent, err := c.Send(v020Context(t), newRequest())
				if err != nil || sent.Task == nil {
					t.Fatalf("%v", err)
				}
				f.on(func(c *call) { v020Sized(c, tc.size, c.v020Envelope(taskJSON(taskID, "TASK_STATE_COMPLETED"))) })
				_, err = c.Get(v020Context(t), *sent.Task)
				if tc.ok && err != nil {
					t.Errorf("%v", err)
				}
				if !tc.ok {
					assertKinds(t, err, rudy.InvalidResponse)
				}
				if n := len(f.ops(opGet)); n != 1 {
					t.Errorf("查件 %d 次", n)
				}
			})
		}
	}
}

// v020Stream 回覆總長恰好 size 位元組的事件串流：註解行之後接一個完成事件。
func v020Stream(size int64) handler {
	return func(c *call) {
		s := c.stream()
		last := "data: " + s.envelope(`{"task":`+taskJSON(taskID, "TASK_STATE_COMPLETED")+`}`) + "\n\n"
		line := append(append([]byte(":"), v020Blank[:4094]...), '\n')
		for n := size - int64(len(last)); n > 0; {
			m := int64(len(line))
			if n <= m {
				m = n
			} else if n < m+2 {
				m = n - 2
			}
			if _, err := c.w.Write(append(line[:m-1:m-1], '\n')); err != nil {
				return
			}
			n -= m
		}
		s.write(last)
	}
}

// 事件串流以整條串流的 256 MiB 計算。超限的分類以明確設定的同一上限為對照：
// v0.1.2 的 A2A 串流超限回報 Unavailable 加 UnknownOutcome，不是 InvalidResponse。
func TestV020DefaultAgentStreamLimit(t *testing.T) {
	do := func(t *testing.T, b binding, limit, size int64) (rudy.Result, *recorder, error) {
		f := newStreamFake(t, b, v020Stream(size))
		source := f.source()
		source.Network.MaxResponseBytes = limit
		rec := &recorder{}
		res, err := newClient(t, source).Stream(v020Context(t), newRequest(), rec.options())
		f.assertStreamCounts(t, 1, 1, 0)
		return res, rec, err
	}
	for _, b := range bindings {
		for _, tc := range []struct {
			name        string
			limit, size int64
			over        int64 // 非零表示超限，值為對照用的明確上限。
		}{{"超過一般上限仍可", 0, 32<<20 + 1, 0}, {"剛好", 0, 256 << 20, 0}, {"多一", 0, 256<<20 + 1, 256 << 20},
			{"正數剛好", 1 << 20, 1 << 20, 0}, {"正數多一", 1 << 20, 1<<20 + 1, 1 << 20}} {
			// 256 MiB 只需在一種繫結驗證邊界。
			if tc.size > 33<<20 && b.name != httpJSON.name {
				continue
			}
			t.Run(b.name+"/"+tc.name, func(t *testing.T) {
				res, rec, err := do(t, b, tc.limit, tc.size)
				if tc.over == 0 {
					if err != nil || res.Status != rudy.StatusCompleted {
						t.Errorf("%q, %v", res.Status, err)
					}
					return
				}
				want, _, wantErr := do(t, b, tc.over, tc.size)
				if !errors.Is(err, rudy.UnknownOutcome) || res.Status != want.Status || len(rec.tasks) != 0 {
					t.Errorf("超過上限：%q, %v，OnTask %d 次", res.Status, err, len(rec.tasks))
				}
				for k := rudy.InvalidConfig; k <= rudy.UnknownOutcome; k++ {
					if errors.Is(err, k) != errors.Is(wantErr, k) {
						t.Errorf("分類與明確上限不同：%v，對照組 %v", err, wantErr)
						break
					}
				}
				t.Logf("對照組：%q %q", want.Status, wantErr)
			})
		}
	}
}

func TestV020AgentNegativeLimit(t *testing.T) {
	for _, limit := range []int64{-2, math.MinInt64} {
		f := newFake(t, httpJSON)
		source := f.source()
		source.Network.MaxResponseBytes = limit
		if _, err := agent.New(source); !errors.Is(err, rudy.InvalidConfig) {
			t.Errorf("New(%d)：%v", limit, err)
		}
		f.assertNoConnections(t)
	}
}
