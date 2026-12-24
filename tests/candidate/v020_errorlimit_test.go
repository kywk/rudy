// RU-28 複驗：串流請求只有收到 2xx 的 text/event-stream 才用串流上限，其餘一律一般上限。
// 案例不平行執行，配置量才不會混入其他案例。
package candidate_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/runner"
)

func TestV020StreamRequestOtherReplyLimit(t *testing.T) {
	blank := bytes.Repeat([]byte(" "), 64<<10)
	const (
		limit  = 32 << 20
		source = 200 << 20 // 來源最多寫出的量。
	)
	for _, protocol := range protocols {
		for _, tc := range []struct {
			name, contentType string
			status            int
		}{
			{"400", "application/json", 400},
			{"500", "application/json", 500},
			{"400事件串流型別", "text/event-stream", 400},
			{"500事件串流型別", "text/event-stream", 500},
			{"200一般JSON", "application/json", 200},
			{"200純文字", "text/plain", 200},
		} {
			t.Run(protocol+"/"+tc.name, func(t *testing.T) {
				e := newEnv(t, protocol)
				var written, requests atomic.Int64
				finished := make(chan struct{})
				e.hook = func(w http.ResponseWriter, r *http.Request) bool {
					if !isWork(r) {
						return false
					}
					if requests.Add(1) != 1 {
						return true
					}
					defer close(finished)
					io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", tc.contentType)
					w.WriteHeader(tc.status)
					for written.Load() < source {
						n, err := w.Write(blank)
						written.Add(int64(n))
						if err != nil {
							break
						}
					}
					return true
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				res, err := runner.Runner{}.Run(ctx, e.source, request(),
					rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { return nil }})
				runtime.ReadMemStats(&after)
				<-finished
				read, allocated := written.Load()>>20, (after.TotalAlloc-before.TotalAlloc)>>20
				t.Logf("來源寫出 %d MiB，配置 %d MiB，%q %v", read, allocated, res.Status, err)
				// 寫出量含傳輸緩衝，須超過上限的一部分才代表真的讀到上限附近。
				if read > (limit>>20)+16 {
					t.Errorf("讀取量超過一般上限：來源寫出 %d MiB", read)
				}
				// 競態檢查會另外配置約 80 MiB。誤用串流上限時，配置量至少約 510 MiB。
				if allocated > 384 {
					t.Errorf("配置 %d MiB", allocated)
				}
				if err == nil {
					t.Error("應回報錯誤")
				}
				if tc.status == 400 {
					if !errors.Is(err, rudy.InvalidRequest) || res.Status != rudy.StatusRejected {
						t.Errorf("4xx 依狀態碼分類：%q, %v", res.Status, err)
					}
				} else if !errors.Is(err, rudy.UnknownOutcome) || res.Status != rudy.StatusUnknown {
					t.Errorf("應為結果不明：%q, %v", res.Status, err)
				}
				if n := requests.Load(); n != 1 {
					t.Errorf("送件 %d 次", n)
				}
			})
		}
	}
}

// Content-Type 帶參數或大小寫不同的正常長串流，仍可超過一般上限。
func TestV020LongEventStreamContentType(t *testing.T) {
	line := append(append([]byte(":"), bytes.Repeat([]byte(" "), 4094)...), '\n')
	for _, contentType := range []string{"text/event-stream; charset=utf-8", "Text/Event-Stream"} {
		t.Run(contentType, func(t *testing.T) {
			e := newEnv(t, "chat_completions")
			e.hook = func(w http.ResponseWriter, r *http.Request) bool {
				if !isWork(r) {
					return false
				}
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", contentType)
				for n := 0; n <= 33<<20; n += len(line) {
					w.Write(line)
				}
				io.WriteString(w, `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"{\"text\":\"ok\"}"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
				return true
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			res, err := runner.Runner{}.Run(ctx, e.source, request(),
				rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { return nil }})
			if err != nil || res.Status != rudy.StatusCompleted {
				t.Errorf("%q, %v", res.Status, err)
			}
		})
	}
}
