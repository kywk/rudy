package model_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// HTTP 4xx、429、5xx 等狀態對 Stream 的分類與次數，由 failure_test.go 的案例表涵蓋。

// unfinished 是只送出文字片段、尚未完成任何項目的串流。
func unfinished(p protocol, text []string) []frame {
	frames := opening(p, spec{text: text})
	if p.protocol == rudy.Responses {
		frames = frames[:len(frames)-1] // 拿掉 output_text.done。
	}
	return frames
}

// partial 已送出前兩段文字。
func partial(p protocol) []frame { return unfinished(p, parts[:2]) }

const received = "合成業務回覆" // partial 已送出的文字。

// hangAfter 送出片段後停住。
func hangAfter(f **fake, frames ...frame) handler {
	return func(w http.ResponseWriter, r *http.Request, _ int, _ []byte) {
		writeFrames(w, frames...)
		(*f).hang(r)
	}
}

// assertInterrupted 核對結果不明且保留已收到的內容。
func assertInterrupted(t *testing.T, status rudy.Status, text string, err error, kind rudy.ErrorKind) {
	t.Helper()
	assertStatus(t, status, rudy.StatusUnknown)
	assertKinds(t, err, kind, rudy.UnknownOutcome)
	if text != received {
		t.Errorf("已收到的內容應保留，實際 %q", text)
	}
	assertNoLeak(t, err)
}

func TestStreamDisconnect(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, abort(partial(p)...))
		events := &collector{}
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
		assertInterrupted(t, resp.Status, resp.Text, err, rudy.Unavailable)
		assertEvents(t, p, events, partial(p))
	})
}

func TestStreamEOFWithoutTerminal(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for name, tail := range map[string][]frame{"直接結束": nil, "只有 DONE": {done}} {
			t.Run(name, func(t *testing.T) {
				f := newFake(t, serve(append(partial(p), tail...)...))
				resp, err := stream(t, f, streamSource(f, p), streamRequest(), nil)
				assertInterrupted(t, resp.Status, resp.Text, err, rudy.InvalidResponse)
			})
		}
	})
}

// Responses 的項目完成事件不是終止事件。
func TestStreamResponsesItemDoneIsNotTerminal(t *testing.T) {
	t.Parallel()
	p := protocols[1]
	frames := append(opening(p, spec{text: parts}), ev(20, "response.output_item.done", map[string]any{
		"output_index": 1,
		"item": map[string]any{"type": "message", "id": "msg_synthetic", "status": "completed", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": secretReply, "annotations": []any{}}}},
	}))
	f := newFake(t, serve(frames...))
	resp, err := stream(t, f, streamSource(f, p), streamRequest(), nil)
	assertStatus(t, resp.Status, rudy.StatusUnknown)
	assertKinds(t, err, rudy.InvalidResponse, rudy.UnknownOutcome)
	if resp.Text != secretReply {
		t.Errorf("Text = %q", resp.Text)
	}
}

func TestStreamCorruptedEvent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		broken := frame{data: `{"choices":[{"delta":{"content":"` + secretEcho}
		if p.protocol == rudy.Responses {
			broken = frame{"response.output_text.delta", `{"type":"response.output_text.delta","delta":"` + secretEcho}
		}
		end, _ := ending(p, spec{text: parts})
		f := newFake(t, serve(append(append(partial(p), broken), end...)...))
		events := &collector{}
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
		assertInterrupted(t, resp.Status, resp.Text, err, rudy.InvalidResponse)
		// 損壞之後停止讀取，後續的終止事件不得交給回呼。
		assertEvents(t, p, events, partial(p))
	})
}

// 串流中的錯誤事件是已確認的失敗。
func TestStreamSourceError(t *testing.T) {
	t.Parallel()
	codes := map[string]rudy.ErrorKind{
		"server_error":       rudy.Unavailable,
		"synthetic_unmapped": rudy.Unavailable,
		"insufficient_quota": rudy.QuotaExceeded,
	}
	check := func(t *testing.T, p protocol, code string, failure frame, raw []byte) {
		t.Helper()
		frames := append(partial(p), failure)
		f := newFake(t, serve(frames...))
		events := &collector{}
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
		assertStatus(t, resp.Status, rudy.StatusFailed)
		assertKinds(t, err, codes[code])
		if d := sourceError(t, err); d.SourceCode != code {
			t.Errorf("SourceCode = %q", d.SourceCode)
		}
		if resp.Text != received {
			t.Errorf("已收到的內容應保留，實際 %q", resp.Text)
		}
		if raw != nil && !bytes.Equal(resp.RawOutput, raw) || p.protocol == rudy.ChatCompletions && len(resp.RawOutput) != 0 {
			t.Errorf("RawOutput = %q", resp.RawOutput)
		}
		assertEvents(t, p, events, frames)
		assertNoLeak(t, err)
	}
	each(t, func(t *testing.T, p protocol) {
		for code := range codes {
			message := secretEcho + " " + secretKey
			if p.protocol == rudy.ChatCompletions {
				t.Run(code, func(t *testing.T) {
					body := marshal(map[string]any{"error": map[string]any{"code": code, "type": "synthetic_error", "message": message}})
					check(t, p, code, frame{data: string(body)}, nil)
				})
				continue
			}
			t.Run(code+"/error 事件", func(t *testing.T) {
				check(t, p, code, ev(50, "error", map[string]any{"code": code, "message": message, "param": nil}), nil)
			})
			t.Run(code+"/response.failed", func(t *testing.T) {
				raw := spaced(marshal(map[string]any{
					"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName,
					"status": "failed", "output": []any{}, "error": map[string]any{"code": code, "message": message},
				}))
				check(t, p, code, terminal(50, "response.failed", raw), raw)
			})
		}
	})
}

func TestStreamIdleTimeout(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for name, frames := range map[string][]frame{"部分內容後": partial(p), "只有回應標頭": nil} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				var f *fake
				f = newFake(t, hangAfter(&f, frames...))
				source := streamSource(f, p)
				source.Timeouts.StreamIdle = time.Second
				start := time.Now()
				resp, err := stream(t, f, source, streamRequest(), nil)
				if elapsed := time.Since(start); elapsed > 6*time.Second {
					t.Errorf("閒置 1 秒卻等了 %v", elapsed)
				}
				assertStatus(t, resp.Status, rudy.StatusUnknown)
				assertKinds(t, err, rudy.Timeout, rudy.UnknownOutcome)
				if frames != nil && resp.Text != received {
					t.Errorf("Text = %q", resp.Text)
				}
				assertNoLeak(t, err)
			})
		}
	})
}

// 持續有資料時，總時間超過閒置期限仍應完成。
func TestStreamIdleResetsOnData(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		frames, _ := script(p, spec{text: []string{"a", "b", "c", "d", "e", "f"}})
		f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
			// 最多八次停頓，總時間超過 1 秒的閒置期限。
			pause := max(0, len(frames)-8)
			writeFrames(w, frames[:pause]...)
			for _, fr := range frames[pause:] {
				time.Sleep(250 * time.Millisecond)
				writeFrames(w, fr)
			}
		})
		source := streamSource(f, p)
		source.Timeouts.StreamIdle = time.Second
		resp, err := stream(t, f, source, streamRequest(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Text != "abcdef" {
			t.Errorf("Text = %q", resp.Text)
		}
	})
}

// trickle 送出部分內容後持續送未知事件，讓閒置期限永遠不到期。
func trickle(f **fake, p protocol) handler {
	return func(w http.ResponseWriter, r *http.Request, _ int, _ []byte) {
		writeFrames(w, partial(p)...)
		for i := 100; ; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-(*f).release:
				return
			case <-time.After(100 * time.Millisecond):
			}
			if p.protocol == rudy.ChatCompletions {
				writeFrames(w, delta(i, map[string]any{}, nil))
			} else {
				writeFrames(w, ev(i, "response.in_progress", nil))
			}
		}
	}
}

// 推論期限是整體上限，有資料流入也不延長。呼叫端期限較早時優先。
func TestStreamOverallDeadline(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		t.Run("推論期限", func(t *testing.T) {
			t.Parallel()
			var f *fake
			f = newFake(t, trickle(&f, p))
			source := streamSource(f, p)
			source.Timeouts.Inference, source.Timeouts.StreamIdle = 1500*time.Millisecond, time.Second
			resp, err := stream(t, f, source, streamRequest(), nil)
			assertInterrupted(t, resp.Status, resp.Text, err, rudy.Timeout)
		})
		t.Run("呼叫端期限", func(t *testing.T) {
			t.Parallel()
			var f *fake
			f = newFake(t, trickle(&f, p))
			ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer cancel()
			resp, err := newClient(t, streamSource(f, p)).Stream(ctx, streamRequest(), nil)
			if f.count() != 1 {
				t.Errorf("實收 %d 次", f.count())
			}
			assertInterrupted(t, resp.Status, resp.Text, err, rudy.Timeout)
		})
	})
}

func TestStreamCallerCancel(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		var f *fake
		f = newFake(t, hangAfter(&f, partial(p)...))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var text strings.Builder
		resp, err := newClient(t, streamSource(f, p)).Stream(ctx, streamRequest(), func(_ context.Context, e rudy.Event) error {
			text.WriteString(e.TextDelta)
			if text.String() == received {
				cancel()
			}
			return nil
		})
		if f.count() != 1 {
			t.Errorf("實收 %d 次", f.count())
		}
		assertStatus(t, resp.Status, rudy.StatusUnknown)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("應符合 context.Canceled: %v", err)
		}
		assertKinds(t, err, rudy.UnknownOutcome)
		if resp.Text != received {
			t.Errorf("Text = %q", resp.Text)
		}
		assertNoLeak(t, err)
	})
}

var errCallback = errors.New("synthetic-callback-failure")

// 回呼失敗後停止讀取，不再呼叫回呼。
func TestStreamCallbackFailure(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for name, hang := range map[string]bool{"串流進行中": true, "資料已全部到達": false} {
			t.Run(name, func(t *testing.T) {
				var f *fake
				frames, _ := script(p, spec{text: parts, usage: fullUsage()})
				h := serve(frames...)
				if hang {
					h = hangAfter(&f, unfinished(p, parts[:1])...)
				}
				f = newFake(t, h)
				calls, failed := 0, 0
				start := time.Now()
				resp, err := stream(t, f, streamSource(f, p), streamRequest(), func(_ context.Context, e rudy.Event) error {
					calls++
					if e.Kind == rudy.EventTextDelta && failed == 0 {
						failed = calls
						return errCallback
					}
					return nil
				})
				if elapsed := time.Since(start); elapsed > 5*time.Second {
					t.Errorf("回呼失敗後仍等待 %v", elapsed)
				}
				if failed == 0 || calls != failed {
					t.Errorf("回呼共 %d 次，第 %d 次失敗後不應再呼叫", calls, failed)
				}
				assertStatus(t, resp.Status, rudy.StatusUnknown)
				if !errors.Is(err, errCallback) {
					t.Errorf("errors.Is 辨識不到回呼錯誤: %v", err)
				}
				assertKinds(t, err, rudy.UnknownOutcome)
				if resp.Text != parts[0] {
					t.Errorf("Text = %q", resp.Text)
				}
				assertNoLeak(t, err)
			})
		}
	})
}

// 已取得終止事件後的回呼失敗，不改寫已確認的狀態。
func TestStreamCallbackFailureAfterTerminal(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range []struct {
			cut  string
			want rudy.Status
		}{{"", rudy.StatusCompleted}, {"max_output_tokens", rudy.StatusFailed}} {
			t.Run(string(tc.want), func(t *testing.T) {
				frames, _ := script(p, spec{text: parts, cut: tc.cut, usage: fullUsage()})
				f := newFake(t, serve(frames...))
				resp, err := stream(t, f, streamSource(f, p), streamRequest(), func(_ context.Context, e rudy.Event) error {
					if e.Kind == rudy.EventUsage {
						return errCallback
					}
					return nil
				})
				assertStatus(t, resp.Status, tc.want)
				if !errors.Is(err, errCallback) {
					t.Errorf("errors.Is 辨識不到回呼錯誤: %v", err)
				}
				if errors.Is(err, rudy.UnknownOutcome) {
					t.Error("狀態已確認，不應為 UnknownOutcome")
				}
				if resp.Text != secretReply {
					t.Errorf("Text = %q", resp.Text)
				}
				assertNoLeak(t, err)
			})
		}
	})
}

// 已取得終止事件後的斷線，不改寫已確認的狀態。
func TestStreamDisconnectAfterTerminal(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		end, _ := ending(p, spec{text: parts})
		// Chat 只送 finish_reason 就斷線，用戶端仍在等用量，一定看得到中斷。
		f := newFake(t, abort(append(opening(p, spec{text: parts}), end[0])...))
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), nil)
		assertStatus(t, resp.Status, rudy.StatusCompleted)
		if resp.Text != secretReply {
			t.Errorf("Text = %q", resp.Text)
		}
		switch {
		case err == nil && p.protocol == rudy.ChatCompletions:
			t.Error("斷線應回傳錯誤")
		case err != nil:
			// Responses 可在終止事件後停止讀取而沒有錯誤。
			assertKinds(t, err, rudy.Unavailable)
			assertNoLeak(t, err)
		}
	})
}

// 來源忽略 stream 而回一般 JSON，或拒絕時不送任何事件給回呼。
func TestStreamNonSSEResponse(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range []struct {
			name   string
			status int
			want   rudy.Status
			kinds  []rudy.ErrorKind
		}{
			{"一般回覆", 200, rudy.StatusUnknown, []rudy.ErrorKind{rudy.InvalidResponse, rudy.UnknownOutcome}},
			{"HTTP 錯誤", 400, rudy.StatusRejected, []rudy.ErrorKind{rudy.InvalidRequest}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := p.reply(answer{text: secretReply})
				if tc.status != 200 {
					body = errorBody("synthetic_code")
				}
				f := newFake(t, reply(tc.status, body))
				events := &collector{}
				resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
				assertStatus(t, resp.Status, tc.want)
				assertKinds(t, err, tc.kinds...)
				if len(events.events) != 0 {
					t.Errorf("回呼收到 %d 個事件", len(events.events))
				}
				assertNoLeak(t, err)
			})
		}
	})
}
