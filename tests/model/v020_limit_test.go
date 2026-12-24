// RU-28：C1 回應上限的黑箱驗收。大型回應由產生器分塊寫出，伺服器端不配置整份內容。
// 這些案例刻意不平行執行，避免多份大型回應同時占用記憶體。
package model_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

const (
	v020Unary  = int64(32 << 20)
	v020Stream = int64(256 << 20)
)

var v020Spaces = bytes.Repeat([]byte(" "), 64<<10)

func v020Fill(w io.Writer, n int64) {
	for n > 0 {
		m := min(n, int64(len(v020Spaces)))
		if _, err := w.Write(v020Spaces[:m]); err != nil {
			return
		}
		n -= m
	}
}

// v020Padded 把 JSON 物件撐到恰好 total 位元組，空白放在結尾大括號之前。
func v020Padded(contentType string, total int64, body []byte) handler {
	return func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		w.Header().Set("Content-Type", contentType)
		w.Write(body[:len(body)-1])
		v020Fill(w, total-int64(len(body)))
		w.Write(body[len(body)-1:])
	}
}

func v020Client(t *testing.T, f *fake, p protocol, limit int64) *model.Client {
	t.Helper()
	source := newSource(f.endpoint(), p.protocol, allCapabilities...)
	source.Network.MaxResponseBytes = limit
	return newClient(t, source)
}

func v020Context(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// v020Exceeded 是超過上限的推論：InvalidResponse、結果不明、不重送。
func v020Exceeded(t *testing.T, f *fake, status rudy.Status, err error) {
	t.Helper()
	if !errors.Is(err, rudy.InvalidResponse) || !errors.Is(err, rudy.UnknownOutcome) || status != rudy.StatusUnknown {
		t.Errorf("超過上限：%q, %v", status, err)
	}
	if f.count() != 1 {
		t.Errorf("請求 %d 次，應為 1 次", f.count())
	}
}

func TestV020DefaultUnaryLimit(t *testing.T) {
	for _, p := range protocols {
		body := p.reply(answer{text: secretReply})
		for _, tc := range []struct {
			name        string
			limit, size int64
			ok          bool
		}{
			{"剛好等於預設", 0, v020Unary, true},
			{"多一位元組", 0, v020Unary + 1, false},
			{"-1 不限制", -1, v020Unary + 1, true},
			{"較大的正數", v020Unary + 1, v020Unary + 1, true},
			{"正數剛好", 1 << 20, 1 << 20, true},
			{"正數多一", 1 << 20, 1<<20 + 1, false},
		} {
			t.Run(p.name+"/"+tc.name, func(t *testing.T) {
				f := newFake(t, v020Padded("application/json", tc.size, body))
				res, err := v020Client(t, f, p, tc.limit).Generate(v020Context(t), textRequest())
				if !tc.ok {
					v020Exceeded(t, f, res.Status, err)
					return
				}
				if err != nil || res.Text != secretReply || f.count() != 1 {
					t.Errorf("應為完整回應：%q %q, %v，請求 %d 次", res.Status, res.Text, err, f.count())
				}
			})
		}
	}
}

// 回應自稱事件串流或回錯誤狀態，仍以一般回應的 32 MiB 停止讀取。
// 伺服器最多寫 200 MiB，以實際寫出量判斷用戶端讀到哪裡（保留傳輸緩衝的餘裕）。
func TestV020UnaryLimitIgnoresContentType(t *testing.T) {
	for _, tc := range []struct {
		name, contentType string
		status            int
	}{
		{"偽裝事件串流", "text/event-stream", 200},
		{"偽裝事件串流的錯誤本文", "text/event-stream", 500},
		{"一般錯誤本文", "application/json", 500},
		{"一般回應", "application/json", 200},
	} {
		// 明確的 32 MiB 是對照組：預設值的行為必須與它相同。
		for _, limit := range []int64{v020Unary, 0} {
			t.Run(tc.name+map[bool]string{true: "/預設", false: "/明確上限"}[limit == 0], func(t *testing.T) {
				var written atomic.Int64
				finished := make(chan struct{})
				f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
					defer close(finished)
					w.Header().Set("Content-Type", tc.contentType)
					w.WriteHeader(tc.status)
					for written.Load() < 200<<20 {
						n, err := w.Write(v020Spaces)
						written.Add(int64(n))
						if err != nil {
							return
						}
					}
				})
				_, err := v020Client(t, f, protocols[0], limit).Generate(v020Context(t), textRequest())
				if err == nil {
					t.Error("應回報錯誤")
				}
				<-finished
				if got := written.Load(); got > 48<<20 {
					t.Errorf("用戶端接收超過 48 MiB：伺服器寫出 %d MiB，%v", got>>20, err)
				}
				if f.count() != 1 {
					t.Errorf("請求 %d 次", f.count())
				}
			})
		}
	}
}

// 上限以解壓後計算。
func TestV020DefaultUnaryLimitCompressed(t *testing.T) {
	for _, p := range protocols {
		t.Run(p.name, func(t *testing.T) {
			body := p.reply(answer{text: secretReply})
			f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				z := gzip.NewWriter(w)
				z.Write(body[:len(body)-1])
				v020Fill(z, v020Unary+1-int64(len(body)))
				z.Write(body[len(body)-1:])
				z.Close()
			})
			res, err := v020Client(t, f, p, 0).Generate(v020Context(t), textRequest())
			v020Exceeded(t, f, res.Status, err)
		})
	}
}

// v020Frames 依協定組出一段完整串流，拆成開頭與結尾，中間插入註解行。
func v020Frames(p protocol) (head, tail []byte) {
	var frames []frame
	if p.protocol == rudy.ChatCompletions {
		frames = []frame{delta(1, map[string]any{"role": "assistant", "content": "合成"}, nil), delta(2, map[string]any{}, "stop"), done}
	} else {
		frames = []frame{
			ev(1, "response.output_text.delta", map[string]any{"item_id": "msg_synthetic", "output_index": 0, "content_index": 0, "delta": "合成"}),
			terminal(2, "response.completed", p.reply(answer{text: "合成"})),
		}
	}
	encode := func(fs []frame) []byte {
		var b bytes.Buffer
		for _, f := range fs {
			if f.event != "" {
				b.WriteString("event: " + f.event + "\n")
			}
			b.WriteString("data: " + f.data + "\n\n")
		}
		return b.Bytes()
	}
	return encode(frames[:1]), encode(frames[1:])
}

// v020Comments 寫出恰好 n 位元組的 SSE 註解行，不含空行。
func v020Comments(w io.Writer, n int64) {
	line := append(append([]byte(":"), v020Spaces[:4094]...), '\n')
	for n > 0 {
		m := int64(len(line))
		switch {
		case n <= m:
			m = n
		case n < m+2:
			m = n - 2
		}
		if _, err := w.Write(append(line[:m-1:m-1], '\n')); err != nil {
			return
		}
		n -= m
	}
}

// v020SSE 回傳總長恰好 total 位元組的串流。over 表示 total 超過上限：
// Chat 讀到 [DONE] 行即可結束，因此超限案例省略其後的空行，讓超出的位元組落在必讀範圍。
func v020SSE(p protocol, total int64, over bool) handler {
	head, tail := v020Frames(p)
	if over && p.protocol == rudy.ChatCompletions {
		tail = tail[:len(tail)-1]
	}
	return func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write(head)
		v020Comments(w, total-int64(len(head)+len(tail)))
		w.Write(tail)
	}
}

func TestV020DefaultStreamLimit(t *testing.T) {
	chat, responses := protocols[0], protocols[1]
	for _, tc := range []struct {
		name        string
		p           protocol
		limit, size int64
		ok          bool
	}{
		{"chat/超過一般上限仍可", chat, 0, v020Unary + 1, true},
		{"responses/超過一般上限仍可", responses, 0, v020Unary + 1, true},
		{"chat/剛好等於預設", chat, 0, v020Stream, true},
		{"chat/多一位元組", chat, 0, v020Stream + 1, false},
		{"responses/剛好等於預設", responses, 0, v020Stream, true},
		{"responses/多一位元組", responses, 0, v020Stream + 1, false},
		{"chat/-1 不限制", chat, -1, v020Stream + 1, true},
		{"chat/正數剛好", chat, 1 << 20, 1 << 20, true},
		{"chat/正數多一", chat, 1 << 20, 1<<20 + 1, false},
		{"responses/正數剛好", responses, 1 << 20, 1 << 20, true},
		{"responses/正數多一", responses, 1 << 20, 1<<20 + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, v020SSE(tc.p, tc.size, !tc.ok))
			res, err := v020Client(t, f, tc.p, tc.limit).Stream(v020Context(t), textRequest(), nil)
			if !tc.ok {
				// Chat 超限時可能已讀到 finish_reason：狀態為已完成則不附 UnknownOutcome。
				known := res.Status == rudy.StatusCompleted && !errors.Is(err, rudy.UnknownOutcome)
				unknown := res.Status != rudy.StatusCompleted && errors.Is(err, rudy.UnknownOutcome)
				if !errors.Is(err, rudy.InvalidResponse) || !known && !unknown || f.count() != 1 {
					t.Errorf("超過上限：%q, %v，請求 %d 次", res.Status, err, f.count())
				}
				return
			}
			if err != nil || res.Status != rudy.StatusCompleted || f.count() != 1 {
				t.Errorf("應完整完成：%q %q, %v，請求 %d 次", res.Status, res.Text, err, f.count())
			}
		})
	}
}

// 探索回應也受一般上限。
func TestV020DefaultDiscoverLimit(t *testing.T) {
	body := []byte(`{"object":"list","data":[{"id":"` + modelName + `","object":"model","created":1,"owned_by":"synthetic"}]}`)
	for _, tc := range []struct {
		name        string
		limit, size int64
		ok          bool
	}{{"剛好", 0, v020Unary, true}, {"多一", 0, v020Unary + 1, false}, {"-1", -1, v020Unary + 1, true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, v020Padded("application/json", tc.size, body))
			_, err := v020Client(t, f, protocols[0], tc.limit).Discover(v020Context(t))
			if tc.ok && err != nil || !tc.ok && (!errors.Is(err, rudy.InvalidResponse) || errors.Is(err, rudy.UnknownOutcome)) || f.count() != 1 {
				t.Errorf("%v，請求 %d 次", err, f.count())
			}
		})
	}
}

func TestV020NegativeLimit(t *testing.T) {
	for _, limit := range []int64{-2, -1 << 20, math.MinInt64} {
		f := newFake(t, nil)
		source := newSource(f.endpoint(), rudy.ChatCompletions)
		source.Network.MaxResponseBytes = limit
		if _, err := model.New(source); !errors.Is(err, rudy.InvalidConfig) {
			t.Errorf("New(%d)：%v", limit, err)
		}
		if err := source.Validate(); !errors.Is(err, rudy.InvalidConfig) {
			t.Errorf("Validate(%d)：%v", limit, err)
		}
		f.assertNoConnections(t)
	}
}
