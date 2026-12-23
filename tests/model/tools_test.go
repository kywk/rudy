package model_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

const toolParameters = `{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`

var syntheticTools = []model.Tool{
	{Name: "lookup", Description: "合成查詢工具", Parameters: json.RawMessage(toolParameters)},
	{Name: "search", Description: "合成搜尋工具", Parameters: json.RawMessage(`{"type":"object"}`)},
}

// 第二個工具的參數刻意不是有效 JSON，須原樣交給消費端。
var wantCalls = []model.ToolCall{
	{ID: "call-a", Name: "lookup", Arguments: `{"q": "合成業務回覆-丙案"}`},
	{ID: "call-b", Name: "search", Arguments: `{"q": 不是 JSON`},
}

func assertToolDeclarations(t *testing.T, p protocol, sent map[string]any) {
	t.Helper()
	tools, _ := sent["tools"].([]any)
	if len(tools) != len(syntheticTools) {
		t.Fatalf("tools = %v", sent["tools"])
	}
	for i, raw := range tools {
		tool, _ := raw.(map[string]any)
		if tool["type"] != "function" {
			t.Errorf("工具 %d 的 type = %v", i, tool["type"])
		}
		if p.protocol == rudy.ChatCompletions {
			tool, _ = tool["function"].(map[string]any)
		}
		var want any
		json.Unmarshal(syntheticTools[i].Parameters, &want)
		if tool["name"] != syntheticTools[i].Name || tool["description"] != syntheticTools[i].Description || !reflect.DeepEqual(tool["parameters"], want) {
			t.Errorf("工具 %d = %v", i, tool)
		}
	}
}

func toolReply(p protocol, text string) []byte {
	if p.protocol == rudy.ChatCompletions {
		var calls []any
		for _, c := range wantCalls {
			calls = append(calls, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Arguments}})
		}
		message := map[string]any{"role": "assistant", "content": nil, "tool_calls": calls}
		if text != "" {
			message["content"] = text
		}
		return marshal(map[string]any{
			"id": "chatcmpl-synthetic", "object": "chat.completion", "created": 1, "model": modelName,
			"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": "tool_calls"}},
		})
	}
	var output []any
	if text != "" {
		output = append(output, map[string]any{"type": "message", "id": "msg_synthetic", "status": "completed", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}})
	}
	for i, c := range wantCalls {
		output = append(output, functionCall(i, c, c.Arguments, "completed"))
	}
	return marshal(map[string]any{"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName, "status": "completed", "output": output})
}

// functionCall 的項目 id 與 call_id 不同，回傳結果要用 call_id。
func functionCall(i int, c model.ToolCall, arguments, status string) map[string]any {
	return map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_item_%d", i), "call_id": c.ID, "name": c.Name, "arguments": arguments, "status": status}
}

func TestGenerateToolCalls(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, text := range []string{"", "合成說明"} {
			t.Run("text="+text, func(t *testing.T) {
				f := newFake(t, reply(200, toolReply(p, text)))
				req := textRequest()
				req.Tools = syntheticTools
				resp, got, err := generate(t, newSource(f.endpoint(), p.protocol, rudy.CapabilityTools), f, req)
				if err != nil {
					t.Fatal(err)
				}
				assertToolDeclarations(t, p, decode(t, got.body))
				assertStatus(t, resp.Status, rudy.StatusCompleted)
				if !slices.Equal(resp.ToolCalls, wantCalls) {
					t.Errorf("ToolCalls = %+v", resp.ToolCalls)
				}
				if resp.Text != text {
					t.Errorf("Text = %q", resp.Text)
				}
				if p.protocol == rudy.ChatCompletions && resp.FinishReason != "tool_calls" {
					t.Errorf("FinishReason = %q", resp.FinishReason)
				}
				// generate 已核對實收一次，代表沒有自動送下一輪。
			})
		}
	})
}

// ---- Turns 回放 ----

var priorTurns = []model.Turn{
	{Text: "合成第一輪", Calls: wantCalls, Results: []model.ToolResult{{CallID: "call-a", Output: `{"found": true}`}, {CallID: "call-b", Output: "合成純文字結果"}}},
	{Calls: []model.ToolCall{{ID: "call-c", Name: "lookup", Arguments: `{}`}}, Results: []model.ToolResult{{CallID: "call-c", Output: ""}}},
	{Text: "合成第三輪"},
}

// flatten 把請求中的對話轉成一行一項，兩種協定用同一套預期值比對。
func flatten(p protocol, sent map[string]any) []string {
	var out []string
	say := func(m map[string]any) {
		// 只有工具呼叫的輪次，空白的助理訊息可有可無。
		if text := contentText(m["content"]); text != "" {
			out = append(out, fmt.Sprintf("%v:%s", m["role"], text))
		}
	}
	call := func(id, name, args any) { out = append(out, fmt.Sprintf("call:%v:%v:%v", id, name, args)) }
	if p.protocol == rudy.ChatCompletions {
		messages, _ := sent["messages"].([]any)
		for _, raw := range messages {
			m, _ := raw.(map[string]any)
			if m["role"] == "tool" {
				out = append(out, fmt.Sprintf("result:%v:%s", m["tool_call_id"], contentText(m["content"])))
				continue
			}
			say(m)
			calls, _ := m["tool_calls"].([]any)
			for _, raw := range calls {
				c, _ := raw.(map[string]any)
				function, _ := c["function"].(map[string]any)
				if c["type"] != "function" {
					out = append(out, "缺少 type:function")
				}
				call(c["id"], function["name"], function["arguments"])
			}
		}
		return out
	}
	items, _ := sent["input"].([]any)
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		switch m["type"] {
		case "function_call":
			call(m["call_id"], m["name"], m["arguments"])
		case "function_call_output":
			out = append(out, fmt.Sprintf("result:%v:%v", m["call_id"], m["output"]))
		default:
			say(m)
		}
	}
	return out
}

func wantConversation(p protocol) []string {
	want := []string{
		"user:" + secretInput,
		"assistant:合成第一輪",
		"call:call-a:lookup:" + wantCalls[0].Arguments,
		"call:call-b:search:" + wantCalls[1].Arguments,
		`result:call-a:{"found": true}`,
		"result:call-b:合成純文字結果",
		"call:call-c:lookup:{}",
		"result:call-c:",
		"assistant:合成第三輪",
	}
	if p.protocol == rudy.ChatCompletions {
		want = append([]string{"system:" + secretPrompt}, want...)
	}
	return want
}

func assertConversation(t *testing.T, p protocol, sent map[string]any) {
	t.Helper()
	got, want := flatten(p, sent), wantConversation(p)
	if !slices.Equal(got, want) {
		t.Errorf("對話內容不符\n得到:\n%s\n預期:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// 回放含工具結果的先前輪次。回覆再次要求工具時，Rudy 不執行也不續送。
func TestReplayTurns(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		t.Run("generate", func(t *testing.T) {
			f := newFake(t, reply(200, toolReply(p, "")))
			req := textRequest()
			req.Tools, req.Turns = syntheticTools, priorTurns
			resp, got, err := generate(t, newSource(f.endpoint(), p.protocol, rudy.CapabilityTools), f, req)
			if err != nil {
				t.Fatal(err)
			}
			sent := decode(t, got.body)
			assertConversation(t, p, sent)
			assertToolDeclarations(t, p, sent)
			if len(resp.ToolCalls) != 2 {
				t.Errorf("ToolCalls = %+v", resp.ToolCalls)
			}
		})
		t.Run("stream", func(t *testing.T) {
			frames, _ := script(p, spec{text: parts})
			f := newFake(t, serve(frames...))
			req := streamRequest()
			req.Tools, req.Turns = syntheticTools, priorTurns
			if _, err := stream(t, f, streamSource(f, p, rudy.CapabilityTools), req, nil); err != nil {
				t.Fatal(err)
			}
			sent := decode(t, f.requests()[0].body)
			assertConversation(t, p, sent)
			assertToolDeclarations(t, p, sent)
		})
	})
}

// ---- 串流工具片段 ----

// toolStream 交錯送出兩個工具的參數片段。indexes 為各工具的來源索引。
func toolStream(p protocol) (frames []frame, indexes []int) {
	split := func(s string) []string {
		r := []rune(s)
		return []string{string(r[:2]), string(r[2 : len(r)-2]), string(r[len(r)-2:])}
	}
	args := [][]string{split(wantCalls[0].Arguments), split(wantCalls[1].Arguments)}
	if p.protocol == rudy.ChatCompletions {
		piece := func(i int, extra map[string]any) {
			m := map[string]any{"index": i}
			for k, v := range extra {
				m[k] = v
			}
			frames = append(frames, delta(len(frames), map[string]any{"tool_calls": []any{m}}, nil))
		}
		open := func(i int) {
			c := wantCalls[i]
			piece(i, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": ""}})
		}
		more := func(i, n int) { piece(i, map[string]any{"function": map[string]any{"arguments": args[i][n]}}) }
		// 索引 1 先到，結果仍依索引排列。
		open(1)
		more(1, 0)
		open(0)
		for n := range 3 {
			more(0, n)
			if n > 0 {
				more(1, n)
			}
		}
		return append(frames, delta(900, map[string]any{}, "tool_calls"), done), []int{0, 1}
	}
	add := func(kind string, fields map[string]any) { frames = append(frames, ev(len(frames), kind, fields)) }
	add("response.created", map[string]any{"response": map[string]any{"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName, "status": "in_progress", "output": []any{}}})
	reasoning := map[string]any{"type": "reasoning", "id": "rs_synthetic", "summary": []any{}}
	add("response.output_item.added", map[string]any{"output_index": 0, "item": reasoning})
	for i, c := range wantCalls {
		add("response.output_item.added", map[string]any{"output_index": i + 1, "item": functionCall(i, c, "", "in_progress")})
	}
	for n := range 3 {
		for i := range wantCalls {
			add("response.function_call_arguments.delta", map[string]any{"output_index": i + 1, "item_id": fmt.Sprintf("fc_item_%d", i), "delta": args[i][n]})
		}
	}
	output := []any{reasoning}
	for i, c := range wantCalls {
		add("response.function_call_arguments.done", map[string]any{"output_index": i + 1, "item_id": fmt.Sprintf("fc_item_%d", i), "arguments": c.Arguments})
		add("response.output_item.done", map[string]any{"output_index": i + 1, "item": functionCall(i, c, c.Arguments, "completed")})
		output = append(output, functionCall(i, c, c.Arguments, "completed"))
	}
	final := marshal(map[string]any{"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName, "status": "completed", "output": output})
	return append(frames, terminal(900, "response.completed", final)), []int{1, 2}
}

// assembled 依 Index 串接事件中的工具片段，首個片段須帶識別碼與名稱。
func assembled(t *testing.T, c *collector) map[int]model.ToolCall {
	t.Helper()
	out := map[int]model.ToolCall{}
	for _, e := range c.kinds(rudy.EventToolCallDelta) {
		d := e.ToolCall
		if d == nil {
			t.Fatal("tool_call_delta 缺少 ToolCall")
		}
		call, seen := out[d.Index]
		if !seen {
			if d.ID == "" || d.Name == "" {
				t.Errorf("索引 %d 的首個片段缺少 ID 或 Name: %+v", d.Index, *d)
			}
			call.ID, call.Name = d.ID, d.Name
		}
		if d.ID != "" && d.ID != call.ID || d.Name != "" && d.Name != call.Name {
			t.Errorf("索引 %d 的 ID／Name 前後不一: %+v", d.Index, *d)
		}
		call.Arguments += d.Arguments
		out[d.Index] = call
	}
	return out
}

func TestStreamToolCalls(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		frames, indexes := toolStream(p)
		for name, on := range map[string]bool{"有回呼": true, "無回呼": false} {
			t.Run(name, func(t *testing.T) {
				f := newFake(t, serve(frames...))
				events := &collector{}
				var callback model.EventFunc
				if on {
					callback = events.on
				}
				req := streamRequest()
				req.Tools = syntheticTools
				resp, err := stream(t, f, streamSource(f, p, rudy.CapabilityTools), req, callback)
				if err != nil {
					t.Fatal(err)
				}
				assertToolDeclarations(t, p, decode(t, f.requests()[0].body))
				assertStatus(t, resp.Status, rudy.StatusCompleted)
				if !slices.Equal(resp.ToolCalls, wantCalls) {
					t.Errorf("ToolCalls = %+v", resp.ToolCalls)
				}
				if resp.Text != "" {
					t.Errorf("Text = %q", resp.Text)
				}
				if !on {
					return
				}
				assertEvents(t, p, events, frames)
				got := assembled(t, events)
				if len(got) != len(wantCalls) {
					t.Fatalf("工具索引 %d 個: %v", len(got), got)
				}
				for i, index := range indexes {
					if got[index] != wantCalls[i] {
						t.Errorf("索引 %d 串接結果 = %+v", index, got[index])
					}
				}
			})
		}
	})
}

// 中斷時保留已收到的工具片段。
func TestStreamToolCallsInterrupted(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		frames, _ := toolStream(p)
		head := frames[:7]
		f := newFake(t, abort(head...))
		events := &collector{}
		req := streamRequest()
		req.Tools = syntheticTools
		resp, err := stream(t, f, streamSource(f, p, rudy.CapabilityTools), req, events.on)
		assertStatus(t, resp.Status, rudy.StatusUnknown)
		assertKinds(t, err, rudy.Unavailable, rudy.UnknownOutcome)
		assertNoLeak(t, err)
		got := assembled(t, events)
		if len(resp.ToolCalls) != len(got) || len(got) == 0 {
			t.Fatalf("ToolCalls = %+v，事件中有 %d 個工具", resp.ToolCalls, len(got))
		}
		var keys []int
		for k := range got {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for i, k := range keys {
			if resp.ToolCalls[i] != got[k] {
				t.Errorf("ToolCalls[%d] = %+v，事件串接為 %+v", i, resp.ToolCalls[i], got[k])
			}
		}
	})
}

// ---- 串流前置檢查 ----

func TestStreamGates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		gate
		kind rudy.ErrorKind
	}{
		{gate{name: "未宣告 streaming", mutate: func(*model.Request) {}}, rudy.UnsupportedCapability},
		{gate{name: "未宣告 tools", caps: without(rudy.CapabilityTools), mutate: func(r *model.Request) { r.Tools = syntheticTools }}, rudy.UnsupportedCapability},
		{gate{name: "先前工具結果未宣告 tools", caps: without(rudy.CapabilityTools), mutate: func(r *model.Request) { r.Turns = priorTurns }}, rudy.UnsupportedCapability},
		{gate{name: "只有工具結果的輪次", caps: without(rudy.CapabilityTools), mutate: func(r *model.Request) {
			r.Turns = []model.Turn{{Results: []model.ToolResult{{CallID: "call-a", Output: secretReply}}}}
		}}, rudy.UnsupportedCapability},
		{gate{name: "未宣告 json_schema", caps: without(rudy.CapabilityJSONSchema), mutate: func(r *model.Request) { r.OutputSchema = schema }}, rudy.UnsupportedCapability},
		{gate{name: "未宣告 image_input", caps: without(rudy.CapabilityImageInput), mutate: attach("image/png")}, rudy.UnsupportedCapability},
		{gate{name: "輸入皆無", caps: allCapabilities, mutate: func(r *model.Request) { r.Input = rudy.Input{} }}, rudy.InvalidRequest},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				g := tc.gate
				g.stream = true
				assertGated(t, p, g, tc.kind)
				// onEvent 為 nil 不得繞過檢查。
				f := newFake(t, nil)
				source := newSource(f.endpoint(), p.protocol, g.caps...)
				credentials := &resolver{}
				source.Runtime.Credentials = credentials
				req := textRequest()
				g.mutate(&req)
				resp, err := newClient(t, source).Stream(context.Background(), req, nil)
				assertStatus(t, resp.Status, rudy.StatusNotSent)
				assertKinds(t, err, tc.kind)
				if credentials.calls.Load() != 0 {
					t.Error("取了憑證")
				}
				f.assertNoConnections(t)
			})
		}
	})
}
