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
// 每次公開操作結束時、回傳前同步呼叫一次，可能並行，須儘快返回。
// 傳入的 context 保留呼叫端的值，但不受其取消影響。觀測不改變操作結果。
type Observer interface {
	Observe(context.Context, Observation)
}

// Observation 摘要一次公開操作。不含錯誤訊息、來源代碼、網址或任何內容。
type Observation struct {
	RequestID      string
	TaskID         string
	SourceID       string
	Kind           SourceKind
	Operation      string        // 例如 generate、send。同一操作的名稱固定。
	Duration       time.Duration // 從呼叫到回傳，含重試、等待與回呼。
	Status         Status        // 不涉及推論或任務的操作為空值。
	Failed         bool          // 操作回傳錯誤，包含呼叫端取消與回呼失敗。
	ErrorKind      ErrorKind     // 零值表示無錯誤分類。
	OutcomeUnknown bool          // 錯誤符合 UnknownOutcome，受理或執行結果不明。
	Verification   VerificationStatus
	Retries        int // 首次以外的重試請求數，不含正常輪詢。
	Usage          Usage
}
