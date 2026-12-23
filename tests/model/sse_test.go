package model_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

// ---- SSE 合成 ----

const requestID = "req-synthetic-stream"

type frame struct{ event, data string }

var done = frame{data: "[DONE]"}

// writeFrames 寫出 SSE 並立即 flush，讓用戶端逐段收到。
func writeFrames(w http.ResponseWriter, frames ...frame) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, f := range frames {
		if f.event != "" {
			io.WriteString(w, "event: "+f.event+"\n")
		}
		io.WriteString(w, "data: "+f.data+"\n\n")
	}
	http.NewResponseController(w).Flush()
}

func serve(frames ...frame) handler {
	return func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) { writeFrames(w, frames...) }
}

// abort 送出片段後不結束分塊編碼就斷線。
func abort(frames ...frame) handler {
	return func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		writeFrames(w, frames...)
		panic(http.ErrAbortHandler)
	}
}

// chunk 是一筆 Chat 串流片段。x_seq 讓每筆原文都不同，方便核對事件的 Raw。
func chunk(seq int, fields map[string]any) frame {
	body := map[string]any{
		"id": "chatcmpl-synthetic", "object": "chat.completion.chunk", "created": 1, "model": modelName,
		"choices": []any{}, "usage": nil, "x_seq": seq,
	}
	for k, v := range fields {
		body[k] = v
	}
	return frame{data: string(marshal(body))}
}

func delta(seq int, d map[string]any, finish any) frame {
	return chunk(seq, map[string]any{"choices": []any{map[string]any{"index": 0, "delta": d, "finish_reason": finish}}})
}

// ev 是一筆 Responses 事件，SSE 事件名稱與 type 相同。
func ev(seq int, kind string, fields map[string]any) frame {
	body := map[string]any{"type": kind, "sequence_number": seq}
	for k, v := range fields {
		body[k] = v
	}
	return frame{kind, string(marshal(body))}
}

// terminal 直接串接回覆原文，讓 RawOutput 可以逐位元組比對。
func terminal(seq int, kind string, response []byte) frame {
	return frame{kind, `{"type":"` + kind + `","sequence_number":` + string(marshal(seq)) + `,"response":` + string(response) + `}`}
}

// spaced 加入不尋常的空白與未知欄位。
func spaced(response []byte) []byte {
	return bytes.Replace(response, []byte("{"), []byte(`{ "x_vendor" :  1 , `), 1)
}

type spec struct {
	text    []string
	refusal []string
	cut     string
	usage   *usage
}

func (s spec) answer() answer {
	return answer{text: strings.Join(s.text, ""), refusal: strings.Join(s.refusal, ""), cut: s.cut, usage: s.usage}
}

// opening 為開場與內容片段，不含終止事件。
func opening(p protocol, s spec) []frame {
	var out []frame
	if p.protocol == rudy.ChatCompletions {
		out = append(out, delta(0, map[string]any{"role": "assistant", "content": ""}, nil))
		for _, t := range s.text {
			out = append(out, delta(len(out), map[string]any{"content": t}, nil))
		}
		for _, t := range s.refusal {
			out = append(out, delta(len(out), map[string]any{"refusal": t}, nil))
		}
		return out
	}
	add := func(kind string, fields map[string]any) { out = append(out, ev(len(out), kind, fields)) }
	add("response.created", map[string]any{"response": map[string]any{
		"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName, "status": "in_progress", "output": []any{},
	}})
	add("response.output_item.added", map[string]any{"output_index": 0, "item": map[string]any{"type": "reasoning", "id": "rs_synthetic", "summary": []any{}}})
	add("response.output_item.done", map[string]any{"output_index": 0, "item": map[string]any{"type": "reasoning", "id": "rs_synthetic", "summary": []any{}}})
	add("response.output_item.added", map[string]any{"output_index": 1, "item": map[string]any{
		"type": "message", "id": "msg_synthetic", "status": "in_progress", "role": "assistant", "content": []any{},
	}})
	at := map[string]any{"output_index": 1, "content_index": 0, "item_id": "msg_synthetic"}
	with := func(key string, value any) map[string]any {
		m := map[string]any{key: value}
		for k, v := range at {
			m[k] = v
		}
		return m
	}
	for _, t := range s.text {
		add("response.output_text.delta", with("delta", t))
	}
	for _, t := range s.refusal {
		add("response.refusal.delta", with("delta", t))
	}
	if len(s.text) > 0 {
		add("response.output_text.done", with("text", strings.Join(s.text, "")))
	}
	return out
}

// ending 為終止事件、用量與結束標記。回傳的 raw 僅 Responses 有值。
func ending(p protocol, s spec) (out []frame, raw []byte) {
	if p.protocol == rudy.ChatCompletions {
		finish := map[string]string{"": "stop", "max_output_tokens": "length", "content_filter": "content_filter"}[s.cut]
		out = append(out, delta(900, map[string]any{}, finish))
		if s.usage != nil {
			out = append(out, chunk(901, map[string]any{"usage": usageMap(s.usage, "prompt_tokens", "completion_tokens", "total_tokens")}))
		}
		return append(out, done), nil
	}
	kind := "response.completed"
	if s.cut != "" {
		kind = "response.incomplete"
	}
	raw = spaced(responsesReply(s.answer()))
	return []frame{terminal(900, kind, raw)}, raw
}

func script(p protocol, s spec) (frames []frame, raw []byte) {
	end, raw := ending(p, s)
	return append(opening(p, s), end...), raw
}

// ---- 事件收集 ----

// collector 刻意不加鎖。回呼應為同步呼叫，若並行呼叫由 -race 抓出。
type collector struct{ events []rudy.Event }

func (c *collector) on(_ context.Context, e rudy.Event) error {
	e.Raw = bytes.Clone(e.Raw)
	c.events = append(c.events, e)
	return nil
}

func (c *collector) text() string {
	var b strings.Builder
	for _, e := range c.events {
		if e.Kind == rudy.EventTextDelta {
			b.WriteString(e.TextDelta)
		}
	}
	return b.String()
}

func (c *collector) kinds(k rudy.EventKind) (out []rudy.Event) {
	for _, e := range c.events {
		if e.Kind == k {
			out = append(out, e)
		}
	}
	return out
}

// assertEvents 核對每筆 SSE JSON 依序至少產生一個事件、Raw 為原文，以及各事件的欄位。
func assertEvents(t *testing.T, p protocol, c *collector, frames []frame) {
	t.Helper()
	var want, got []string
	for _, f := range frames {
		if json.Valid([]byte(f.data)) && f != done {
			want = append(want, f.data)
		}
	}
	for _, e := range c.events {
		got = append(got, string(e.Raw))
	}
	got = slices.Compact(got)
	if !slices.Equal(got, want) {
		t.Errorf("事件 Raw 序列不符：收到 %d 筆，預期 %d 筆", len(got), len(want))
	}
	for i, e := range c.events {
		if e.RequestID != requestID {
			t.Errorf("事件 %d 的 RequestID = %q", i, e.RequestID)
		}
		switch e.Kind {
		case rudy.EventTextDelta:
			if e.TextDelta == "" {
				t.Errorf("事件 %d 為空的 text_delta", i)
			}
		case rudy.EventToolCallDelta:
			if e.ToolCall == nil {
				t.Errorf("事件 %d 缺少 ToolCall", i)
			}
		case rudy.EventUsage:
			if e.Usage == nil {
				t.Errorf("事件 %d 缺少 Usage", i)
			}
		case rudy.EventProtocol:
		default:
			t.Errorf("事件 %d 的 Kind = %q", i, e.Kind)
		}
		if p.protocol == rudy.Responses {
			var head struct{ Type string }
			json.Unmarshal(e.Raw, &head)
			if e.ProtocolEvent != head.Type {
				t.Errorf("事件 %d 的 ProtocolEvent = %q，預期 %q", i, e.ProtocolEvent, head.Type)
			}
		}
	}
}

// ---- 呼叫 ----

func streamSource(f *fake, p protocol, extra ...rudy.Capability) rudy.Source {
	source := newSource(f.endpoint(), p.protocol, append([]rudy.Capability{rudy.CapabilityStreaming}, extra...)...)
	source.MaxReadRetries = new(5) // 串流推論仍至多送一次。
	return source
}

func streamRequest() model.Request {
	req := textRequest()
	req.RequestID = requestID
	return req
}
