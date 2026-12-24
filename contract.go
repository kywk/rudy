package rudy

import (
	"context"
	"encoding/json"
	"time"
)

// Runner 對指定來源執行一次工作，預設等待最終結果。
// 即使回傳錯誤，呼叫端仍須檢查已確認的狀態與任務紀錄。
type Runner interface {
	Run(context.Context, Source, Request, RunOptions) (Result, error)
}

// Request 的 MessageID 由消費端於送件前固定，供受理不明時查回。
type Request struct {
	RequestID    string
	MessageID    string
	Instruction  string
	Input        Input
	OutputSchema json.RawMessage
	Attachments  []Attachment
	Metadata     map[string]json.RawMessage
}

// Input 擇一提供文字或 JSON。非 nil 的 JSON 表示結構化輸入。
type Input struct {
	Text string
	JSON json.RawMessage
}

type Attachment struct {
	Name      string
	MediaType string
	Data      []byte
}

// RunOptions 的回呼為同步呼叫。回呼失敗時將錯誤交還呼叫端，
// 不據此取消遠端工作或重新送件。
type RunOptions struct {
	OnTask         func(context.Context, TaskRecord) error // 取得任務編號後、開始等待前保存。
	OnEvent        func(context.Context, Event) error      // nil 表示不訂閱串流。
	RemoteDeadline time.Time                               // 保留給來源端執行期限。目前沒有來源支援，非零即拒絕，須留空。
}

type Status string

const (
	StatusNotSent   Status = "not_sent"
	StatusRejected  Status = "rejected"
	StatusAccepted  Status = "accepted"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
	StatusUnknown   Status = "unknown"
)

// TaskRecord 僅保存識別資訊與已確認的事實。查回前仍須核對當下授權。
// TaskID 未知時保留 MessageID，不能由缺少 TaskID 推定未送出。
type TaskRecord struct {
	RequestID     string
	SourceID      string
	SourceVersion string
	Target        Target
	MessageID     string
	TaskID        string
	Status        Status
	Stop          StopEvidence
}

// Target 固定原目的地，網址不得含憑證。ProjectID 為實際執行的正式專案。
type Target struct {
	Kind      SourceKind
	Protocol  Protocol
	Endpoint  string
	Tenant    string // 核對名片後選定的 A2A 租戶，查件沿用。
	Gateway   string
	ProjectID string
	Alias     string
	AgentID   string
}

// StopEvidence 各欄獨立，nil 表示未確認。任務取消終態另見 StatusCancelled。
type StopEvidence struct {
	CancelAccepted    *bool
	ProcessStopped    *bool
	ResourcesReleased *bool
}

type Result struct {
	Status       Status
	Verification Verification
	Text         string
	Data         json.RawMessage
	RawOutput    []byte // 保留回條所核對的原始位元組。
	Usage        Usage
	TaskID       string
	Task         *TaskRecord // 立即回覆可為 nil。有紀錄時與 Status、TaskID 一致。
	Receipt      []byte
	Metadata     map[string]json.RawMessage
}

type VerificationStatus string

const (
	Unverified               VerificationStatus = "unverified"
	Verified                 VerificationStatus = "verified"
	VerificationFailedStatus VerificationStatus = "failed"
)

// Verification 分別保留整體與個別檢查結果，格式正確不表示回條有效。
type Verification struct {
	Status  VerificationStatus
	Reason  string
	Schema  CheckResult
	Receipt CheckResult
}

type CheckResult struct {
	Status VerificationStatus
	Reason string
}

type Provenance string

const (
	Reported  Provenance = "reported"
	Estimated Provenance = "estimated"
	Unknown   Provenance = "unknown"
)

// Measurement 未知時 Value 為 nil，零值來源也視為未知。
type Measurement[T any] struct {
	Value  *T
	Source Provenance
}

type Usage struct {
	InputTokens  Measurement[int64]
	OutputTokens Measurement[int64]
	TotalTokens  Measurement[int64]
	Cost         Measurement[Money]
}

type Money struct {
	Amount   string // 原幣別的十進位金額。
	Currency string
}
