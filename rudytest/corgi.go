package rudytest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy"
)

// ReceiptState 決定任務完成時的執行回條。
type ReceiptState int

const (
	ReceiptValid    ReceiptState = iota // 預設，回條符合成果。
	ReceiptMissing                      // 沒有回條。
	ReceiptTampered                     // 回條簽章有效，但不符合成果。
)

// Corgi 依 Corgi v1 契約模擬 Gateway 的消費端介面。只有一個母專案與一個發布別名。
type Corgi struct {
	*Server
	key      ed25519.PrivateKey
	card     CardState
	paused   bool
	contract json.RawMessage
	replies  []CorgiReply
	tasks    []*task
	children []child
}

// CorgiReply 決定一次受管送件的結果。只有完成的任務帶有成果，一律為單一 JSON 資料，
// 鍵經排序並去除空白。只有 Text 時送出 {"text": Text}。不支援 Message。
type CorgiReply struct {
	TaskReply
	Receipt ReceiptState
	Usage   *CorgiUsage // 任務完成時由 usage/v1 交付，nil 表示 Agent 沒有回報。
}

// CorgiUsage 是 Agent 回報的用量。空字串與 nil 的欄位不送出。
type CorgiUsage struct {
	ModelProfile              string
	InputTokens, OutputTokens *int64
	EstimatedCost, Currency   string
}

// Subproject 是模擬服務保存的子專案。
type Subproject struct {
	ProjectID         string
	ExternalProjectID string
	Name              string
}

const (
	parentProject = "project-1"
	alias         = "summary"
)

// NewCorgi 啟動模擬 Gateway。Source 指向既有母專案與發布別名。
func NewCorgi(tb testing.TB) *Corgi {
	tb.Helper()
	c := &Corgi{Server: newServer(tb), key: newKey(tb)}
	c.run(c, func() rudy.Source {
		source := c.newSource(rudy.SourceCorgi, "")
		source.Corgi = &rudy.CorgiConfig{ProjectID: parentProject, Alias: alias}
		return source
	})
	return c
}

// SetCard 改變之後取得的名片。
func (c *Corgi) SetCard(state CardState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.card = state
}

// SetInputContract 設定發布別名的業務契約，nil 表示沒有契約。
// 同真實 Gateway，只在目錄公布，不驗證輸入。
func (c *Corgi) SetInputContract(schema json.RawMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.contract = bytes.Clone(schema)
}

// Pause 暫停發布別名。新送件被拒，名片回 404，已有任務仍可查詢與取消。
// 依訊息識別碼查回仍可使用，但官方 SDK 須呼叫不取名片的 RecoverTask。
func (c *Corgi) Pause() { c.setPaused(true) }

// Resume 恢復發布別名。
func (c *Corgi) Resume() { c.setPaused(false) }

func (c *Corgi) setPaused(paused bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paused = paused
}

// Reply 排定之後各次新任務的結果，用完後採零值。同一訊息識別碼重送時沿用原任務，不使用排定的結果。
func (c *Corgi) Reply(replies ...CorgiReply) {
	c.tb.Helper()
	for _, r := range replies {
		if r.Message != "" || r.Data != nil && !json.Valid(r.Data) {
			c.tb.Fatal("rudytest: Corgi replies need valid JSON data and cannot be messages")
			return
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range replies {
		c.replies = append(c.replies, r.normalized())
	}
}

func (r CorgiReply) normalized() CorgiReply {
	r.TaskReply = r.TaskReply.normalized()
	if r.Data == nil {
		r.Data = marshal(object{"text": r.Text})
	}
	r.Text, r.Data = "", canonical(r.Data)
	return r
}

// canonical 排序物件鍵並去除空白，保留數字原文。raw 須為有效 JSON。
func canonical(raw []byte) []byte {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		panic(err)
	}
	return marshal(value)
}

// ConfirmStop 為已取消的任務加入程序停止證據，released 為 true 時另加入資源釋放證據。
// 任務不存在或尚未取消時測試失敗。
func (c *Corgi) ConfirmStop(taskID string, released bool) {
	c.tb.Helper()
	c.mu.Lock()
	t := findTask(c.tasks, taskID)
	ok := t != nil && t.state == sdk.TaskStateCanceled && t.canceledAt != 0
	if ok {
		t.confirmStop(released)
	}
	c.mu.Unlock()
	if !ok {
		c.tb.Fatalf("rudytest: task %q does not exist or is not canceled", taskID)
	}
}

// TaskIDs 依建立順序回傳任務識別碼，含回應遺失的任務。
func (c *Corgi) TaskIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return taskIDs(c.tasks)
}

// Subprojects 依建立順序回傳子專案，含回應遺失的子專案。
func (c *Corgi) Subprojects() []Subproject {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Subproject
	for _, p := range c.children {
		out = append(out, p.Subproject)
	}
	return out
}

func (c *Corgi) classify(x *exchange) {
	parts := strings.Split(strings.TrimPrefix(x.URL.Path, "/"), "/")
	if x.Method == http.MethodGet && x.URL.Path == "/v1/.well-known/jwks.json" {
		x.op = Keys
		return
	}
	if len(parts) < 4 || parts[0] != "v1" || parts[1] != "projects" {
		return
	}
	x.project = parts[2]
	kind, rest := parts[3], parts[4:]
	if len(rest) > 0 {
		x.target = rest[0]
	}
	switch route := x.Method + " " + kind; {
	case route == "GET agents" && len(rest) == 0:
		x.op = ListAgents
	case route == "GET agents" && len(rest) == 1:
		x.op = GetAgent
	case route == "GET subprojects" && len(rest) == 0:
		x.op = ListSubprojects
	case route == "POST subprojects" && len(rest) == 0:
		x.op = CreateSubproject
	case route == "GET subprojects" && len(rest) == 1:
		x.op = GetSubproject
	case kind == "agents" && len(rest) > 2:
		x.alias = rest[0]
		path := "/" + strings.Join(rest[1:], "/")
		if x.Method == http.MethodGet && path == cardPath {
			x.op = Card
		} else if path, ok := strings.CutPrefix(path, "/http/v1"); ok {
			x.restCall(path)
			if x.Method == http.MethodGet && path == "/tasks" && (x.Header.Get(messageIDHeader) != "" || strings.Contains(x.Header.Get(extensionsHeader), recoveryURI)) {
				x.op = Lookup
			}
		}
	}
}

func (c *Corgi) fail(x *exchange, status int) {
	problem := object{"type": "about:blank", "title": http.StatusText(status), "status": status}
	if status == http.StatusTooManyRequests {
		problem["type"] = "https://corgi.internal/errors/rate-limited"
	}
	x.reply(status, "application/problem+json", marshal(problem))
}

func (c *Corgi) serve(x *exchange) {
	c.mu.Lock()
	allowed := x.project == parentProject || c.findChild(x.project) != nil
	c.mu.Unlock()
	switch {
	case x.op == Keys:
		x.reply(http.StatusOK, "application/json", publicKeys(c.key))
	case x.op == Other:
		c.fail(x, http.StatusNotFound)
	case !allowed:
		c.fail(x, http.StatusForbidden)
	case x.op == ListAgents:
		c.listAgents(x)
	case x.op == GetAgent:
		c.getAgent(x)
	case x.op == ListSubprojects, x.op == GetSubproject, x.op == CreateSubproject:
		if x.project != parentProject {
			c.fail(x, http.StatusForbidden)
			return
		}
		c.subproject(x)
	default:
		c.dataPlane(x)
	}
}
