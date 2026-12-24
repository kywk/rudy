// RU-28：Corgi 的 v0.2.0 黑箱驗收：A15 暫停後取消、C1 回應上限、C5 行為不變、C6 巢狀上限。
package corgi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
	"github.com/kywk/rudy/runner"
)

var v020Ops = []rudytest.Operation{rudytest.GetAgent, rudytest.Card, rudytest.Keys, rudytest.Send, rudytest.Stream,
	rudytest.Get, rudytest.Cancel, rudytest.Subscribe, rudytest.Lookup}

func (g *rig) v020Snapshot() map[rudytest.Operation]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[rudytest.Operation]int{}
	for _, op := range v020Ops {
		out[op] = g.counts[op]
	}
	return out
}

// A15：別名暫停後仍可取消原任務，且不重新探索、不重新派工。
func TestV020CancelAfterPause(t *testing.T) {
	g := newRig(t, stateReply(completed, 5))
	record := g.send("pause-cancel")
	g.Pause()
	res, err := g.client().Send(t.Context(), req("pause-new"))
	if !errors.Is(err, rudy.Unavailable) || details(t, err).SourceCode != corgi.CodeAgentPaused || res.Status != rudy.StatusNotSent {
		t.Fatalf("暫停後新件應拒絕：%q, %v", res.Status, err)
	}
	before := g.v020Snapshot()
	res, err = g.client().Cancel(t.Context(), record)
	if err != nil {
		t.Fatalf("暫停後應可取消：%v", err)
	}
	wantStatus(t, res, rudy.StatusCancelled)
	if res.TaskID != record.TaskID || res.Task == nil || res.Task.Target != record.Target || res.Task.MessageID != record.MessageID {
		t.Errorf("紀錄應沿用原任務：%+v", res.Task)
	}
	if res.Task != nil && (res.Task.Stop.CancelAccepted == nil || !*res.Task.Stop.CancelAccepted) {
		t.Errorf("應記錄取消受理：%+v", res.Task.Stop)
	}
	after := g.v020Snapshot()
	for _, op := range []rudytest.Operation{rudytest.GetAgent, rudytest.Card, rudytest.Send, rudytest.Stream} {
		if after[op] != before[op] {
			t.Errorf("取消舊任務不得發出 %v：%d → %d", op, before[op], after[op])
		}
	}
	if n := after[rudytest.Cancel] - before[rudytest.Cancel]; n != 1 {
		t.Errorf("取消 %d 次", n)
	}
	got, err := g.client().Get(t.Context(), *res.Task)
	if err != nil || got.Status != rudy.StatusCancelled {
		t.Errorf("取消後查件：%q, %v", got.Status, err)
	}
	g.Resume()
}

// v020Pad 在回應本文結尾大括號前塞入空白，使總長恰好 total。
func v020Pad(total int) func(http.Header, []byte) []byte {
	return func(_ http.Header, body []byte) []byte {
		body = bytes.TrimSpace(body)
		out := append(make([]byte, 0, total), body[:len(body)-1]...)
		out = append(out, bytes.Repeat([]byte(" "), total-len(body))...)
		return append(out, body[len(body)-1])
	}
}

func v020Context(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// 探索、名片、公鑰、送件與查件都套用 32 MiB。大型案例不平行執行。
func TestV020DefaultLimit(t *testing.T) {
	const limit = 32 << 20
	for _, tc := range []struct {
		name string
		op   rudytest.Operation
	}{{"別名查詢", rudytest.GetAgent}, {"名片", rudytest.Card}, {"公鑰", rudytest.Keys}, {"送件", rudytest.Send}, {"查件", rudytest.Get}} {
		do := func(t *testing.T, setting int64, size int) (*rig, rudy.Result, error) {
			g := newRig(t)
			g.source.Network.MaxResponseBytes = setting
			g.set(tc.op, func(c *call) { c.edit(v020Pad(size)) })
			res, err := runner.Runner{}.Run(v020Context(t), g.source, req("limit"), rudy.RunOptions{})
			return g, res, err
		}
		t.Run(tc.name+"/剛好", func(t *testing.T) {
			if _, res, err := do(t, 0, limit); err != nil || res.Status != rudy.StatusCompleted {
				t.Errorf("應完整完成：%q, %v", res.Status, err)
			}
		})
		// 超過預設時，分類、狀態、驗證與請求次數須和明確設定 32 MiB 相同。
		t.Run(tc.name+"/多一", func(t *testing.T) {
			explicit, want, wantErr := do(t, limit, limit+1)
			g, res, err := do(t, 0, limit+1)
			if wantErr == nil {
				t.Errorf("對照組超過上限應有錯誤：%q", want.Status)
			}
			if res.Status != want.Status || res.Verification != want.Verification {
				t.Errorf("結果 %q %+v，對照組 %q %+v", res.Status, res.Verification, want.Status, want.Verification)
			}
			for k := rudy.InvalidConfig; k <= rudy.UnknownOutcome; k++ {
				if errors.Is(err, k) != errors.Is(wantErr, k) {
					t.Errorf("分類不同：%v，對照組 %v", err, wantErr)
					break
				}
			}
			got, expected := g.v020Snapshot(), explicit.v020Snapshot()
			for _, op := range v020Ops {
				if got[op] != expected[op] {
					t.Errorf("%v 請求 %d 次，對照組 %d 次", op, got[op], expected[op])
				}
			}
			if expected[rudytest.Send] > 1 {
				t.Errorf("對照組送件 %d 次", expected[rudytest.Send])
			}
			t.Logf("對照組：%q %v %v", want.Status, wantErr, expected)
		})
	}
	t.Run("串流超過一般上限仍可", func(t *testing.T) {
		g := newRig(t)
		g.set(rudytest.Stream, func(c *call) {
			c.edit(func(_ http.Header, body []byte) []byte {
				line := ":" + strings.Repeat(" ", 4094) + "\n"
				return append([]byte(strings.Repeat(line, limit/len(line)+1)), body...)
			})
		})
		res, err := runner.Runner{}.Run(v020Context(t), g.source, req("limit-stream"),
			rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { return nil }})
		if err != nil || res.Status != rudy.StatusCompleted {
			t.Errorf("%q, %v", res.Status, err)
		}
	})
}

// C5 不適用於 Corgi：完成但沒有成果時，仍只有原本那一次查件。
func TestV020CorgiEmptyResultUnchanged(t *testing.T) {
	strip := func(c *call) {
		c.edit(func(_ http.Header, body []byte) []byte {
			var doc map[string]any
			if err := json.Unmarshal(body, &doc); err != nil {
				c.rig.t.Error(err)
				return body
			}
			task := doc
			if inner, ok := doc["task"].(map[string]any); ok {
				task = inner
			}
			delete(task, "artifacts")
			// 模擬 Gateway 的首次回覆是 submitted，改為 completed 才會走到「送件即完成」。
			if status, ok := task["status"].(map[string]any); ok {
				status["state"] = completed
			}
			out, _ := json.Marshal(doc)
			return out
		})
	}
	for _, schema := range []string{"", `{"type":"object"}`} {
		g := newRig(t)
		g.source.ReceiptPolicy = rudy.ReceiptDisabled // 移除成果後回條必然不符，這裡只看查件次數。
		g.set(rudytest.Send, strip)
		g.set(rudytest.Get, strip)
		r := req("empty")
		if schema != "" {
			r.OutputSchema = []byte(schema)
		}
		var order []int
		res, err := runner.Runner{}.Run(t.Context(), g.source, r, rudy.RunOptions{OnTask: func(context.Context, rudy.TaskRecord) error {
			order = append(order, g.v020Snapshot()[rudytest.Get])
			return nil
		}})
		counts := g.v020Snapshot()
		if counts[rudytest.Send] != 1 || counts[rudytest.Get] != 1 || len(order) != 1 {
			t.Errorf("schema=%q：送件 %d、查件 %d、OnTask %v", schema, counts[rudytest.Send], counts[rudytest.Get], order)
		}
		if res.Status != rudy.StatusCompleted || errors.Is(err, rudy.UnknownOutcome) {
			t.Errorf("schema=%q：%q, %v", schema, res.Status, err)
		}
		t.Logf("schema=%q：OnTask 前查件 %v，%v", schema, order, err)
	}
}

// C6：Corgi 的 A2A 回應超過 10000 層。
func TestV020CorgiDepth(t *testing.T) {
	deep := func(c *call) {
		c.edit(func(_ http.Header, body []byte) []byte {
			body = bytes.TrimSpace(body)
			return slices.Concat(body[:len(body)-1], []byte(`,"x_synthetic":`+strings.Repeat("[", 10001)+strings.Repeat("]", 10001)+"}"))
		})
	}
	for _, tc := range []struct {
		name string
		op   rudytest.Operation
	}{{"名片", rudytest.Card}, {"送件", rudytest.Send}, {"查件", rudytest.Get}} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t)
			g.set(tc.op, deep)
			res, err := runner.Runner{}.Run(v020Context(t), g.source, req("depth"), rudy.RunOptions{})
			if !errors.Is(err, rudy.InvalidResponse) {
				t.Errorf("%q, %v", res.Status, err)
			}
			if n := g.v020Snapshot()[tc.op]; n != 1 {
				t.Errorf("%d 次", n)
			}
		})
	}
}
