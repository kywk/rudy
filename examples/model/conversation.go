// Package model 示範消費端如何串流顯示模型回覆、授權並執行工具，再決定是否送出下一輪。
// 本範例不建立連線，用戶端由呼叫端以 model.New 建立後傳入。
package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

// Host 是消費端自行提供的能力。Rudy 不授權也不執行工具。
type Host struct {
	ShowText func(delta string) error
	ShowTool func(delta rudy.ToolCallDelta) error // 參數尚不完整，僅供顯示進度。
	Allow    func(ctx context.Context, call model.ToolCall) bool
	Execute  func(ctx context.Context, call model.ToolCall) (string, error)
}

// ErrTooManyRounds 表示已達消費端設定的輪數上限。
var ErrTooManyRounds = errors.New("too many rounds")

// Converse 最多送出 rounds 輪推論，每輪都是消費端的獨立決定。
// 發生錯誤時直接交還呼叫端，結果不明也不重送。
func Converse(ctx context.Context, client *model.Client, req model.Request, host Host, rounds int) (model.Response, error) {
	var last model.Response
	for range rounds {
		reply, err := client.Stream(ctx, req, host.show)
		last = reply
		// 只有確認完成的回覆才可執行工具。中斷時的參數可能只有一部分。
		if err != nil || reply.Status != rudy.StatusCompleted || reply.Refusal != "" || len(reply.ToolCalls) == 0 {
			return reply, err
		}
		turn := model.Turn{Text: reply.Text, Calls: reply.ToolCalls}
		for _, call := range reply.ToolCalls {
			output, err := host.run(ctx, call)
			if err != nil {
				return reply, err
			}
			turn.Results = append(turn.Results, model.ToolResult{CallID: call.ID, Output: output})
		}
		req.Turns = append(req.Turns[:len(req.Turns):len(req.Turns)], turn)
	}
	return last, ErrTooManyRounds
}

func (h Host) show(_ context.Context, event rudy.Event) error {
	switch event.Kind {
	case rudy.EventTextDelta:
		return h.ShowText(event.TextDelta)
	case rudy.EventToolCallDelta:
		return h.ShowTool(*event.ToolCall)
	}
	return nil
}

// run 先核對參數與授權。未獲准時告知模型，由模型改以其他方式回答。
func (h Host) run(ctx context.Context, call model.ToolCall) (string, error) {
	if !json.Valid([]byte(call.Arguments)) {
		return `{"error":"arguments are not valid JSON"}`, nil
	}
	if !h.Allow(ctx, call) {
		return `{"error":"not allowed"}`, nil
	}
	output, err := h.Execute(ctx, call)
	if err != nil {
		return "", fmt.Errorf("tool %s: %w", call.Name, err)
	}
	return output, nil
}
