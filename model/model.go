// Package model 提供直連模型的單輪請求。工具執行、下一輪與備援由消費端決定。
package model

import (
	"context"
	"encoding/json"

	"github.com/kywk/rudy"
)

// Request 是單輪推論的輸入。Turns 為消費端保存的先前輪次，依序接在 Input 之後。
// 共用欄位 Metadata 沒有對應的模型欄位，非空時回報 UnsupportedCapability。
type Request struct {
	rudy.Request
	Tools []Tool
	Turns []Turn
}

// Tool 只描述可供模型要求的函式，Rudy 不執行。Parameters 為 JSON Schema 物件。
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ToolCall 的 Arguments 保留模型原文，不保證是有效 JSON，由消費端核對後執行。
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Turn 依序為模型的回覆與工具要求、消費端執行工具後的結果，以及之後的使用者訊息。
// 空白欄位不送出，只填 Input 可連續加入使用者訊息。
type Turn struct {
	Text    string
	Calls   []ToolCall
	Results []ToolResult
	Input   string
}

type ToolResult struct {
	CallID string
	Output string
}

// Response 的 Refusal 為模型拒答說明。拒答仍是已完成的回覆，error 為 nil，
// 呼叫端須先檢查 Refusal 再採用 Text。來源拒絕請求則為 StatusRejected 與錯誤。
type Response struct {
	rudy.Result
	ID           string
	Model        string
	Refusal      string
	ToolCalls    []ToolCall
	FinishReason string // 來源回報的結束原因或狀態原文。
}

// Info 是探索所得的模型，不代表已確認其能力。
type Info struct {
	ID      string
	OwnedBy string
}

// EventFunc 同步接收事件。回傳錯誤時停止讀取，不重新送件。
type EventFunc func(context.Context, rudy.Event) error
