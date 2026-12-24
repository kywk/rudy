// Package gateway_test 是 RU-20 的真實 Corgi Gateway 驗收（A22）。
// 受測行為只經 Rudy 公開介面。建立測試資料用 Gateway 管理 API，合成 Agent 走 Outbound 長輪詢。
// 沒有 run.sh 提供的環境變數時全部略過。只用合成資料。
package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
)

const (
	workspace = "ru20"
	usageURI  = "https://corgi.internal/ext/usage/v1"
	// contract 是 contract 別名的業務契約。
	contract = `{"type":"object","required":["mode","ticket"],"properties":{"mode":{"type":"string"},"ticket":{"type":"string"}},"additionalProperties":false}`
)

var (
	shared   *world
	setupErr error
	once     sync.Once
)

func TestMain(m *testing.M) {
	code := m.Run()
	if shared != nil {
		shared.close()
	}
	os.Exit(code)
}

// world 是整包案例共用的 Gateway 資料。
type world struct {
	gateway string // 公開網址，指向前端代理。
	proxy   *proxy
	author  *console
	second  *console

	main, other   string // 正式專案識別碼。
	key, otherKey string
	revocable     string
	revokeKey     func() error
	agents        map[string]*node // 以別名為鍵。
	pg            string
	stop          context.CancelFunc
	background    sync.WaitGroup
	server        *http.Server
}

func setup(t *testing.T) *world {
	t.Helper()
	if os.Getenv("RUDY_GATEWAY_PUBLIC") == "" {
		t.Skip("未提供 RUDY_GATEWAY_PUBLIC，請用 tests/gateway/run.sh")
	}
	once.Do(func() { shared, setupErr = build() })
	if setupErr != nil {
		t.Fatalf("受阻：建立 Gateway 資料失敗：%v", setupErr)
	}
	return shared
}

func build() (w *world, err error) {
	public := os.Getenv("RUDY_GATEWAY_PUBLIC")
	ctx, stop := context.WithCancel(context.Background())
	w = &world{gateway: "http://" + public, stop: stop, agents: map[string]*node{}, pg: os.Getenv("RUDY_GATEWAY_PG_CONTAINER")}
	ln, err := net.Listen("tcp", public)
	if err != nil {
		return w, err
	}
	w.proxy = newProxy(os.Getenv("RUDY_GATEWAY_LISTEN"))
	w.server = &http.Server{Handler: w.proxy, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = w.server.Serve(ln) }()

	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	token := os.Getenv("RUDY_GATEWAY_ADMIN_TOKEN")
	w.author = login(w.gateway, token)
	w.author.call("POST", "/v1/admin/users", obj{"id": "reviewer", "login": "reviewer"}, 201)
	ws := "/v1/admin/workspaces/" + workspace
	w.author.call("PUT", ws+"/members/reviewer", obj{"role": "workspace admin"}, 200)
	w.second = login("http://"+os.Getenv("RUDY_GATEWAY_REVIEWER"), token)

	w.main = w.author.call("POST", ws+"/projects", obj{"name": "RU20 main"}, 201)["id"].(string)
	w.other = w.author.call("POST", ws+"/projects", obj{"name": "RU20 other"}, 201)["id"].(string)

	for _, alias := range []string{"worker", "contract", "pausable", "retired"} {
		card := obj{"name": "synthetic-" + alias, "version": "1", "capabilities": obj{"extensions": []any{obj{
			"uri":    "https://corgi.internal/ext/agent-runtime/v1",
			"params": obj{"role": "worker", "maxSlots": 64, "availableSlots": 64}}}}}
		if alias == "contract" {
			card["businessContractSchema"] = json.RawMessage(contract)
		}
		w.addAgent(ctx, alias, card, true)
	}
	w.addAgent(ctx, "draft", nil, false)

	w.key, _ = w.issueKey("ac_ru20", w.main, true)
	w.otherKey, _ = w.issueKey("ac_ru20other", w.other, false)
	var revoke func() error
	w.revocable, revoke = w.issueKey("ac_ru20revoke", w.main, false)
	w.revokeKey = revoke
	return w, nil
}

func (w *world) close() {
	w.stop()
	w.background.Wait()
	_ = w.server.Close()
}

func (w *world) projects() string {
	return "/v1/admin/workspaces/" + workspace + "/projects/" + w.main
}

func (w *world) addAgent(ctx context.Context, alias string, card obj, publish bool) {
	made := w.author.call("POST", w.projects()+"/upstream-agents", obj{"alias": alias, "name": alias, "connectionMode": "outbound", "role": "worker"}, 201)
	n := &node{id: made["id"].(string), alias: alias, base: "http://" + os.Getenv("RUDY_GATEWAY_LISTEN"), jobs: map[string]*job{}, changed: make(chan struct{})}
	w.agents[alias] = n
	if !publish {
		return
	}
	n.token = w.author.call("POST", w.projects()+"/upstream-agents/"+n.id+"/credentials", obj{}, 201)["token"].(string)
	if _, err := n.send("register", "register", card); err != nil {
		panic(fmt.Sprintf("註冊 %s：%v", alias, err))
	}
	w.background.Add(2)
	go func() { defer w.background.Done(); n.poll(ctx) }()
	go func() { defer w.background.Done(); n.heartbeat(ctx) }()
	// 註冊只更新 Agent 的名片。管理端再編輯一次，發布版本才帶入名片與業務契約。
	w.update(n, obj{"name": alias + "-published"})
	n.revision = w.author.call("GET", w.projects()+"/upstream-agents/"+n.id, nil, 200)["revision"]
	w.review(n, "publish")
}

// update 編輯 Agent。enabled 為 false 時發布別名立即暫停。
func (w *world) update(n *node, change obj) {
	change["expectedRevision"] = w.author.call("GET", w.projects()+"/upstream-agents/"+n.id, nil, 200)["revision"]
	w.author.call("PUT", w.projects()+"/upstream-agents/"+n.id, change, 200)
}

// review 由 author 提出、reviewer 核准。
func (w *world) review(n *node, action string) {
	made := w.author.call("POST", w.projects()+"/reviews", obj{"targetType": "upstreamAgent", "targetId": n.id, "revision": n.revision, "action": action, "reason": "RU-20"}, 201)
	w.second.call("POST", w.projects()+"/reviews/"+made["reviewId"].(string)+"/approve", obj{"reason": "RU-20"}, 200)
}

// issueKey 回傳金鑰與撤銷函式。
// targets 空清單代表專案內全部別名。
func (w *world) issueKey(client, project string, create bool, targets ...string) (string, func() error) {
	targets = append([]string{}, targets...)
	ws := "/v1/admin/workspaces/" + workspace
	revision := func() any { return w.author.call("GET", ws+"/access-clients", nil, 200)["revision"] }
	grants := []any{obj{"projectId": project, "enabled": true, "actions": []string{"discover", "invoke", "read", "resume", "cancel"}, "targets": targets, "createSubproject": create}}
	w.author.call("PUT", ws+"/access-clients/"+client, obj{"name": client, "enabled": true, "grants": grants, "revision": revision()}, 200)
	issued := w.author.call("POST", ws+"/api-keys", obj{
		"accessClient": client, "name": client, "owner": "author", "owningTeam": "ru20", "environment": "non_prod", "revision": w.keyRevision(),
		"grants": grants,
	}, 201)
	return issued["token"].(string), func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("%v", r)
			}
		}()
		lineage := issued["key"].(map[string]any)["lineageId"].(string)
		w.author.call("POST", ws+"/api-keys/"+lineage+"/revoke", obj{"revision": w.keyRevision(), "reason": "RU-20"}, 200)
		return nil
	}
}

// keyRevision 是工作區金鑰清單的版本，核發與撤銷都要帶。
func (w *world) keyRevision() any {
	return w.author.call("GET", "/v1/admin/workspaces/"+workspace+"/api-keys", nil, 200)["revision"]
}

// --- 管理 API ---

type obj = map[string]any

type console struct {
	base, csrf string
	cookie     *http.Cookie
}

func login(base, token string) *console {
	c := &console{base: base}
	res, body := c.do("POST", "/v1/admin/session", obj{"adminToken": token})
	if res.StatusCode != 200 || len(res.Cookies()) == 0 {
		panic(fmt.Sprintf("管理登入 %d %s", res.StatusCode, body))
	}
	c.cookie = res.Cookies()[0]
	c.csrf = res.Header.Get("X-CSRF-Token")
	return c
}

func (c *console) do(method, path string, in any) (*http.Response, []byte) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			panic(err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		panic(err)
	}
	req.Header.Set("Origin", c.base)
	req.Header.Set("Content-Type", "application/json")
	if c.cookie != nil {
		req.AddCookie(c.cookie)
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		panic(err)
	}
	return res, data
}

func (c *console) call(method, path string, in any, want int) map[string]any {
	res, data := c.do(method, path, in)
	if res.StatusCode != want {
		panic(fmt.Sprintf("%s %s：%d（預期 %d）%s", method, path, res.StatusCode, want, data))
	}
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return out
}

var httpClient = &http.Client{Timeout: 45 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

// --- 前端代理 ---

// proxy 轉送到真實 Gateway，可在 Gateway 處理完成後丟棄回覆，模擬回應遺失。
type proxy struct {
	forward *httputil.ReverseProxy
	mu      sync.Mutex
	seen    []string
	drop    func(method, path string) bool
}

type dropKey struct{}

var errDropped = errors.New("dropped by proxy")

func newProxy(listen string) *proxy {
	p := &proxy{}
	p.forward = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: listen})
			r.Out.Host = r.In.Host
		},
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ModifyResponse: func(res *http.Response) error {
			if res.Request.Context().Value(dropKey{}) != nil {
				return errDropped
			}
			return nil
		},
		ErrorHandler: func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) },
	}
	return p
}

func (p *proxy) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.seen = append(p.seen, r.Method+" "+r.URL.Path)
	dropped := p.drop != nil && p.drop(r.Method, r.URL.Path)
	p.mu.Unlock()
	if dropped {
		r = r.WithContext(context.WithValue(r.Context(), dropKey{}, true))
	}
	p.forward.ServeHTTP(rw, r)
}

// dropOnce 丟棄下一個路徑以 suffix 結尾的 POST 回覆。回傳值回報是否真的丟棄。
func (p *proxy) dropOnce(suffix string) func() bool {
	done := false
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drop = func(method, path string) bool {
		if done || method != "POST" || !strings.HasSuffix(path, suffix) {
			return false
		}
		done = true
		return true
	}
	return func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.drop = nil
		return done
	}
}

// posts 計算自 from 以來路徑以 suffix 結尾的 POST 次數。
func (p *proxy) posts(from int, suffix string) (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, line := range p.seen[from:] {
		if strings.HasPrefix(line, "POST ") && strings.HasSuffix(line, suffix) {
			n++
		}
	}
	return n
}

func (p *proxy) mark() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seen)
}

// --- 合成 Agent（Outbound 長輪詢） ---

type assignment struct {
	ProjectID string          `json:"projectId"`
	AgentID   string          `json:"agentId"`
	Operation string          `json:"operation"`
	TaskID    string          `json:"taskId"`
	AttemptID string          `json:"attemptId"`
	Input     json.RawMessage `json:"input"`
}

type job struct {
	claim  assignment
	claims int
	cancel *assignment
}

type node struct {
	id, alias, base, token string
	revision               any // 已發布的版本。

	mu      sync.Mutex
	jobs    map[string]*job
	changed chan struct{}
	faults  []string
}

type frame struct {
	FrameType     string          `json:"frameType"`
	CorrelationID string          `json:"correlationId,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

func (n *node) post(ctx context.Context, path string, in any) (int, []byte, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", n.base+"/v1/upstream/outbound/"+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+n.token)
	res, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	return res.StatusCode, data, err
}

func (n *node) send(kind, correlation string, payload any) (frame, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return frame{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	status, data, err := n.post(ctx, "send", frame{kind, correlation, raw})
	if err != nil {
		return frame{}, err
	}
	var out frame
	if status != 202 || json.Unmarshal(data, &out) != nil {
		return out, fmt.Errorf("%s 回覆 %d %s", kind, status, data)
	}
	return out, nil
}

func (n *node) heartbeat(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if _, err := n.send("heartbeat", "heartbeat", obj{}); err != nil && ctx.Err() == nil {
				n.fault("heartbeat: " + err.Error())
			}
		}
	}
}

func (n *node) fault(s string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.faults = append(n.faults, s)
}

func (n *node) update() {
	close(n.changed)
	n.changed = make(chan struct{})
}

func (n *node) poll(ctx context.Context) {
	for ctx.Err() == nil {
		status, data, err := n.post(ctx, "poll", nil)
		var f frame
		var a assignment
		switch {
		case ctx.Err() != nil:
			return
		case err != nil || status != 200 && status != 204:
			n.fault(fmt.Sprintf("poll: %d %v %s", status, err, data))
			time.Sleep(200 * time.Millisecond)
			continue
		case status == 204:
			continue
		case json.Unmarshal(data, &f) != nil || f.FrameType != "a2a.request" || json.Unmarshal(f.Payload, &a) != nil:
			continue
		}
		n.mu.Lock()
		j := n.jobs[a.TaskID]
		if j == nil {
			j = &job{}
			n.jobs[a.TaskID] = j
		}
		if a.Operation == "cancel" {
			j.cancel = &a
		} else {
			j.claim, j.claims = a, j.claims+1
		}
		n.update()
		n.mu.Unlock()
		if a.Operation != "cancel" {
			go n.work(a)
		}
	}
}

// work 依輸入的 mode 處理領到的工作。hold 由案例自行結束。
func (n *node) work(a assignment) {
	var in struct{ Mode string }
	_ = json.Unmarshal(a.Input, &in)
	var err error
	switch in.Mode {
	case "hold":
		err = n.event(a, "working", nil, nil)
	case "fail":
		err = n.event(a, "failed", nil, nil)
	case "input":
		err = n.event(a, "input-required", nil, nil)
	case "nousage":
		err = n.event(a, "completed", json.RawMessage(`{"ok":true}`), nil)
	case "zero":
		err = n.event(a, "completed", json.RawMessage(`{"ok":true}`), obj{"modelProfile": "synthetic", "inputTokens": 0, "estimatedCost": "0.0125", "currency": "USD"})
	default:
		err = n.complete(a)
	}
	if err != nil {
		n.fault("work: " + err.Error())
	}
}

// output 含超出 float64 精度的整數與尾端零，用來核對原始位元組。
const output = `{"ok":true,"big":12345678901234567890,"amount":1.50,"text":"合成成果"}`

func (n *node) complete(a assignment) error {
	return n.event(a, "completed", json.RawMessage(output), obj{"modelProfile": "synthetic", "inputTokens": 1250, "outputTokens": 320, "estimatedCost": "0.0125", "currency": "USD"})
}

func (n *node) event(a assignment, state string, out json.RawMessage, usage obj) error {
	ev := obj{"taskId": a.TaskID, "attemptId": a.AttemptID, "status": obj{"state": state}}
	if out != nil {
		ev["output"] = out
	}
	if usage != nil {
		ev["metadata"] = obj{usageURI: usage}
	}
	reply, err := n.send("a2a.event", a.AttemptID, ev)
	if err == nil && reply.FrameType != "ack" {
		err = fmt.Errorf("event 回覆 %s %s", reply.FrameType, reply.Payload)
	}
	return err
}

// stopped 回報停止證據。released 為零時只回報程序停止。
func (n *node) stopped(a assignment, stopped, released int64) error {
	report := obj{"projectId": a.ProjectID, "taskId": a.TaskID, "attemptId": a.AttemptID, "stoppedAtMs": stopped}
	if released != 0 {
		report["releasedAtMs"] = released
	}
	reply, err := n.send("execution.stop", a.AttemptID, report)
	if err == nil && reply.FrameType != "ack" {
		err = fmt.Errorf("stop 回覆 %s %s", reply.FrameType, reply.Payload)
	}
	return err
}

func (n *node) await(t *testing.T, taskID string, ready func(job) bool) job {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		n.mu.Lock()
		j, changed, faults := n.jobs[taskID], n.changed, strings.Join(n.faults, "; ")
		var copied job
		if j != nil {
			copied = *j
		}
		n.mu.Unlock()
		if j != nil && ready(copied) {
			return copied
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("合成 Agent %s 沒有收到任務 %s 的通知（%s）", n.alias, taskID, faults)
		}
	}
}

func claimed(j job) bool   { return j.claims > 0 }
func cancelled(j job) bool { return j.cancel != nil }

func (n *node) claims(taskID string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	if j := n.jobs[taskID]; j != nil {
		return j.claims
	}
	return 0
}

// --- Gateway 端事實 ---

// count 直接查 Gateway 資料庫，只用來核對任務與子專案筆數。
func (w *world) count(t *testing.T, table, where string) int {
	t.Helper()
	sql := "SELECT count(*) FROM " + table
	if where != "" {
		sql += " WHERE " + where
	}
	out, err := exec.Command("docker", "exec", w.pg, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-tAc", sql).Output()
	if err != nil {
		t.Fatalf("查詢 %s：%v", table, err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *world) tasks(t *testing.T) int { t.Helper(); return w.count(t, "scheduler_tasks", "") }

// --- Rudy 端 ---

func (w *world) source(alias, project, key string) rudy.Source {
	return rudy.Source{
		ID: "ru20-" + alias, Version: "1", Kind: rudy.SourceCorgi, Endpoint: w.gateway, CredentialRef: "key",
		Corgi:   &rudy.CorgiConfig{ProjectID: project, Alias: alias},
		Network: rudy.NetworkPolicy{Allowlist: []string{"127.0.0.1"}, PrivateHTTPEndpoints: []string{w.gateway}, MaxResponseBytes: 2 << 20},
		Runtime: rudy.Runtime{Credentials: rudy.MemoryResolver{"key": key}},
	}
}

func (w *world) client(t *testing.T, alias string) *corgi.Client {
	t.Helper()
	return newClient(t, w.source(alias, w.main, w.key))
}

func newClient(t *testing.T, source rudy.Source) *corgi.Client {
	t.Helper()
	c, err := corgi.New(source)
	if err != nil {
		t.Fatalf("corgi.New：%v", err)
	}
	return c
}

var sequence struct {
	sync.Mutex
	n int
}

func request(mode string) rudy.Request {
	sequence.Lock()
	sequence.n++
	id := fmt.Sprintf("ru20-%d-%d", os.Getpid(), sequence.n)
	sequence.Unlock()
	return rudy.Request{RequestID: "req-" + id, MessageID: "msg-" + id, Input: rudy.Input{JSON: json.RawMessage(`{"mode":"` + mode + `"}`)}}
}

func testContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// send 送件並核對 Gateway 恰好多一筆任務。
func (w *world) send(t *testing.T, c *corgi.Client, req rudy.Request) rudy.Result {
	t.Helper()
	before := w.tasks(t)
	result, err := c.Send(testContext(t), req)
	if err != nil || result.Task == nil || result.TaskID == "" {
		t.Fatalf("Send：%s %v%s", result.Status, err, detail(err))
	}
	if got := w.tasks(t) - before; got != 1 {
		t.Errorf("Gateway 任務增加 %d 筆，應為 1", got)
	}
	return result
}

func detail(err error) string {
	var e *rudy.Error
	if !errors.As(err, &e) {
		return ""
	}
	return fmt.Sprintf("（HTTP %d，代碼 %q，原因 %q）", e.HTTPStatus, e.SourceCode, e.Reason)
}

func completed(t *testing.T, result rudy.Result, err error) {
	t.Helper()
	if err != nil || result.Status != rudy.StatusCompleted {
		t.Fatalf("結果 %s %v%s", result.Status, err, detail(err))
	}
}

func verified(t *testing.T, result rudy.Result) {
	t.Helper()
	if result.Verification.Status != rudy.Verified || result.Verification.Receipt.Status != rudy.Verified || len(result.Receipt) == 0 {
		t.Errorf("回條未通過：%+v，回條 %d 位元組", result.Verification, len(result.Receipt))
	}
}
