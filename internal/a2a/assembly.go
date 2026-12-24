package a2a

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"github.com/kywk/rudy"
)

// assembly 彙整單次串流的狀態與成果。
type assembly struct {
	base      rudy.Result // 最後確認的狀態、識別碼與 metadata。
	note      string      // 沒有成果時採用的文字。
	artifacts []artifact
	whole     json.RawMessage // 任務事件附上的完整成果陣列，之後未再更新才有效。
	done      bool
}

// Task 回傳目前的任務識別碼與狀態，尚未取得時識別碼為空。
func (a *assembly) Task() (string, rudy.Status) { return a.base.TaskID, a.base.Status }

// Done 表示已收到最後一筆需要的事件，不必等待來源關閉連線。
func (a *assembly) Done() bool { return a.done }

// Result 回傳目前彙整的結果，規則與查件相同。
func (a *assembly) Result() rudy.Result {
	result := a.base
	result.Text = a.note
	if len(a.artifacts) == 0 {
		return result
	}
	var out content
	for _, item := range a.artifacts {
		out.add(item.parts)
	}
	result.Text, result.Data, result.RawOutput = out.text(), out.structured(), a.whole
	if a.whole == nil {
		raws := make([][]byte, len(a.artifacts))
		for i, item := range a.artifacts {
			raws[i] = item.encode()
		}
		result.RawOutput = slices.Concat([]byte("["), bytes.Join(raws, []byte(",")), []byte("]"))
	}
	return result
}

// apply 併入一筆事件。格式或任務識別碼不符時回傳 false，該筆事件不得交付，
// 但其中已確認的識別碼與狀態仍會保留。
func (a *assembly) apply(raw []byte) (rudy.Event, bool) {
	event := rudy.Event{Kind: rudy.EventProtocol, Raw: raw}
	var fields map[string]json.RawMessage
	if !Distinct(raw) || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return event, false
	}
	maps.DeleteFunc(fields, func(_ string, value json.RawMessage) bool { return absent(value) })
	known := 0
	for _, name := range []string{"task", "statusUpdate", "artifactUpdate", "message"} {
		if _, ok := fields[name]; ok {
			event.ProtocolEvent = name
			known++
		}
	}
	if known > 1 {
		return event, false
	}
	ok, body := true, fields[event.ProtocolEvent]
	switch event.ProtocolEvent {
	case "task":
		event.Kind, ok = rudy.EventTaskStatus, a.task(body)
		event.Status = a.base.Status
	case "statusUpdate":
		event.Kind, ok = rudy.EventTaskStatus, a.status(body)
		event.Status = a.base.Status
	case "artifactUpdate":
		event.Kind = rudy.EventArtifact
		event.TextDelta, ok = a.artifact(body)
	case "message":
		ok = a.message(body)
	default:
		// 未知事件只在名稱明確時標示，內容原樣交付。
		if len(fields) == 1 {
			for name := range fields {
				event.ProtocolEvent = name
			}
		}
	}
	event.TaskID = a.base.TaskID
	return event, ok
}

// claim 固定首次取得的任務識別碼，之後只接受同一任務。
func (a *assembly) claim(id string) bool {
	if a.base.TaskID == "" && id != "" {
		a.base.TaskID, a.base.Status = id, rudy.StatusAccepted
	}
	return id != "" && id == a.base.TaskID
}

func (a *assembly) task(raw json.RawMessage) bool {
	reply, ok := decodeTask(raw)
	if !a.claim(reply.TaskID) {
		return false
	}
	if _, known := State(reply); !known {
		reply.Status = a.base.Status
	}
	a.base, a.note = reply, reply.Text
	a.settle()
	if absent(reply.RawOutput) {
		return ok
	}
	var raws []json.RawMessage
	ok = json.Unmarshal(reply.RawOutput, &raws) == nil && ok
	artifacts := make([]artifact, len(raws))
	for i, raw := range raws {
		var valid bool
		artifacts[i], valid = decodeArtifact(raw)
		ok = valid && ok
	}
	if !ok {
		// 成果無法逐項解析時，與查件相同，只保留 base 中可用的部分。
		a.artifacts = nil
	} else if len(artifacts) != 0 {
		a.artifacts, a.whole = artifacts, reply.RawOutput
	}
	return ok
}

func (a *assembly) status(raw json.RawMessage) bool {
	var in struct {
		TaskID    string          `json:"taskId"`
		ContextID json.RawMessage `json:"contextId"`
		Status    json.RawMessage `json:"status"`
	}
	if !Distinct(raw) || json.Unmarshal(raw, &in) != nil || !a.claim(in.TaskID) {
		return false
	}
	status, valid := decodeStatus(in.Status)
	if !status.apply(&a.base) {
		return false
	}
	if !absent(in.ContextID) {
		keepString(&a.base, "a2a.contextId", in.ContextID)
	}
	a.settle()
	var ok bool
	a.note, ok = status.text()
	return valid && (ok || len(a.artifacts) != 0)
}

// settle 在任務結束或需要呼叫端處理時停止讀取。
func (a *assembly) settle() {
	state, known := State(a.base)
	a.done = known && (a.base.Status != rudy.StatusAccepted || NeedsAction(state))
}

func (a *assembly) artifact(raw json.RawMessage) (string, bool) {
	var in struct {
		TaskID   string          `json:"taskId"`
		Append   bool            `json:"append"`
		Artifact json.RawMessage `json:"artifact"`
	}
	if !Distinct(raw) || json.Unmarshal(raw, &in) != nil || !a.claim(in.TaskID) {
		return "", false
	}
	item, ok := decodeArtifact(in.Artifact)
	var delta content
	if !ok || item.id == "" || !delta.add(item.parts) {
		return "", false
	}
	a.whole = nil
	i := slices.IndexFunc(a.artifacts, func(old artifact) bool { return old.id == item.id })
	switch {
	case i < 0:
		a.artifacts = append(a.artifacts, item)
	case in.Append:
		a.artifacts[i].extend(item)
	default:
		a.artifacts[i] = item
	}
	return delta.text(), true
}

// message 採用立即訊息。已有任務時，訊息只是過程資訊，不代表任務完成。
func (a *assembly) message(raw json.RawMessage) bool {
	if a.base.TaskID != "" {
		var in struct {
			TaskID string `json:"taskId"`
		}
		return Unambiguous(raw) && json.Unmarshal(raw, &in) == nil && (in.TaskID == "" || in.TaskID == a.base.TaskID)
	}
	reply, ok := decodeMessage(raw)
	a.base, a.note, a.done = reply, reply.Text, ok
	return ok
}

// artifact 保留成果原文。接續片段後改由欄位與各片段原文重組。
type artifact struct {
	id     string
	raw    json.RawMessage
	fields map[string]json.RawMessage
	raws   []json.RawMessage
	parts  []part
}

func decodeArtifact(raw json.RawMessage) (artifact, bool) {
	item := artifact{raw: raw}
	var in struct {
		ID    string            `json:"artifactId"`
		Parts []json.RawMessage `json:"parts"`
	}
	if !Unambiguous(raw) || json.Unmarshal(raw, &item.fields) != nil || item.fields == nil || json.Unmarshal(raw, &in) != nil {
		return item, false
	}
	item.id, item.raws = in.ID, in.Parts
	item.parts = make([]part, len(in.Parts))
	for i, raw := range in.Parts {
		if json.Unmarshal(raw, &item.parts[i]) != nil {
			return item, false
		}
	}
	return item, true
}

func (a *artifact) extend(next artifact) {
	a.raw = nil
	a.raws = append(a.raws, next.raws...)
	a.parts = append(a.parts, next.parts...)
	for name, value := range next.fields {
		if _, ok := a.fields[name]; !ok {
			a.fields[name] = value
		}
	}
}

// encode 不使用 json.Marshal，因為它會改寫原文的空白與跳脫字元。
func (a artifact) encode() []byte {
	if a.raw != nil {
		return a.raw
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for i, name := range slices.Sorted(maps.Keys(a.fields)) {
		if i > 0 {
			out.WriteByte(',')
		}
		key, _ := json.Marshal(name)
		out.Write(key)
		out.WriteByte(':')
		if name != "parts" {
			out.Write(a.fields[name])
			continue
		}
		out.WriteByte('[')
		for i, raw := range a.raws {
			if i > 0 {
				out.WriteByte(',')
			}
			out.Write(raw)
		}
		out.WriteByte(']')
	}
	out.WriteByte('}')
	return out.Bytes()
}
