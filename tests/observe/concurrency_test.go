// 共用用戶端與觀測器並行使用，每次操作的欄位與重試數互不干擾。
package observe_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/observe"
)

func TestConcurrentOperations(t *testing.T) {
	t.Parallel()
	const n = 16
	var got capture
	tel := newTelemetry(t)
	observer := observe.Multi(&got, observe.Slog(slog.New(slog.NewJSONHandler(io.Discard, nil))), tel.observer)

	f := newAgentFake(t)
	var failed sync.Map // 任務 retry-N 的第一次查件失敗。
	f.hook = func(c *call) bool {
		if c.op != "get" {
			return false
		}
		var index int
		if _, err := fmt.Sscanf(c.taskID, "retry-%d", &index); err != nil {
			return false
		}
		if _, again := failed.LoadOrStore(c.taskID, true); again {
			return false
		}
		c.fail(503)
		return true
	}
	agentSource := f.source(observer)
	client := newAgent(agentSource)
	m := newModelFake(t)
	var modelHits atomic.Int32
	m.hook = func(http.ResponseWriter, *http.Request, int) bool { modelHits.Add(1); return false }
	modelSource := m.source(rudy.ChatCompletions, observer)
	models := newModel(modelSource)

	ctx := testContext(t)
	var wg sync.WaitGroup
	for i := range n {
		record := savedRecord(agentSource)
		record.RequestID = fmt.Sprintf("get-%d", i)
		record.TaskID = fmt.Sprintf("plain-%d", i)
		if i%2 == 0 {
			record.TaskID = fmt.Sprintf("retry-%d", i)
		}
		wg.Go(func() {
			if _, err := client.Get(context.WithValue(ctx, ctxKey{}, record.RequestID), record); err != nil {
				t.Error(err)
			}
		})
		req := modelRequest()
		req.RequestID = fmt.Sprintf("gen-%d", i)
		wg.Go(func() {
			if _, err := models.Generate(context.WithValue(ctx, ctxKey{}, req.RequestID), req); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	all := got.all()
	if len(all) != 2*n || len(tel.spans.Ended()) != 2*n {
		t.Fatalf("觀測 %d 次 span %d 個，預期 %d", len(all), len(tel.spans.Ended()), 2*n)
	}
	seenIDs := map[string]bool{}
	for _, s := range all {
		o := s.o
		if seenIDs[o.RequestID] || s.value != o.RequestID {
			t.Errorf("%s 重複或 context 錯置（%v）", o.RequestID, s.value)
		}
		seenIDs[o.RequestID] = true
		var index, retries int
		if _, err := fmt.Sscanf(o.RequestID, "get-%d", &index); err == nil {
			task := fmt.Sprintf("plain-%d", index)
			if index%2 == 0 {
				task, retries = fmt.Sprintf("retry-%d", index), 1
			}
			if o.Operation != "get" || o.TaskID != task || o.Retries != retries || o.SourceID != agentSource.ID || usageString(o.Usage) != noUsage {
				t.Errorf("%+v", o)
			}
			continue
		}
		if o.Operation != "generate" || o.Retries != 0 || o.SourceID != modelSource.ID || usageString(o.Usage) != fullUsage {
			t.Errorf("%+v", o)
		}
	}
	tokens := collect(t, tel.reader)["rudy.usage.tokens"]
	total := 0.0
	for _, p := range tokens.points {
		total += p.value
	}
	if total != 18*n || int(modelHits.Load()) != n {
		t.Errorf("Token 合計 %v，模型請求 %d", total, modelHits.Load())
	}
}
