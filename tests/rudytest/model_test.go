package rudytest_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
	"github.com/kywk/rudy/rudytest"
)

var modelProtocols = []rudy.Protocol{rudy.ChatCompletions, rudy.Responses}

func eachModel(t *testing.T, fn func(t *testing.T, p rudy.Protocol)) {
	for _, p := range modelProtocols {
		t.Run(string(p), func(t *testing.T) {
			t.Parallel()
			fn(t, p)
		})
	}
}

func modelClient(t *testing.T, src rudy.Source) *model.Client {
	t.Helper()
	client, err := model.New(src)
	if err != nil {
		t.Fatalf("model.New：%v", err)
	}
	return client
}

var weather = []model.Tool{{Name: "lookup", Description: "synthetic", Parameters: json.RawMessage(`{"type":"object"}`)}}

func ask(text string) model.Request {
	return model.Request{Request: rudy.Request{RequestID: "r1", Input: rudy.Input{Text: text}}, Tools: weather}
}

type collected struct {
	text  []string
	calls map[int][]string
}

func streamModel(t *testing.T, c *model.Client, req model.Request) (model.Response, collected, error) {
	t.Helper()
	got := collected{calls: map[int][]string{}}
	reply, err := c.Stream(testCtx(t), req, func(_ context.Context, e rudy.Event) error {
		if e.Kind == rudy.EventTextDelta && e.TextDelta != "" {
			got.text = append(got.text, e.TextDelta)
		}
		if e.ToolCall != nil && e.ToolCall.Arguments != "" {
			got.calls[e.ToolCall.Index] = append(got.calls[e.ToolCall.Index], e.ToolCall.Arguments)
		}
		return nil
	})
	return reply, got, err
}

// both 以一般與串流各跑一次同一回覆。
func both(t *testing.T, m *rudytest.Model, c *model.Client, reply rudytest.ModelReply, check func(t *testing.T, r model.Response, streaming bool)) {
	t.Helper()
	m.Reply(reply, reply)
	plain, err := c.Generate(testCtx(t), ask("hi"))
	if err != nil {
		t.Fatalf("Generate：%v", err)
	}
	t.Run("generate", func(t *testing.T) { check(t, plain, false) })
	streamed, got, err := streamModel(t, c, ask("hi"))
	if err != nil {
		t.Fatalf("Stream：%v", err)
	}
	t.Run("stream", func(t *testing.T) {
		check(t, streamed, true)
		if joined := strings.Join(got.text, ""); joined != reply.Text {
			t.Errorf("文字片段 = %q", got.text)
		}
		if len([]rune(reply.Text)) > 1 && len(got.text) < 2 {
			t.Errorf("文字 %q 沒有分段：%q", reply.Text, got.text)
		}
		// Index 的起點依協定而定，只比對順序。
		indexes := slices.Sorted(maps.Keys(got.calls))
		if len(indexes) != len(reply.ToolCalls) {
			t.Fatalf("工具參數片段 = %v", got.calls)
		}
		for i, call := range reply.ToolCalls {
			pieces := got.calls[indexes[i]]
			if joined := strings.Join(pieces, ""); joined != call.Arguments {
				t.Errorf("工具 %d 參數片段 = %q", i, pieces)
			}
			if len([]rune(call.Arguments)) > 1 && len(pieces) < 2 {
				t.Errorf("工具 %d 參數沒有分段：%q", i, pieces)
			}
		}
	})
}

func finish(p rudy.Protocol, chat string) string {
	if p == rudy.Responses {
		return "completed"
	}
	return chat
}

func TestModelReplies(t *testing.T) {
	t.Parallel()
	eachModel(t, func(t *testing.T, p rudy.Protocol) {
		m := rudytest.NewModel(t, p)
		c := modelClient(t, m.Source())

		ok := func(t *testing.T, r model.Response, _ bool) {
			if r.Status != rudy.StatusCompleted || r.Text != "ok" || r.FinishReason != finish(p, "stop") {
				t.Errorf("預設回覆 = %q %q %q", r.Status, r.Text, r.FinishReason)
			}
			if u := r.Usage; u.InputTokens.Value != nil || u.OutputTokens.Value != nil || u.TotalTokens.Value != nil {
				t.Errorf("預設回覆不回報用量：%+v", u)
			}
		}
		reply, err := c.Generate(testCtx(t), ask("合成輸入-7"))
		if err != nil {
			t.Fatal(err)
		}
		ok(t, reply, false)
		sent := m.Requests(rudytest.Inference)[0]
		suffix := "/v1/chat/completions"
		if p == rudy.Responses {
			suffix = "/v1/responses"
		}
		if sent.Method != "POST" || !strings.HasSuffix(sent.Path, suffix) || !strings.Contains(string(sent.Body), "合成輸入-7") {
			t.Errorf("請求 = %s %s %s", sent.Method, sent.Path, sent.Body)
		}

		for _, text := range []string{"好的", "第一行\n\"引號\" 與 \\ 反斜線 😀", "x"} {
			both(t, m, c, rudytest.ModelReply{Text: text}, func(t *testing.T, r model.Response, _ bool) {
				if r.Text != text || r.Status != rudy.StatusCompleted {
					t.Errorf("Text = %q %q", r.Text, r.Status)
				}
			})
		}

		calls := []model.ToolCall{{ID: "call-a", Name: "lookup", Arguments: `{"q":"第一"}`}, {ID: "call-b", Name: "lookup", Arguments: `{"n":2}`}}
		both(t, m, c, rudytest.ModelReply{ToolCalls: calls}, func(t *testing.T, r model.Response, _ bool) {
			if !slices.Equal(r.ToolCalls, calls) || r.Text != "" || r.FinishReason != finish(p, "tool_calls") {
				t.Errorf("工具呼叫 = %+v %q %q", r.ToolCalls, r.Text, r.FinishReason)
			}
		})

		m.Reply(rudytest.ModelReply{Refusal: "無法處理合成要求"}, rudytest.ModelReply{Refusal: "無法處理合成要求"})
		for _, streaming := range []bool{false, true} {
			var r model.Response
			var err error
			if streaming {
				r, _, err = streamModel(t, c, ask("hi"))
			} else {
				r, err = c.Generate(testCtx(t), ask("hi"))
			}
			if err != nil || r.Status != rudy.StatusCompleted || r.Refusal != "無法處理合成要求" || r.Text != "" || r.FinishReason != finish(p, "stop") {
				t.Errorf("拒答 streaming=%v：%q %q %q %q %v", streaming, r.Status, r.Refusal, r.Text, r.FinishReason, err)
			}
		}

		// 排定的回覆依序使用，用完後恢復預設。
		m.Reply(rudytest.ModelReply{Text: "one"})
		m.Reply(rudytest.ModelReply{Text: "two", InputTokens: ptr(int64(1))})
		var texts []string
		for range 2 {
			r, err := c.Generate(testCtx(t), ask("hi"))
			if err != nil {
				t.Fatal(err)
			}
			texts = append(texts, r.Text)
		}
		if !slices.Equal(texts, []string{"one", "two"}) {
			t.Errorf("回覆順序 = %v", texts)
		}
		r, err := c.Generate(testCtx(t), ask("hi"))
		if err != nil {
			t.Fatal(err)
		}
		ok(t, r, false)
		streamed, _, err := streamModel(t, c, ask("hi"))
		if err != nil {
			t.Fatal(err)
		}
		ok(t, streamed, true)
	})
}

func measure(m rudy.Measurement[int64]) string {
	if m.Value == nil {
		return "unknown"
	}
	return string(m.Source) + ":" + strconv.FormatInt(*m.Value, 10)
}

func TestModelUsage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		in, out *int64
		want    [3]string
	}{
		{"both", ptr(int64(12)), ptr(int64(30)), [3]string{"reported:12", "reported:30", "reported:42"}},
		{"input", ptr(int64(12)), nil, [3]string{"reported:12", "unknown", "unknown"}},
		{"output", nil, ptr(int64(30)), [3]string{"unknown", "reported:30", "unknown"}},
		{"zero", ptr(int64(0)), ptr(int64(0)), [3]string{"reported:0", "reported:0", "reported:0"}},
		{"none", nil, nil, [3]string{"unknown", "unknown", "unknown"}},
	}
	eachModel(t, func(t *testing.T, p rudy.Protocol) {
		m := rudytest.NewModel(t, p)
		c := modelClient(t, m.Source())
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				both(t, m, c, rudytest.ModelReply{Text: "ok", InputTokens: tc.in, OutputTokens: tc.out}, func(t *testing.T, r model.Response, _ bool) {
					got := [3]string{measure(r.Usage.InputTokens), measure(r.Usage.OutputTokens), measure(r.Usage.TotalTokens)}
					if got != tc.want {
						t.Errorf("用量 = %v，要求 %v", got, tc.want)
					}
				})
			})
		}
	})
}

// 線上格式：只有一項時，另一項與總數不出現。
func TestModelUsageWire(t *testing.T) {
	t.Parallel()
	eachModel(t, func(t *testing.T, p rudy.Protocol) {
		m := rudytest.NewModel(t, p)
		src := m.Source()
		target, body := src.Endpoint+"/chat/completions", `{"model":"rudytest-model","messages":[{"role":"user","content":"hi"}]`
		names := [3]string{"prompt_tokens", "completion_tokens", "total_tokens"}
		if p == rudy.Responses {
			target, body = src.Endpoint+"/responses", `{"model":"rudytest-model","input":"hi"`
			names = [3]string{"input_tokens", "output_tokens", "total_tokens"}
		}
		keys := func(usage any) []string {
			var out []string
			fields, _ := usage.(map[string]any)
			for _, name := range names {
				if value, ok := fields[name]; ok && value != nil {
					out = append(out, name)
				}
			}
			return out
		}
		plain := func(reply rudytest.ModelReply) []string {
			m.Reply(reply)
			res := do(t, src, "POST", target, body+"}")
			if res.status != 200 {
				t.Fatalf("%d %s %v", res.status, res.body, res.err)
			}
			return keys(object(t, res.body)["usage"])
		}
		if got := plain(rudytest.ModelReply{Text: "a", InputTokens: ptr(int64(3))}); !slices.Equal(got, names[:1]) {
			t.Errorf("只有輸入時出現 %v", got)
		}
		if got := plain(rudytest.ModelReply{Text: "a", OutputTokens: ptr(int64(3))}); !slices.Equal(got, names[1:2]) {
			t.Errorf("只有輸出時出現 %v", got)
		}
		if got := plain(rudytest.ModelReply{Text: "a"}); len(got) != 0 {
			t.Errorf("未回報用量時出現 %v", got)
		}

		full := rudytest.ModelReply{Text: "ab", InputTokens: ptr(int64(3)), OutputTokens: ptr(int64(4))}
		streamed := func(extra string, reply rudytest.ModelReply) (usage []string, out sse) {
			m.Reply(reply)
			out = stream(t, src, "POST", target, body+`,"stream":true`+extra+"}")
			if out.status != 200 || out.err != nil || len(out.events) == 0 {
				t.Fatalf("串流 = %d %v %d", out.status, out.err, len(out.events))
			}
			if !strings.HasPrefix(out.header.Get("Content-Type"), "text/event-stream") {
				t.Errorf("Content-Type = %q", out.header.Get("Content-Type"))
			}
			for _, e := range out.events {
				if e == "[DONE]" {
					continue
				}
				value := object(t, []byte(e))
				for _, u := range []any{value["usage"], dig(value, "response", "usage")} {
					if got := keys(u); len(got) > 0 {
						usage = got
					}
				}
			}
			return usage, out
		}
		if p == rudy.ChatCompletions {
			usage, out := streamed("", full)
			if len(usage) != 0 {
				t.Errorf("未要求時送出了用量 %v", usage)
			}
			if out.events[len(out.events)-1] != "[DONE]" {
				t.Errorf("正常結尾 = %q", out.events[len(out.events)-1])
			}
			if usage, _ := streamed(`,"stream_options":{"include_usage":false}`, full); len(usage) != 0 {
				t.Errorf("include_usage=false 仍送出用量 %v", usage)
			}
			if usage, _ := streamed(`,"stream_options":{"include_usage":true}`, full); !slices.Equal(usage, names[:]) {
				t.Errorf("include_usage=true 用量 = %v", usage)
			}
			if usage, _ := streamed(`,"stream_options":{"include_usage":true}`, rudytest.ModelReply{Text: "ab"}); len(usage) != 0 {
				t.Errorf("未回報用量時出現 %v", usage)
			}
		} else {
			usage, out := streamed("", full)
			if !slices.Equal(usage, names[:]) {
				t.Errorf("Responses 串流用量 = %v", usage)
			}
			if last := str(object(t, []byte(out.events[len(out.events)-1])), "type"); last != "response.completed" {
				t.Errorf("正常結尾 = %q", last)
			}
		}
	})
}

func TestModelReadOperations(t *testing.T) {
	t.Parallel()
	eachModel(t, func(t *testing.T, p rudy.Protocol) {
		m := rudytest.NewModel(t, p)
		c := modelClient(t, m.Source())
		if err := c.CheckConnection(testCtx(t)); err != nil {
			t.Fatal(err)
		}
		infos, err := c.Discover(testCtx(t))
		if err != nil || !slices.ContainsFunc(infos, func(i model.Info) bool { return i.ID == "rudytest-model" }) {
			t.Fatalf("Discover = %+v %v", infos, err)
		}
		if m.Count(rudytest.Models) != 2 || m.Count(rudytest.Inference) != 0 {
			t.Errorf("Count = %d %d", m.Count(rudytest.Models), m.Count(rudytest.Inference))
		}
		if r, err := c.Probe(testCtx(t)); err != nil || r.Text != "ok" || m.Count(rudytest.Inference) != 1 {
			t.Errorf("Probe = %q %v", r.Text, err)
		}
	})
}

func TestModelRevoke(t *testing.T) {
	t.Parallel()
	eachModel(t, func(t *testing.T, p rudy.Protocol) {
		m := rudytest.NewModel(t, p)
		c := modelClient(t, noRetry(m.Source()))
		m.Reply(rudytest.ModelReply{Text: "kept"})
		m.Revoke()
		_, err := c.Generate(testCtx(t), ask("hi"))
		wantKind(t, err, rudy.AuthenticationFailed)
		_, _, err = streamModel(t, c, ask("hi"))
		wantKind(t, err, rudy.AuthenticationFailed)
		_, err = c.Discover(testCtx(t))
		wantKind(t, err, rudy.AuthenticationFailed)
		m.Restore()
		if r, err := c.Generate(testCtx(t), ask("hi")); err != nil || r.Text != "kept" {
			t.Errorf("恢復後 = %q %v，被拒的請求不應消耗 Reply", r.Text, err)
		}
		if m.Count(rudytest.Inference) != 3 {
			t.Errorf("Count = %d", m.Count(rudytest.Inference))
		}
	})
}

func TestModelConcurrent(t *testing.T) {
	t.Parallel()
	eachModel(t, func(t *testing.T, p rudy.Protocol) {
		m := rudytest.NewModel(t, p)
		c := modelClient(t, m.Source())
		replies := make([]rudytest.ModelReply, 16)
		for i := range replies {
			replies[i] = rudytest.ModelReply{Text: "reply-" + strconv.Itoa(i)}
		}
		m.Reply(replies...)
		var mu sync.Mutex
		seen := map[string]bool{}
		var wg sync.WaitGroup
		for range replies {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := c.Generate(testCtx(t), ask("hi"))
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				seen[r.Text] = true
			}()
		}
		wg.Wait()
		if len(seen) != 16 || seen["ok"] || m.Count(rudytest.Inference) != 16 {
			t.Errorf("並行回覆 = %v", seen)
		}
	})
}

func TestModelFaults(t *testing.T) {
	t.Parallel()
	eachModel(t, func(t *testing.T, p rudy.Protocol) {
		for _, tc := range []struct {
			name  string
			fault rudytest.Fault
			kind  rudy.ErrorKind
			after time.Duration
		}{
			{"rate_limited", rudytest.RateLimited(1500 * time.Millisecond), rudy.RateLimited, 2 * time.Second},
			{"unavailable", rudytest.Unavailable(), rudy.Unavailable, 0},
			{"unauthorized", rudytest.Unauthorized(), rudy.AuthenticationFailed, 0},
			{"forbidden", rudytest.Forbidden(), rudy.PermissionDenied, 0},
			{"malformed", rudytest.Malformed(), rudy.InvalidResponse, 0},
			{"disconnect", rudytest.Disconnect(), rudy.UnknownOutcome, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				m := rudytest.NewModel(t, p)
				c := modelClient(t, noRetry(m.Source()))
				m.Reply(rudytest.ModelReply{Text: "kept"}, rudytest.ModelReply{Text: "kept2"})
				m.Fail(rudytest.Inference, tc.fault, tc.fault)
				r, err := c.Generate(testCtx(t), ask("hi"))
				wantKind(t, err, tc.kind)
				if r.Text != "" || r.Status == rudy.StatusCompleted {
					t.Errorf("故障時 = %q %q", r.Status, r.Text)
				}
				var detail *rudy.Error
				if tc.after > 0 && (!errors.As(err, &detail) || detail.RetryAfter == nil || *detail.RetryAfter != tc.after) {
					t.Errorf("RetryAfter = %+v", detail)
				}
				if tc.fault == rudytest.Disconnect() && r.Status != rudy.StatusUnknown {
					t.Errorf("中斷後狀態 = %q", r.Status)
				}
				_, _, err = streamModel(t, c, ask("hi"))
				if err == nil {
					t.Error("串流故障未回報")
				}
				if r, err := c.Generate(testCtx(t), ask("hi")); err != nil || r.Text != "kept" {
					t.Errorf("故障後 = %q %v，未處理的請求不應消耗 Reply", r.Text, err)
				}
				if m.Count(rudytest.Inference) != 3 {
					t.Errorf("Count = %d", m.Count(rudytest.Inference))
				}
			})
		}

		t.Run("stall", func(t *testing.T) {
			t.Parallel()
			m := rudytest.NewModel(t, p)
			c := modelClient(t, m.Source())
			m.Reply(rudytest.ModelReply{Text: "kept"})
			m.Fail(rudytest.Inference, rudytest.Stall(), rudytest.Stall())
			started := time.Now()
			r, err := c.Generate(shortCtx(t), ask("hi"))
			if took := time.Since(started); took < 200*time.Millisecond || took > 3*time.Second {
				t.Errorf("Stall 應停到用戶端中斷：%v", took)
			}
			wantKind(t, err, rudy.UnknownOutcome)
			if r.Status != rudy.StatusUnknown {
				t.Errorf("Status = %q", r.Status)
			}
			if _, err := c.Stream(shortCtx(t), ask("hi"), nil); err == nil {
				t.Error("停滯的串流未回報錯誤")
			}
			if r, err := c.Generate(testCtx(t), ask("hi")); err != nil || r.Text != "kept" {
				t.Errorf("故障後 = %q %v", r.Text, err)
			}
		})

		t.Run("lose_response", func(t *testing.T) {
			t.Parallel()
			m := rudytest.NewModel(t, p)
			c := modelClient(t, m.Source())
			m.Reply(rudytest.ModelReply{Text: "lost1"}, rudytest.ModelReply{Text: "lost2"}, rudytest.ModelReply{Text: "lost3"}, rudytest.ModelReply{Text: "next"})
			m.Fail(rudytest.Inference, rudytest.LoseResponse(), rudytest.Interrupt(5))
			for range 2 {
				r, err := c.Generate(testCtx(t), ask("hi"))
				wantKind(t, err, rudy.UnknownOutcome)
				if r.Status != rudy.StatusUnknown || r.Text != "" {
					t.Errorf("回應遺失 = %q %q", r.Status, r.Text)
				}
			}
			m.Fail(rudytest.Inference, rudytest.LoseResponse())
			if _, err := c.Stream(testCtx(t), ask("hi"), nil); err == nil {
				t.Error("串流回應遺失未回報")
			}
			if r, err := c.Generate(testCtx(t), ask("hi")); err != nil || r.Text != "next" {
				t.Errorf("已處理的請求要消耗 Reply：%q %v", r.Text, err)
			}
		})

		t.Run("interrupt_stream", func(t *testing.T) {
			t.Parallel()
			m := rudytest.NewModel(t, p)
			src := m.Source()
			target, body := src.Endpoint+"/chat/completions", `{"model":"rudytest-model","messages":[{"role":"user","content":"hi"}],"stream":true}`
			if p == rudy.Responses {
				target, body = src.Endpoint+"/responses", `{"model":"rudytest-model","input":"hi","stream":true}`
			}
			reply := rudytest.ModelReply{Text: "abcdef"}
			m.Reply(reply)
			full := stream(t, src, "POST", target, body)
			total := len(full.events)
			if p == rudy.ChatCompletions {
				total-- // [DONE] 是正常結尾。
			}
			if full.err != nil || total < 3 {
				t.Fatalf("完整串流 = %d %v", len(full.events), full.err)
			}
			for _, n := range []int{-3, 0, 1, 2, total, 1000} {
				m.Reply(reply)
				m.Fail(rudytest.Inference, rudytest.Interrupt(n))
				got := stream(t, src, "POST", target, body)
				want := max(0, min(n, total))
				if got.status != 200 || !strings.HasPrefix(got.header.Get("Content-Type"), "text/event-stream") {
					t.Errorf("Interrupt(%d) 須先送出串流標頭：%d %q", n, got.status, got.header.Get("Content-Type"))
				}
				if len(got.events) != want || got.err == nil || slices.Contains(got.events, "[DONE]") {
					t.Errorf("Interrupt(%d)：事件 %d（要求 %d），結束錯誤 %v", n, len(got.events), want, got.err)
				}
			}
			c := modelClient(t, src)
			m.Reply(reply)
			m.Fail(rudytest.Inference, rudytest.Interrupt(total-2))
			r, got, err := streamModel(t, c, ask("hi"))
			wantKind(t, err, rudy.UnknownOutcome)
			if r.Status != rudy.StatusUnknown || !strings.HasPrefix("abcdef", strings.Join(got.text, "")) {
				t.Errorf("中斷的串流 = %q %q", r.Status, got.text)
			}
		})

		t.Run("per_operation", func(t *testing.T) {
			t.Parallel()
			m := rudytest.NewModel(t, p)
			c := modelClient(t, noRetry(m.Source()))
			m.Fail(rudytest.Models, rudytest.Unavailable())
			m.Fail(rudytest.Inference, rudytest.RateLimited(0), rudytest.Forbidden())
			_, err := c.Generate(testCtx(t), ask("hi"))
			wantKind(t, err, rudy.RateLimited)
			_, err = c.Discover(testCtx(t))
			wantKind(t, err, rudy.Unavailable)
			_, err = c.Generate(testCtx(t), ask("hi"))
			wantKind(t, err, rudy.PermissionDenied)
			if _, err := c.Generate(testCtx(t), ask("hi")); err != nil {
				t.Error(err)
			}
			if _, err := c.Discover(testCtx(t)); err != nil {
				t.Error(err)
			}
		})

		t.Run("default_retry", func(t *testing.T) {
			t.Parallel()
			m := rudytest.NewModel(t, p)
			c := modelClient(t, m.Source())
			m.Fail(rudytest.Models, rudytest.Unavailable(), rudytest.Unavailable())
			if _, err := c.Discover(testCtx(t)); err != nil || m.Count(rudytest.Models) != 3 {
				t.Errorf("唯讀重試 = %d %v", m.Count(rudytest.Models), err)
			}
		})
	})
}

// 狀態碼、Retry-After 與各協定的錯誤本文。
func TestStatusFaultWire(t *testing.T) {
	t.Parallel()
	faults := []struct {
		fault  rudytest.Fault
		status int
		after  string
	}{
		{rudytest.RateLimited(1500 * time.Millisecond), 429, "2"},
		{rudytest.RateLimited(2 * time.Second), 429, "2"},
		{rudytest.RateLimited(time.Nanosecond), 429, "1"},
		{rudytest.RateLimited(0), 429, ""},
		{rudytest.RateLimited(-time.Second), 429, ""},
		{rudytest.Unavailable(), 503, ""},
		{rudytest.Unauthorized(), 401, ""},
		{rudytest.Forbidden(), 403, ""},
	}
	eachService(t, func(t *testing.T, s service) {
		server := s.start(t)
		src := server.Source()
		for _, f := range faults {
			server.Fail(s.op, f.fault)
			res := do(t, src, "GET", s.probe(src), "")
			if res.status != f.status || res.header.Get("Retry-After") != f.after {
				t.Errorf("狀態 = %d Retry-After=%q，要求 %d %q", res.status, res.header.Get("Retry-After"), f.status, f.after)
			}
			// Agent 名片端點沒有協定指定的錯誤本文。
			if s.kind == rudy.SourceModel {
				if _, ok := object(t, res.body)["error"].(map[string]any); !ok {
					t.Errorf("模型錯誤本文 = %s", res.body)
				}
			}
			if s.kind == rudy.SourceCorgi {
				wantProblem(t, res, f.status)
			}
		}
		if res := do(t, src, "GET", s.probe(src), ""); res.status != 200 {
			t.Errorf("故障用完後 = %d", res.status)
		}
		if server.Count(s.op) != len(faults)+1 {
			t.Errorf("Count = %d", server.Count(s.op))
		}
	})
}

// 傳輸層故障在三種服務的行為相同。
func TestTransportFaultWire(t *testing.T) {
	t.Parallel()
	eachService(t, func(t *testing.T, s service) {
		server := s.start(t)
		src := server.Source()
		for name, f := range map[string]rudytest.Fault{"disconnect": rudytest.Disconnect(), "lose": rudytest.LoseResponse(), "interrupt": rudytest.Interrupt(9)} {
			server.Fail(s.op, f)
			if res := do(t, src, "GET", s.probe(src), ""); res.err == nil {
				t.Errorf("%s 應中斷連線，收到 %d %s", name, res.status, res.body)
			}
		}
		server.Fail(s.op, rudytest.Malformed())
		if res := do(t, src, "GET", s.probe(src), ""); res.err != nil || res.status/100 != 2 || json.Valid(res.body) {
			t.Errorf("Malformed = %d %q %v", res.status, res.body, res.err)
		}
		server.Fail(s.op, rudytest.Stall())
		started := time.Now()
		res := exchange(newRequest(t, shortCtx(t), src, "GET", s.probe(src), ""))
		if res.err == nil || time.Since(started) < 200*time.Millisecond {
			t.Errorf("Stall = %d %v %v", res.status, res.err, time.Since(started))
		}
		if res := do(t, src, "GET", s.probe(src), ""); res.status != 200 || server.Count(s.op) != 6 {
			t.Errorf("故障用完後 = %d，Count = %d", res.status, server.Count(s.op))
		}
	})
}
