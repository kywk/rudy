// Package corgi 透過 Corgi 官方 Go SDK 處理受管 Agent 的專案、子專案與探索。
// 何時建立子專案、選用哪個發布別名與是否派工由消費端決定。
package corgi

import (
	"context"
	"encoding/json"

	"github.com/kywk/rudy"
)

// 下列代碼放在 rudy.Error.SourceCode，表示 Gateway 已正常回覆，但目標不能接新工作。
const (
	CodeSubprojectNotFound  = "subproject_not_found" // 尚未建立，或目前憑證看不到。
	CodeSubprojectArchived  = "subproject_archived"  // 已永久封存，外部識別碼不能再用。
	CodeSubprojectSuspended = "subproject_suspended" // 已停用。
	CodeAgentPaused         = "agent_paused"         // 發布別名暫停接受新工作。
	CodeAgentStatusUnknown  = "agent_status_unknown" // 無法辨識的狀態，視為不可用。
)

// Client 綁定單一 Corgi 來源，可並行使用。
type Client struct{}

// Agent 是目錄中的一個發布目標。內容為 Gateway 的宣告，送件前須以 Resolve 核對。
type Agent struct {
	Alias       string
	Kind        string          // 例如 managed、remote、group。保留不認得的值。
	Status      string          // available、paused。保留不認得的值，視為不可用。
	InputSchema json.RawMessage // 業務契約，輸入資料的 JSON Schema 原文。沒有設定時為 nil。
	Resources   []Resource
}

// Resource 是目標使用的 Skill 或 Harness 版本。
type Resource struct {
	Kind     string
	Slug     string
	Name     string
	Revision int64
}

// Directory 是單一專案的發布目錄。
type Directory struct {
	ProjectID string // 實際查詢的正式專案。
	Agents    []Agent
}

// Subproject 是已核對母專案與外部識別碼的子專案。
type Subproject struct {
	ID         string // 正式專案識別碼，執行時使用。
	ParentID   string
	ExternalID string
	Name       string
	Status     string // 例如 AVAILABLE、SUSPENDED、ARCHIVED。保留不認得的值。
}

// SubprojectRequest 是一次明確的建立意圖。消費端須先保存 IdempotencyKey，
// 重試同一意圖時沿用相同的鍵與名稱。
type SubprojectRequest struct {
	Name           string
	IdempotencyKey string
}

// Card 是已驗證 Gateway 簽章的名片摘要。能力宣告不授予權限。
type Card struct {
	Name       string
	Version    string
	Streaming  bool
	Receipt    bool // 宣告執行回條 receipt/v1。
	Recovery   bool // 宣告可依訊息識別碼查回 recovery/v1。
	InputModes []string
	Raw        []byte // 名片原始位元組。
}

// Resolved 是可接新工作的目標。
type Resolved struct {
	Target rudy.Target
	Agent  Agent
	Card   Card
}

// New 只檢查設定，不連線、不取得憑證。來源種類不是 Corgi 時回報 InvalidConfig。
func New(source rudy.Source) (*Client, error) { return nil, rudy.UnsupportedCapability }

// CheckConnection 核對連線與專案權限，不建立子專案。子專案尚未建立不視為失敗。
func (c *Client) CheckConnection(ctx context.Context) error { return rudy.UnsupportedCapability }

// Discover 列出專案內的發布目標。每次都向 Gateway 確認，內容未變時沿用同一身分與專案的快取。
func (c *Client) Discover(ctx context.Context) (Directory, error) {
	return Directory{}, rudy.UnsupportedCapability
}

// Resolve 核對設定的發布別名、狀態、名片簽章與目的地。只有可接新工作時才回傳目標。
// 已有任務的查件與取消不需要呼叫。
func (c *Client) Resolve(ctx context.Context) (Resolved, error) {
	return Resolved{}, rudy.UnsupportedCapability
}

// FindSubproject 依外部識別碼查找子專案，不建立。找不到時第二個值為 false。
func (c *Client) FindSubproject(ctx context.Context) (Subproject, bool, error) {
	return Subproject{}, false, rudy.UnsupportedCapability
}

// EnsureSubproject 沿用既有子專案，確認不存在時才建立一次。這是唯一會建立子專案的操作。
// 錯誤符合 UnknownOutcome 時可能已經建立，須先查回，或以相同請求再呼叫。
func (c *Client) EnsureSubproject(ctx context.Context, req SubprojectRequest) (Subproject, error) {
	return Subproject{}, rudy.UnsupportedCapability
}
