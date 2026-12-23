package rudy

import (
	"context"
	"time"
)

type EventKind string

const (
	EventTextDelta     EventKind = "text_delta"
	EventToolCallDelta EventKind = "tool_call_delta"
	EventTaskStatus    EventKind = "task_status"
	EventArtifact      EventKind = "artifact"
	EventUsage         EventKind = "usage"
	EventProtocol      EventKind = "protocol"
)

// Event 是交給業務呼叫端的串流內容，可能含敏感資料，不可直接用於診斷。
type Event struct {
	Kind          EventKind
	RequestID     string
	TaskID        string
	Status        Status
	TextDelta     string
	ToolCall      *ToolCallDelta
	Usage         *Usage
	ProtocolEvent string
	Raw           []byte
}

// ToolCallDelta 依 Index 串接同一工具的片段，參數尚不一定是完整 JSON。
type ToolCallDelta struct {
	Index     int
	ID        string
	Name      string
	Arguments string
}

// Observer 接收去敏後的診斷資訊，不接收串流原件。
type Observer interface {
	Observe(context.Context, Observation)
}

type Observation struct {
	RequestID    string
	TaskID       string
	SourceID     string
	Kind         SourceKind
	Operation    string
	Duration     time.Duration
	Status       Status
	ErrorKind    ErrorKind // 零值表示無錯誤分類。
	Verification VerificationStatus
	Retries      int
	Usage        Usage
}
