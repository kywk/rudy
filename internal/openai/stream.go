package openai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	sdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

// errIdle 只作為取消原因，用來區分閒置逾時與呼叫端取消。
var errIdle = errors.New("stream idle")

func interrupted(ctx context.Context) error {
	if context.Cause(ctx) == errIdle {
		return context.DeadlineExceeded
	}
	return ctx.Err()
}

// idleTimer 只在等待來源時計時，呼叫端處理事件的時間不算閒置。
type idleTimer struct{ active, stop func() }

func (t *idleTimer) start(ctx context.Context, cancel context.CancelCauseFunc, policy retry.Policy) {
	waiting, active, stop := policy.StreamContext(ctx)
	unhook := context.AfterFunc(waiting, func() { cancel(errIdle) })
	t.active, t.stop = active, func() { unhook(); stop() }
}

// activeBody 在收到任何位元組時回報活動，SSE 註解形式的保活訊息也計入。
type activeBody struct {
	io.ReadCloser
	timer *idleTimer
}

func (b activeBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.timer.active()
	}
	return n, err
}

// Stream 送出一次串流推論並重組回覆。emit 失敗時停止讀取，由呼叫端自行保留該錯誤，
// 此處只回傳來源錯誤，可能為 nil。Status 為 unknown 時的處理與 Generate 相同。
func (c *Client) Stream(ctx context.Context, policy retry.Policy, protocol rudy.Protocol, req Request, emit func(context.Context, rudy.Event) error) (Reply, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var timer idleTimer
	timer.start(ctx, cancel, policy)
	defer func() { timer.stop() }()

	sent := false
	resp, err := c.open(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
		sent = true
		timer.active()
	}}), protocol, req)
	timer.stop()
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		return NewReply(undelivered(sent, resp)), err
	}

	// 直接使用解碼器。SDK 的 Stream 無法區分正常結束與截斷，錯誤也會帶出來源原文。
	resp.Body = activeBody{resp.Body, &timer}
	decoder := ssestream.NewDecoder(resp)
	a := assembly{reply: NewReply(rudy.StatusUnknown), resp: resp}
	apply := a.response
	if protocol == rudy.ChatCompletions {
		apply = a.chat
	}
	for !a.done {
		if err := interrupted(ctx); err != nil {
			return a.result(req, err)
		}
		timer.start(ctx, cancel, policy)
		more := decoder.Next()
		timer.stop()
		if !more {
			err := decoder.Err()
			if err != nil {
				err = cmp.Or(interrupted(ctx), err)
			} else if a.reply.FinishReason == "" {
				err = invalidResponse(resp, "")
			}
			return a.result(req, err)
		}
		// 解碼器會在每行資料後補上換行，移除後才是原文。
		raw := bytes.TrimSuffix(decoder.Event().Data, []byte("\n"))
		if len(raw) == 0 {
			continue
		}
		if string(bytes.TrimSpace(raw)) == "[DONE]" {
			if a.reply.FinishReason == "" {
				return a.result(req, invalidResponse(resp, ""))
			}
			break
		}
		a.events = nil
		name, ok := apply(decoder.Event().Type, raw)
		if !ok {
			return a.result(req, invalidResponse(resp, ""))
		}
		if len(a.events) == 0 {
			a.events = []rudy.Event{{Kind: rudy.EventProtocol}}
		}
		for _, event := range a.events {
			event.ProtocolEvent, event.Raw = name, raw
			if emit(ctx, event) != nil {
				return a.result(req, interrupted(ctx))
			}
		}
	}
	return a.result(req, nil)
}

// open 只取得回應標頭，本文由呼叫端讀取及關閉。
func (c *Client) open(ctx context.Context, protocol rudy.Protocol, req Request) (resp *http.Response, err error) {
	into := option.WithResponseInto(&resp)
	if protocol == rudy.ChatCompletions {
		params := chatParams(req)
		params.StreamOptions.IncludeUsage = sdk.Bool(true)
		err = c.chat.NewStreaming(ctx, params, into).Err()
	} else {
		err = c.responses.NewStreaming(ctx, responseParams(req), into).Err()
	}
	return resp, requestError(ctx, resp, err)
}

// assembly 重組單次串流。內容先寫入 reply 再交給回呼，回呼失敗時仍保留該筆內容。
type assembly struct {
	reply   Reply
	indexes []int // 與 reply.ToolCalls 逐項對應的來源索引，維持遞增。
	resp    *http.Response
	events  []rudy.Event // 目前這筆 SSE 產生的事件。
	err     error        // 終止事件本身的錯誤。
	done    bool         // 不需再讀取。
}

// result 優先回報終止事件的錯誤，其次為格式錯誤，最後才是終止後的連線問題。
func (a *assembly) result(req Request, err error) (Reply, error) {
	if a.reply.Status == rudy.StatusCompleted && a.err == nil {
		a.err = a.reply.structure(req, a.resp)
	}
	if a.err != nil {
		err = a.err
	}
	return a.reply, err
}

func (a *assembly) text(delta string) {
	if delta != "" {
		a.reply.Text += delta
		a.events = append(a.events, rudy.Event{Kind: rudy.EventTextDelta, TextDelta: delta})
	}
}

// tool 併入一個工具片段。whole 表示 arguments 為完整參數，只補上尚未收到的部分。
// 缺少索引或同一索引出現不同識別碼時無法正確串接，視為格式錯誤。
func (a *assembly) tool(index *int, id, name, arguments string, whole bool) bool {
	if index == nil || *index < 0 {
		return false
	}
	i, found := slices.BinarySearch(a.indexes, *index)
	if !found {
		a.indexes = slices.Insert(a.indexes, i, *index)
		a.reply.ToolCalls = slices.Insert(a.reply.ToolCalls, i, ToolCall{})
	}
	call := &a.reply.ToolCalls[i]
	if id != "" && call.ID != "" && id != call.ID {
		return false
	}
	if whole {
		rest, ok := strings.CutPrefix(arguments, call.Arguments)
		if !ok {
			rest = ""
		}
		arguments = rest
	}
	delta := rudy.ToolCallDelta{Index: *index, Arguments: arguments}
	if call.ID == "" {
		call.ID, delta.ID = id, id
	}
	if call.Name == "" {
		call.Name, delta.Name = name, name
	}
	call.Arguments += arguments
	if delta.ID != "" || delta.Name != "" || delta.Arguments != "" {
		a.events = append(a.events, rudy.Event{Kind: rudy.EventToolCallDelta, ToolCall: &delta})
	}
	return true
}

func (a *assembly) usage() {
	u := a.reply.Usage
	if u.InputTokens.Value != nil || u.OutputTokens.Value != nil || u.TotalTokens.Value != nil {
		a.events = append(a.events, rudy.Event{Kind: rudy.EventUsage, Usage: &u})
	}
}

// fail 處理來源錯誤事件，只取代碼，不保留來源訊息。已確認的狀態不改寫。
func (a *assembly) fail(raw []byte) {
	code := errorCode(raw)
	if a.reply.Status == rudy.StatusUnknown {
		a.reply.Status, a.err = rudy.StatusFailed, nil
	}
	if a.err == nil {
		a.err = sourceError(failure(code), a.resp, code)
	}
	a.done = true
}

// errorCode 接受代碼位於最外層或 error 內，值可為字串或數字。沒有代碼時採用錯誤類型。
func errorCode(raw []byte) string {
	type fields struct {
		Code json.RawMessage `json:"code"`
		Type json.RawMessage `json:"type"`
	}
	var outer struct {
		Code  json.RawMessage `json:"code"`
		Error json.RawMessage `json:"error"`
	}
	var inner fields
	// 錯誤內容可能不是物件，解析失敗時視為沒有代碼。
	_ = json.Unmarshal(raw, &outer)
	_ = json.Unmarshal(outer.Error, &inner)
	for _, value := range []json.RawMessage{inner.Code, outer.Code, inner.Type} {
		var s string
		var n json.Number
		if json.Unmarshal(value, &s) == nil && s != "" {
			return s
		}
		if json.Unmarshal(value, &n) == nil && n != "" {
			return n.String()
		}
	}
	return ""
}

func present(raw json.RawMessage) bool { return len(raw) != 0 && string(raw) != "null" }

type chatChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Index        int    `json:"index"`
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Content   string `json:"content"`
			Refusal   string `json:"refusal"`
			ToolCalls []struct {
				Index    *int   `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *chatUsage      `json:"usage"`
	Error json.RawMessage `json:"error"`
}

// chat 併入一筆 Chat Completions 片段，回傳事件名稱及是否可解析。
func (a *assembly) chat(name string, raw []byte) (string, bool) {
	var in chatChunk
	if json.Unmarshal(raw, &in) != nil {
		return name, false
	}
	a.reply.ID, a.reply.Model = cmp.Or(a.reply.ID, in.ID), cmp.Or(a.reply.Model, in.Model)
	finish := ""
	for _, choice := range in.Choices {
		if choice.Index != 0 { // 只要求一個候選，與一般請求同樣採用第一個。
			continue
		}
		a.text(choice.Delta.Content)
		a.reply.Refusal += choice.Delta.Refusal
		for _, call := range choice.Delta.ToolCalls {
			if !a.tool(call.Index, call.ID, call.Function.Name, call.Function.Arguments, false) {
				return name, false
			}
		}
		finish = cmp.Or(finish, choice.FinishReason)
	}
	if in.Usage != nil {
		a.reply.setUsage(in.Usage.Input, in.Usage.Output, in.Usage.Total)
		a.usage()
	}
	first := a.reply.FinishReason == "" && finish != ""
	if first {
		a.reply.FinishReason = finish
	}
	if name == "error" || present(in.Error) {
		a.fail(raw)
	} else if first {
		a.err = a.reply.finishChat(a.resp)
	}
	return name, true
}

// responseEvent 的內容依事件類型才解析，未使用的事件不因格式不同而失敗。
type responseEvent struct {
	Type      string          `json:"type"`
	Index     *int            `json:"output_index"`
	Delta     json.RawMessage `json:"delta"`
	Arguments json.RawMessage `json:"arguments"`
	Item      json.RawMessage `json:"item"`
	Response  json.RawMessage `json:"response"`
	Error     json.RawMessage `json:"error"`
}

// response 併入一筆 Responses 事件，回傳事件名稱及是否可解析。
func (a *assembly) response(name string, raw []byte) (string, bool) {
	var in responseEvent
	if json.Unmarshal(raw, &in) != nil {
		return name, false
	}
	name = cmp.Or(in.Type, name)
	if name == "error" || present(in.Error) {
		a.fail(raw)
		return name, true
	}
	var value string
	switch name {
	case "response.created", "response.in_progress":
		var reply struct {
			ID    string `json:"id"`
			Model string `json:"model"`
		}
		// 進度事件只用來提早取得識別碼，缺少時不影響後續內容。
		if present(in.Response) && json.Unmarshal(in.Response, &reply) != nil {
			return name, false
		}
		a.reply.ID, a.reply.Model = cmp.Or(a.reply.ID, reply.ID), cmp.Or(a.reply.Model, reply.Model)
	case "response.output_text.delta":
		if json.Unmarshal(in.Delta, &value) != nil {
			return name, false
		}
		a.text(value)
	case "response.refusal.delta":
		if json.Unmarshal(in.Delta, &value) != nil {
			return name, false
		}
		a.reply.Refusal += value
	case "response.function_call_arguments.delta":
		return name, json.Unmarshal(in.Delta, &value) == nil && a.tool(in.Index, "", "", value, false)
	case "response.function_call_arguments.done":
		return name, json.Unmarshal(in.Arguments, &value) == nil && a.tool(in.Index, "", "", value, true)
	case "response.output_item.added", "response.output_item.done":
		var item struct {
			Type      string          `json:"type"`
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(in.Item, &item) != nil {
			return name, false
		}
		if item.Type != "function_call" {
			break
		}
		// 新增時的參數可能與後續片段重複，只採用完成時的完整參數。
		if name == "response.output_item.done" && json.Unmarshal(item.Arguments, &value) != nil {
			return name, false
		}
		return name, a.tool(in.Index, item.CallID, item.Name, value, true)
	case "response.completed", "response.incomplete", "response.failed":
		// 完整回覆未附狀態時，以事件類型為準。
		a.reply.FinishReason = strings.TrimPrefix(name, "response.")
		a.reply, a.err = decodeResponse(in.Response, a.resp, a.reply)
		a.usage()
		a.done = true
	}
	return name, true
}
