// Package corgi 透過 Corgi 官方 Go SDK 處理受管 Agent 的專案、探索與任務。
// 何時建立子專案、選用哪個發布別名、是否派工與任務保存由消費端決定。
package corgi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"

	sdk "github.com/kywk/corgi/sdks/go"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/telemetry"
	"github.com/kywk/rudy/internal/transport"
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
type Client struct {
	source rudy.Source
	config rudy.CorgiConfig
	policy retry.Policy
	http   *http.Client
	api    *sdk.Client
	cached atomic.Pointer[snapshot] // 最近一次可快取的目錄。
}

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

var externalID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// New 只檢查設定，不連線、不取得憑證。來源種類不是 Corgi 時回報 InvalidConfig。
func New(source rudy.Source) (*Client, error) {
	if source.Kind != rudy.SourceCorgi {
		return nil, refused(rudy.InvalidConfig, "Kind must be corgi")
	}
	if err := source.Validate(); err != nil {
		return nil, err
	}
	config := *source.Corgi
	if source.CredentialRef == "" || source.Runtime.Credentials == nil {
		return nil, refused(rudy.InvalidConfig, "CredentialRef and Runtime.Credentials are required for corgi sources")
	}
	if !segment(config.Alias) {
		return nil, refused(rudy.InvalidConfig, "Corgi.Alias is not a valid path segment")
	}
	if config.ProjectID != "" && !segment(config.ProjectID) ||
		config.ProjectID == "" && (!segment(config.ParentProjectID) || !externalID.MatchString(config.ExternalProjectID)) {
		return nil, refused(rudy.InvalidConfig, "Corgi project identifiers are invalid")
	}
	// 傳輸層每次請求都會解析憑證，改由 context 提供，整次操作才會使用同一份。
	pinned := source
	pinned.Runtime.Credentials = pinnedCredential{}
	client, err := transport.New(pinned)
	if err != nil {
		return nil, err
	}
	c := &Client{source: source, config: config, http: record(client),
		policy: retry.Policy{Timeouts: source.Timeouts, MaxReadRetries: source.MaxReadRetries}}
	// 空白公鑰拒絕所有名片，取得公鑰後才以另一個用戶端取名片。
	c.api = c.client(sdk.JWKS{})
	return c, nil
}

// client 建立 SDK 用戶端。憑證由傳輸層加入，期限由 context 控制，兩者都不交給 SDK。
func (c *Client) client(keys sdk.JWKS) *sdk.Client {
	api := sdk.NewClient(c.source.Endpoint, "")
	api.HTTPClient, api.Timeout, api.CardKeys = c.http, 0, &keys
	return api
}

// segment 核對放入路徑的識別碼，條件與 SDK 相同，送出前即可分類。
func segment(id string) bool {
	return strings.TrimSpace(id) != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`)
}

// observed 觀測一次公開操作。憑證只在開始時取得一次。
func observed[T any](ctx context.Context, c *Client, name string, run func(context.Context) (T, error)) (T, error) {
	op := telemetry.Start(ctx, c.source, name)
	var out T
	live, err := c.authorize(op.Context)
	if err == nil {
		out, err = run(live)
	}
	op.End("", rudy.Result{}, err)
	return out, err
}

// CheckConnection 核對連線與專案權限，不建立子專案。子專案尚未建立不視為失敗。
func (c *Client) CheckConnection(ctx context.Context) error {
	_, err := observed(ctx, c, "check_connection", func(ctx context.Context) (struct{}, error) {
		if c.config.ProjectID == "" {
			_, _, err := c.find(ctx)
			return struct{}{}, err
		}
		_, err := c.directory(ctx, c.config.ProjectID)
		return struct{}{}, err
	})
	return err
}

// Discover 列出專案內的發布目標。每次都向 Gateway 確認，內容未變時沿用同一身分與專案的快取。
func (c *Client) Discover(ctx context.Context) (Directory, error) {
	return observed(ctx, c, "discover", func(ctx context.Context) (Directory, error) {
		project, err := c.project(ctx)
		if err != nil {
			return Directory{}, err
		}
		agents, err := c.directory(ctx, project)
		if err != nil {
			return Directory{}, err
		}
		return Directory{ProjectID: project, Agents: agents}, nil
	})
}

// Resolve 核對設定的發布別名、狀態、名片簽章與目的地。只有可接新工作時才回傳目標。
// 已有任務的查件與取消不需要呼叫。
func (c *Client) Resolve(ctx context.Context) (Resolved, error) {
	return observed(ctx, c, "resolve", c.resolve)
}

// FindSubproject 依外部識別碼查找子專案，不建立。找不到時第二個值為 false。
func (c *Client) FindSubproject(ctx context.Context) (Subproject, bool, error) {
	sub, err := observed(ctx, c, "find_subproject", func(ctx context.Context) (*Subproject, error) {
		sub, found, err := c.find(ctx)
		if err != nil || !found {
			return nil, err
		}
		return &sub, nil
	})
	if sub == nil {
		return Subproject{}, false, err
	}
	return *sub, true, nil
}

// EnsureSubproject 沿用既有子專案，確認不存在時才建立一次。這是唯一會建立子專案的操作。
// 錯誤符合 UnknownOutcome 時可能已經建立，須先查回，或以相同請求再呼叫。
func (c *Client) EnsureSubproject(ctx context.Context, req SubprojectRequest) (Subproject, error) {
	return observed(ctx, c, "ensure_subproject", func(ctx context.Context) (Subproject, error) {
		return c.ensure(ctx, req)
	})
}
