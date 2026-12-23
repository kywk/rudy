package model_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

var parts = []string{"合成業務", "回覆", "-丙案"} // 串接後等於 secretReply。

// stream 呼叫一次串流並核對實收恰為一次。
func stream(t *testing.T, f *fake, source rudy.Source, req model.Request, on model.EventFunc) (model.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second) // 保險，避免實作卡住整批測試。
	defer cancel()
	resp, err := newClient(t, source).Stream(ctx, req, on)
	if n := f.count(); n != 1 {
		t.Fatalf("伺服器實收 %d 次，預期 1 次（err=%v）", n, err)
	}
	if ctx.Err() != nil {
		t.Error("串流卡到測試保險期限")
	}
	return resp, err
}

// assertReply 核對重組結果與一般請求同義。
func assertReply(t *testing.T, p protocol, resp model.Response, s spec) {
	t.Helper()
	want := s.answer()
	if resp.Text != want.text || resp.Refusal != want.refusal {
		t.Errorf("text=%q refusal=%q", resp.Text, resp.Refusal)
	}
	wantID := map[rudy.Protocol]string{rudy.ChatCompletions: "chatcmpl-synthetic", rudy.Responses: "resp-synthetic"}[p.protocol]
	if resp.ID != wantID || resp.Model != modelName {
		t.Errorf("ID/Model = %q/%q", resp.ID, resp.Model)
	}
	if resp.FinishReason == "" {
		t.Error("缺少 FinishReason")
	}
	assertUsage(t, resp.Usage, s.usage)
}

func TestStreamText(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		s := spec{text: parts, usage: fullUsage()}
		frames, raw := script(p, s)
		f := newFake(t, serve(frames...))
		events := &collector{}
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
		if err != nil {
			t.Fatal(err)
		}
		assertRoute(t, p, f.requests()[0])
		sent := decode(t, f.requests()[0].body)
		if sent["stream"] != true {
			t.Errorf("stream = %v", sent["stream"])
		}
		switch p.protocol {
		case rudy.ChatCompletions:
			if options, _ := sent["stream_options"].(map[string]any); options["include_usage"] != true {
				t.Errorf("stream_options = %v", sent["stream_options"])
			}
		case rudy.Responses:
			if sent["store"] != false {
				t.Errorf("store = %v", sent["store"])
			}
		}

		assertStatus(t, resp.Status, rudy.StatusCompleted)
		assertReply(t, p, resp, s)
		if p.protocol == rudy.ChatCompletions && resp.FinishReason != "stop" {
			t.Errorf("FinishReason = %q", resp.FinishReason)
		}
		if !bytes.Equal(resp.RawOutput, raw) {
			t.Errorf("RawOutput = %q，預期 %q", resp.RawOutput, raw)
		}
		assertEvents(t, p, events, frames)
		var deltas []string
		for _, e := range events.kinds(rudy.EventTextDelta) {
			deltas = append(deltas, e.TextDelta)
		}
		if !slices.Equal(deltas, parts) {
			t.Errorf("文字片段 = %q", deltas)
		}
		usageEvents := events.kinds(rudy.EventUsage)
		if len(usageEvents) != 1 {
			t.Fatalf("usage 事件 %d 個，預期 1 個", len(usageEvents))
		}
		if u := usageEvents[0].Usage; u != nil {
			assertUsage(t, *u, fullUsage())
		}
		if len(events.kinds(rudy.EventToolCallDelta)) != 0 || len(resp.ToolCalls) != 0 {
			t.Error("沒有工具卻回報工具")
		}
	})
}

func TestStreamUsage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		usage *usage
	}{
		{"缺漏", nil},
		{"僅輸入", &usage{input: new(int64(5))}},
		{"明確的零", &usage{new(int64(3)), new(int64(0)), new(int64(3))}},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				frames, _ := script(p, spec{text: parts, usage: tc.usage})
				f := newFake(t, serve(frames...))
				events := &collector{}
				resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
				if err != nil {
					t.Fatal(err)
				}
				assertStatus(t, resp.Status, rudy.StatusCompleted)
				assertUsage(t, resp.Usage, tc.usage)
				want := 1
				if tc.usage == nil {
					want = 0
				}
				got := events.kinds(rudy.EventUsage)
				if len(got) != want {
					t.Fatalf("usage 事件 %d 個，預期 %d 個", len(got), want)
				}
				if want == 1 && got[0].Usage != nil {
					assertUsage(t, *got[0].Usage, tc.usage)
				}
			})
		}
	})
}

// onEvent 為 nil 時仍以串流送件並重組結果。
func TestStreamNilCallback(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		s := spec{text: parts, usage: fullUsage()}
		frames, raw := script(p, s)
		f := newFake(t, serve(frames...))
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if decode(t, f.requests()[0].body)["stream"] != true {
			t.Error("未以串流送件")
		}
		assertStatus(t, resp.Status, rudy.StatusCompleted)
		assertReply(t, p, resp, s)
		if !bytes.Equal(resp.RawOutput, raw) {
			t.Errorf("RawOutput = %q", resp.RawOutput)
		}
	})
}

// 伺服器等回呼收到第一段才送其餘內容，整批緩衝後再回呼的實作會逾時。
func TestStreamDeliversIncrementally(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		s := spec{text: parts}
		head := unfinished(p, parts[:1])
		frames, _ := script(p, s)
		got := make(chan struct{})
		var once sync.Once
		var f *fake
		f = newFake(t, func(w http.ResponseWriter, r *http.Request, _ int, _ []byte) {
			writeFrames(w, head...)
			select {
			case <-got:
				writeFrames(w, frames[len(head):]...)
			case <-r.Context().Done():
			case <-f.release:
			}
		})
		source := streamSource(f, p)
		source.Timeouts.StreamIdle = 3 * time.Second
		resp, err := stream(t, f, source, streamRequest(), func(_ context.Context, e rudy.Event) error {
			if e.Kind == rudy.EventTextDelta {
				once.Do(func() { close(got) })
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Text != secretReply {
			t.Errorf("Text = %q", resp.Text)
		}
	})
}

func TestStreamRefusal(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		s := spec{refusal: []string{"合成", "拒答"}, usage: fullUsage()}
		frames, _ := script(p, s)
		f := newFake(t, serve(frames...))
		events := &collector{}
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
		if err != nil {
			t.Fatalf("拒答的 error 應為 nil: %v", err)
		}
		assertStatus(t, resp.Status, rudy.StatusCompleted)
		assertReply(t, p, resp, s)
		if events.text() != "" {
			t.Errorf("拒答片段不得作為 text_delta: %q", events.text())
		}
		assertEvents(t, p, events, frames)
	})
}

func TestStreamTruncationAndContentFilter(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, cut := range []string{"max_output_tokens", "content_filter"} {
			t.Run(cut, func(t *testing.T) {
				s := spec{text: parts, cut: cut, usage: fullUsage()}
				frames, raw := script(p, s)
				f := newFake(t, serve(frames...))
				events := &collector{}
				resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
				assertStatus(t, resp.Status, rudy.StatusFailed)
				assertKinds(t, err, rudy.InvalidResponse)
				if d := sourceError(t, err); d.SourceCode != cut {
					t.Errorf("SourceCode = %q，預期 %q", d.SourceCode, cut)
				}
				assertReply(t, p, resp, s)
				if !bytes.Equal(resp.RawOutput, raw) {
					t.Errorf("RawOutput = %q", resp.RawOutput)
				}
				assertEvents(t, p, events, frames)
				assertNoLeak(t, err)
			})
		}
	})
}

// 串流與一般請求對同一份結構化輸出的處理相同。
func TestStreamOutputSchema(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for name, pieces := range map[string][]string{"有效": {`{"ok":`, `true}`}, "無效": {`{"ok":`, secretReply}} {
			t.Run(name, func(t *testing.T) {
				frames, _ := script(p, spec{text: pieces})
				f := newFake(t, serve(frames...))
				req := streamRequest()
				req.OutputSchema = schema
				resp, err := stream(t, f, streamSource(f, p, rudy.CapabilityJSONSchema), req, nil)
				assertStatus(t, resp.Status, rudy.StatusCompleted)
				if resp.Verification.Schema.Status != rudy.Unverified {
					t.Errorf("Verification.Schema = %q", resp.Verification.Schema.Status)
				}
				sent := decode(t, f.requests()[0].body)
				key := "response_format"
				if p.protocol == rudy.Responses {
					key = "text"
				}
				if _, ok := sent[key]; !ok {
					t.Errorf("串流請求缺少 %s", key)
				}
				if name == "無效" {
					assertKinds(t, err, rudy.InvalidResponse)
					if len(resp.Data) != 0 {
						t.Errorf("Data = %q", resp.Data)
					}
					assertNoLeak(t, err)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				var got any
				if json.Unmarshal(resp.Data, &got) != nil || !reflect.DeepEqual(got, map[string]any{"ok": true}) {
					t.Errorf("Data = %q", resp.Data)
				}
			})
		}
	})
}

// Chat 有 finish_reason 即為終止，[DONE] 可省略。
func TestStreamChatWithoutDone(t *testing.T) {
	t.Parallel()
	p := protocols[0]
	for _, withUsage := range []bool{true, false} {
		t.Run(strconv.FormatBool(withUsage), func(t *testing.T) {
			t.Parallel()
			s := spec{text: parts}
			if withUsage {
				s.usage = fullUsage()
			}
			frames, _ := script(p, s)
			frames = frames[:len(frames)-1]
			f := newFake(t, serve(frames...))
			events := &collector{}
			resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
			if err != nil {
				t.Fatal(err)
			}
			assertStatus(t, resp.Status, rudy.StatusCompleted)
			assertReply(t, p, resp, s)
			assertEvents(t, p, events, frames)
		})
	}
}

// 同一筆片段含多種內容時，依文字、工具、用量排序並共用 Raw。
func TestStreamChatMixedChunk(t *testing.T) {
	t.Parallel()
	p := protocols[0]
	mixed := chunk(1, map[string]any{
		"choices": []any{map[string]any{"index": 0, "finish_reason": "tool_calls", "delta": map[string]any{
			"content": "合成",
			"tool_calls": []any{
				map[string]any{"index": 0, "id": "call-a", "type": "function", "function": map[string]any{"name": "lookup", "arguments": "{}"}},
				map[string]any{"index": 1, "id": "call-b", "type": "function", "function": map[string]any{"name": "search", "arguments": "[]"}},
			},
		}}},
		"usage": usageMap(fullUsage(), "prompt_tokens", "completion_tokens", "total_tokens"),
	})
	f := newFake(t, serve(mixed, done))
	events := &collector{}
	req := streamRequest()
	req.Tools = syntheticTools
	resp, err := stream(t, f, streamSource(f, p, rudy.CapabilityTools), req, events.on)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []rudy.EventKind
	for _, e := range events.events {
		kinds = append(kinds, e.Kind)
		if string(e.Raw) != mixed.data {
			t.Error("同一筆片段的事件應共用 Raw")
		}
	}
	want := []rudy.EventKind{rudy.EventTextDelta, rudy.EventToolCallDelta, rudy.EventToolCallDelta, rudy.EventUsage}
	if !slices.Equal(kinds, want) {
		t.Errorf("事件種類 = %v", kinds)
	}
	calls := []model.ToolCall{{ID: "call-a", Name: "lookup", Arguments: "{}"}, {ID: "call-b", Name: "search", Arguments: "[]"}}
	if resp.Text != "合成" || !slices.Equal(resp.ToolCalls, calls) {
		t.Errorf("text=%q calls=%v", resp.Text, resp.ToolCalls)
	}
	assertUsage(t, resp.Usage, fullUsage())
}

// 推理等未知片段只作為 protocol 事件。
func TestStreamChatReasoningIsProtocol(t *testing.T) {
	t.Parallel()
	p := protocols[0]
	frames := []frame{
		delta(0, map[string]any{"role": "assistant"}, nil),
		delta(1, map[string]any{"reasoning_content": "合成推理"}, nil),
		delta(2, map[string]any{"content": "ok"}, nil),
		delta(3, map[string]any{}, "stop"),
		done,
	}
	f := newFake(t, serve(frames...))
	events := &collector{}
	resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
	if err != nil || resp.Text != "ok" || events.text() != "ok" {
		t.Errorf("text=%q events=%q err=%v", resp.Text, events.text(), err)
	}
	assertEvents(t, p, events, frames)
}

// 終止事件內的完整回覆為準。
func TestStreamResponsesTerminalWins(t *testing.T) {
	t.Parallel()
	p := protocols[1]
	final := responsesReply(answer{text: "終止事件的完整回覆"})
	frames := append(opening(p, spec{text: parts}), terminal(900, "response.completed", final))
	f := newFake(t, serve(frames...))
	resp, err := stream(t, f, streamSource(f, p), streamRequest(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "終止事件的完整回覆" || !bytes.Equal(resp.RawOutput, final) {
		t.Errorf("Text=%q", resp.Text)
	}
}

// 終止事件缺少輸出時採已收到的片段。
func TestStreamResponsesTerminalWithoutOutput(t *testing.T) {
	t.Parallel()
	p := protocols[1]
	base := map[string]any{"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName, "status": "completed"}
	empty := map[string]any{"output": []any{}}
	for k, v := range base {
		empty[k] = v
	}
	for name, body := range map[string]map[string]any{"沒有欄位": base, "空陣列": empty} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := marshal(body)
			frames := append(opening(p, spec{text: parts}), terminal(900, "response.completed", raw))
			f := newFake(t, serve(frames...))
			resp, err := stream(t, f, streamSource(f, p), streamRequest(), nil)
			if err != nil {
				t.Fatal(err)
			}
			assertStatus(t, resp.Status, rudy.StatusCompleted)
			if resp.Text != secretReply || !bytes.Equal(resp.RawOutput, raw) {
				t.Errorf("Text=%q", resp.Text)
			}
		})
	}
}

// SSE 允許註解、CRLF 與省略事件名稱。
func TestStreamSSEVariants(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		frames, _ := script(p, spec{text: parts, usage: fullUsage()})
		f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			io.WriteString(w, ": keep-alive\r\n\r\n")
			for _, fr := range frames {
				io.WriteString(w, "data: "+fr.data+"\r\n\r\n: keep-alive\r\n\r\n")
			}
		})
		events := &collector{}
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), events.on)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Text != secretReply {
			t.Errorf("Text = %q", resp.Text)
		}
		assertEvents(t, p, events, frames)
	})
}

// 單一事件超過 64 KiB 仍須完整處理。
func TestStreamLargeEvent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		large := strings.Repeat("large-synthetic ", 20_000)
		frames, _ := script(p, spec{text: []string{large}})
		f := newFake(t, serve(frames...))
		resp, err := stream(t, f, streamSource(f, p), streamRequest(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Text != large {
			t.Errorf("Text 長度 %d，預期 %d", len(resp.Text), len(large))
		}
	})
}

func TestStreamConcurrent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, body []byte) {
			var sent map[string]any
			json.Unmarshal(body, &sent)
			frames, _ := script(p, spec{text: []string{"回覆:", p.userText(sent)}})
			writeFrames(w, frames...)
		})
		client := newClient(t, streamSource(f, p))
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				input := "合成輸入" + strconv.Itoa(i)
				events := &collector{}
				resp, err := client.Stream(t.Context(), model.Request{Request: rudy.Request{Input: rudy.Input{Text: input}}}, events.on)
				if err != nil || resp.Text != "回覆:"+input || events.text() != resp.Text {
					t.Errorf("第 %d 筆: text=%q err=%v", i, resp.Text, err)
				}
			})
		}
		wg.Wait()
		if f.count() != 8 {
			t.Errorf("實收 %d 次", f.count())
		}
	})
}
