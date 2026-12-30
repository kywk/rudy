package a2a

import (
	"encoding/json"
	"strings"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy"
)

// NewResult 明示尚未驗證及未知用量。
func NewResult(status rudy.Status) rudy.Result {
	unverified := rudy.CheckResult{Status: rudy.Unverified}
	tokens := rudy.Measurement[int64]{Source: rudy.Unknown}
	return rudy.Result{
		Status:       status,
		Verification: rudy.Verification{Status: rudy.Unverified, Schema: unverified, Receipt: unverified},
		Usage:        rudy.Usage{InputTokens: tokens, OutputTokens: tokens, TotalTokens: tokens, Cost: rudy.Measurement[rudy.Money]{Source: rudy.Unknown}},
	}
}

// decodeReply 解析送件回覆，內容須恰為訊息或任務之一。
// 第二個回傳值為 false 時表示格式不符，結果仍保留已確認的部分。
func decodeReply(payload []byte) (rudy.Result, bool) {
	var in struct {
		Message json.RawMessage `json:"message"`
		Task    json.RawMessage `json:"task"`
	}
	if !Distinct(payload) || json.Unmarshal(payload, &in) != nil || absent(in.Message) == absent(in.Task) {
		return NewResult(rudy.StatusUnknown), false
	}
	if absent(in.Task) {
		return decodeMessage(in.Message)
	}
	return decodeTask(in.Task)
}

// decodeMessage 解析立即回覆。角色不是 Agent 的訊息可能只是送出內容的回傳，不視為成果。
func decodeMessage(raw json.RawMessage) (rudy.Result, bool) {
	result := NewResult(rudy.StatusUnknown)
	var in struct {
		Role     sdk.MessageRole            `json:"role"`
		Parts    json.RawMessage            `json:"parts"`
		Metadata map[string]json.RawMessage `json:"metadata"`
	}
	if !Unambiguous(raw) || json.Unmarshal(raw, &in) != nil || in.Role != sdk.MessageRoleAgent || absent(in.Parts) {
		return result, false
	}
	result.RawOutput = in.Parts
	var parts []part
	if json.Unmarshal(in.Parts, &parts) != nil || len(parts) == 0 {
		return result, false
	}
	var out content
	if !out.add(parts) {
		return result, false
	}
	result.Status, result.Metadata = rudy.StatusCompleted, in.Metadata
	reserve(result.Metadata)
	result.Text, result.Data = out.text(), out.structured()
	return result, true
}

var states = map[sdk.TaskState]rudy.Status{
	sdk.TaskStateSubmitted:     rudy.StatusAccepted,
	sdk.TaskStateWorking:       rudy.StatusAccepted,
	sdk.TaskStateInputRequired: rudy.StatusAccepted,
	sdk.TaskStateAuthRequired:  rudy.StatusAccepted,
	sdk.TaskStateCompleted:     rudy.StatusCompleted,
	sdk.TaskStateFailed:        rudy.StatusFailed,
	sdk.TaskStateCanceled:      rudy.StatusCancelled,
	sdk.TaskStateRejected:      rudy.StatusRejected,
}

// State 取出任務狀態原文，以及是否為可辨識的狀態。
func State(result rudy.Result) (string, bool) {
	var state string
	if json.Unmarshal(result.Metadata["a2a.state"], &state) != nil {
		return "", false
	}
	_, known := states[sdk.TaskState(state)]
	return state, known
}

// NeedsAction 判斷任務是否停在需要輸入或授權的狀態。
func NeedsAction(state string) bool {
	return state == string(sdk.TaskStateInputRequired) || state == string(sdk.TaskStateAuthRequired)
}

// ActionRequired 說明停在需要輸入或授權的任務，繼續等待不會有進展。其他狀態回傳 nil。
func ActionRequired(result rudy.Result) error {
	state, _ := State(result)
	if !NeedsAction(state) {
		return nil
	}
	return &rudy.Error{Kind: rudy.UnsupportedCapability, SourceCode: state, Reason: "task requires caller action"}
}

// Keep 回傳紀錄中已確認的狀態與識別碼。
func Keep(record rudy.TaskRecord) rudy.Result {
	result := NewResult(record.Status)
	result.TaskID, result.Task = record.TaskID, &record
	return result
}

// decodeTask 逐層解析。取得任務識別碼即確認受理，之後的格式問題
// 不影響已確認的識別碼與狀態。欄位重複的部分一律不採用。
func decodeTask(raw json.RawMessage) (rudy.Result, bool) {
	result := NewResult(rudy.StatusUnknown)
	var in struct {
		ID        string          `json:"id"`
		ContextID json.RawMessage `json:"contextId"`
		Status    json.RawMessage `json:"status"`
		Artifacts json.RawMessage `json:"artifacts"`
		History   json.RawMessage `json:"history"`
		Metadata  json.RawMessage `json:"metadata"`
	}
	if !Distinct(raw) || json.Unmarshal(raw, &in) != nil || in.ID == "" {
		return result, false
	}
	result.TaskID, result.Status = in.ID, rudy.StatusAccepted

	valid := absent(in.Metadata) || json.Unmarshal(in.Metadata, &result.Metadata) == nil
	reserve(result.Metadata)
	keepString(&result, "a2a.contextId", in.ContextID)
	status, ok := decodeStatus(in.Status)
	valid = status.apply(&result) && ok && Unambiguous(in.History) && valid

	var artifacts []struct {
		Parts []part `json:"parts"`
	}
	if !absent(in.Artifacts) {
		if !Unambiguous(in.Artifacts) {
			return result, false
		}
		result.RawOutput = in.Artifacts
		if json.Unmarshal(in.Artifacts, &artifacts) != nil {
			return result, false
		}
	}
	var out content
	for _, a := range artifacts {
		valid = out.add(a.Parts) && valid
	}
	if len(artifacts) != 0 {
		result.Text, result.Data = out.text(), out.structured()
	} else {
		text, ok := status.text()
		result.Text, valid = text, ok && valid
	}
	return result, valid
}

// reserve 移除遠端 metadata 中由本套件填寫的鍵。
func reserve(metadata map[string]json.RawMessage) {
	for _, key := range []string{"a2a.state", "a2a.contextId", "a2a.timestamp"} {
		delete(metadata, key)
	}
}

// keepString 以來源的 JSON 字串原文記下 key，來源沒有提供字串時移除舊值。
func keepString(result *rudy.Result, key string, raw json.RawMessage) {
	var value *string
	if json.Unmarshal(raw, &value) != nil || value == nil {
		delete(result.Metadata, key)
		return
	}
	if result.Metadata == nil {
		result.Metadata = make(map[string]json.RawMessage)
	}
	result.Metadata[key] = raw
}

type taskStatus struct {
	State     json.RawMessage `json:"state"`
	Timestamp json.RawMessage `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
}

// decodeStatus 解析狀態。只有狀態訊息的欄位重複時，仍保留狀態。
func decodeStatus(raw json.RawMessage) (taskStatus, bool) {
	var s taskStatus
	if !Distinct(raw) || json.Unmarshal(raw, &s) != nil {
		return taskStatus{}, false
	}
	if !Unambiguous(s.Message) {
		s.Message = nil
		return s, false
	}
	return s, true
}

// apply 記下狀態原文並更新可辨識的狀態。無法辨識時回傳 false，不改變結果的狀態。
func (s taskStatus) apply(result *rudy.Result) bool {
	var state *string
	if json.Unmarshal(s.State, &state) != nil || state == nil {
		return false
	}
	if result.Metadata == nil {
		result.Metadata = make(map[string]json.RawMessage)
	}
	result.Metadata["a2a.state"] = s.State
	keepString(result, "a2a.timestamp", s.Timestamp) // 時間與狀態一起更新。
	known, ok := states[sdk.TaskState(*state)]
	if ok {
		result.Status = known
	}
	return ok
}

// text 取出狀態訊息的文字，沒有訊息時為空。
func (s taskStatus) text() (string, bool) {
	if absent(s.Message) {
		return "", true
	}
	var message struct {
		Parts []part `json:"parts"`
	}
	var out content
	ok := json.Unmarshal(s.Message, &message) == nil && out.add(message.Parts)
	return out.text(), ok
}

// part 只宣告需要的欄位，未採用 SDK 型別以保留 data 原文。
type part struct {
	Text *string         `json:"text"`
	Raw  *string         `json:"raw"`
	URL  *string         `json:"url"`
	Data json.RawMessage `json:"data"`
}

// content 依序彙整各成果的文字與 data 片段。
type content struct {
	texts []string
	data  []json.RawMessage
}

// add 加入一個成果或一則訊息。片段須恰有一種內容，不符時略過並回傳 false。
func (c *content) add(parts []part) bool {
	valid, found := true, false
	var text strings.Builder
	for _, p := range parts {
		n := 0
		for _, field := range []*string{p.Text, p.Raw, p.URL} {
			if field != nil {
				n++
			}
		}
		// 沒有其他內容時，data 的 null 才是實際值。
		data := !absent(p.Data) || n == 0 && len(p.Data) != 0
		if data {
			n++
		}
		switch {
		case n != 1:
			valid = false
		case data:
			c.data = append(c.data, p.Data)
		case p.Text != nil:
			found = true
			text.WriteString(*p.Text)
		}
	}
	if found {
		c.texts = append(c.texts, text.String())
	}
	return valid
}

func (c *content) text() string { return strings.Join(c.texts, "\n") }

func (c *content) structured() json.RawMessage {
	if len(c.data) != 1 {
		return nil
	}
	return c.data[0]
}
