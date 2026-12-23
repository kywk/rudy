// Package agent_test 是 RU-10、RU-11 的黑箱驗收，只依公開介面與 docs/tracking/p3.md 的行為約定。
// 全部使用合成資料、合成金鑰與本機 httptest 伺服器。
package agent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
)

const (
	secretKey    = "synthetic-credential-5c1d84"
	secretPrompt = "合成業務指示-甲案"
	secretInput  = "合成業務輸入-乙案"
	secretReply  = "合成業務回覆-丙案"
	secretEcho   = "合成來源錯誤全文-丁案"

	credRef    = "synthetic-ref"
	cardKeyRef = "synthetic-card-key"
	wellKnown  = "/.well-known/agent-card.json"
	basePath   = "/deploy/a2a"
	taskID     = "task-synthetic-1"
)

// quiet 吞掉刻意斷線時的伺服器訊息。
var quiet = log.New(io.Discard, "", 0)

// ---- 繫結 ----

type binding struct {
	name     string
	protocol rudy.Protocol
	card     string // 名片中的 protocolBinding。
}

var (
	httpJSON = binding{"http_json", rudy.A2AHTTPJSON, "HTTP+JSON"}
	jsonRPC  = binding{"json_rpc", rudy.A2AJSONRPC, "JSONRPC"}
	bindings = []binding{httpJSON, jsonRPC}
)

// each 對兩種繫結各跑一次子測試並平行執行。
func each(t *testing.T, run func(t *testing.T, b binding)) {
	t.Helper()
	for _, b := range bindings {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			run(t, b)
		})
	}
}

// ---- 合成伺服器 ----

type opKind string

const (
	opCard   opKind = "card"
	opSend   opKind = "send"
	opGet    opKind = "get"
	opCancel opKind = "cancel"
	opOther  opKind = "other"

	opStream    opKind = "stream"
	opSubscribe opKind = "subscribe"
)

// call 是一次收到的請求。handler 由請求內容判斷繫結，回覆方法依繫結包裝。
type call struct {
	op           opKind
	n            int // 同一種操作的第幾次，從 1 起算。
	rpc          bool
	method, path string
	escaped      string // 未解碼的路徑。
	query        string
	header       http.Header
	body         []byte
	params       []byte // HTTP+JSON 為本文，JSON-RPC 為 params。
	rpcID        json.RawMessage
	tenant       string
	taskID       string
	at           time.Time

	w http.ResponseWriter
	r *http.Request
	f *fake
}

type handler func(c *call)

type fake struct {
	server  *httptest.Server
	b       binding
	conns   atomic.Int32
	release chan struct{}

	mu       sync.Mutex
	calls    []*call
	cardPath string
	cardRaw  []byte
	card     handler // nil 表示回 cardRaw。
	op       handler // nil 表示預設成功回覆。
}

func newFake(t *testing.T, b binding) *fake { return startFake(t, b, false) }

func startFake(t *testing.T, b binding, secure bool) *fake {
	t.Helper()
	f := &fake{b: b, release: make(chan struct{}), cardPath: wellKnown}
	f.server = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.server.Config.ConnState = f.count
	f.server.Config.ErrorLog = quiet
	if secure {
		f.server.StartTLS()
	} else {
		f.server.Start()
	}
	t.Cleanup(f.server.Close)
	t.Cleanup(func() { close(f.release) }) // Cleanup 後進先出，先放行再關閉。
	f.setCard(marshal(f.cardDoc()))
	return f
}

func (f *fake) count(_ net.Conn, state http.ConnState) {
	if state == http.StateNew {
		f.conns.Add(1)
	}
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/sentinel" {
		return
	}
	body, _ := io.ReadAll(r.Body)
	c := &call{op: opOther, method: r.Method, path: r.URL.Path, escaped: r.URL.EscapedPath(), query: r.URL.RawQuery,
		header: r.Header.Clone(), body: body, at: time.Now(), w: w, r: r, f: f}
	f.mu.Lock()
	c.classify(f.cardPath)
	c.n = 1
	for _, old := range f.calls {
		if old.op == c.op {
			c.n++
		}
	}
	f.calls = append(f.calls, c)
	card, raw, op := f.card, f.cardRaw, f.op
	f.mu.Unlock()
	switch {
	case c.op == opCard && card != nil:
		card(c)
	case c.op == opCard:
		writeJSON(w, 200, raw)
	case c.op == opOther:
		writeJSON(w, 404, []byte(`{}`))
	case op != nil:
		op(c)
	default:
		c.succeed()
	}
}

// classify 只認得契約用到的路徑與方法，其他一律記為 other。
func (c *call) classify(cardPath string) {
	if c.path == cardPath && c.method == http.MethodGet {
		c.op = opCard
		return
	}
	if c.path == basePath && c.method == http.MethodPost {
		var envelope struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if json.Unmarshal(c.body, &envelope) != nil || envelope.JSONRPC != "2.0" || len(envelope.ID) == 0 {
			return
		}
		c.rpc, c.rpcID, c.params = true, envelope.ID, envelope.Params
		var params struct {
			ID     string `json:"id"`
			Tenant string `json:"tenant"`
		}
		_ = json.Unmarshal(envelope.Params, &params)
		c.tenant = params.Tenant
		switch envelope.Method {
		case "SendMessage":
			c.op = opSend
		case "GetTask":
			c.op, c.taskID = opGet, params.ID
		case "CancelTask":
			c.op, c.taskID = opCancel, params.ID
		case "SendStreamingMessage":
			c.op = opStream
		case "SubscribeToTask":
			c.op, c.taskID = opSubscribe, params.ID
		}
		return
	}
	rest, ok := strings.CutPrefix(c.escaped, basePath+"/")
	if !ok {
		return
	}
	c.params = c.body
	// 以未解碼的路徑分段，任務識別碼內的斜線不得變成另一段。
	segments := strings.Split(rest, "/")
	for i, segment := range segments {
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return
		}
		segments[i] = decoded
	}
	last := len(segments) - 1
	switch {
	case segments[last] == "message:stream" && c.method == http.MethodPost && last <= 1:
		c.op = opStream
		if last == 1 {
			c.tenant = segments[0]
		}
	case segments[last] == "message:send" && c.method == http.MethodPost && last <= 1:
		c.op = opSend
		if last == 1 {
			c.tenant = segments[0]
		}
	case last >= 1 && last <= 2 && segments[last-1] == "tasks":
		if last == 2 {
			c.tenant = segments[0]
		}
		if id, ok := strings.CutSuffix(segments[last], ":subscribe"); ok && (c.method == http.MethodPost || c.method == http.MethodGet) {
			c.op, c.taskID = opSubscribe, id
		} else if id, cancel := strings.CutSuffix(segments[last], ":cancel"); cancel && c.method == http.MethodPost {
			c.op, c.taskID = opCancel, id
		} else if c.method == http.MethodGet {
			c.op, c.taskID = opGet, segments[last]
		}
	}
}

// succeed 是預設的成功回覆。
func (c *call) succeed() {
	switch c.op {
	case opSend:
		c.ok(`{"task":` + taskJSON(taskID, "TASK_STATE_WORKING") + `}`)
	case opGet:
		c.ok(taskJSON(c.taskID, "TASK_STATE_COMPLETED"))
	case opCancel:
		c.ok(taskJSON(c.taskID, "TASK_STATE_CANCELED"))
	}
}

// ok 回覆成功結果。payload 逐位元組嵌入，用來核對成果原文。
func (c *call) ok(payload string) {
	if c.rpc {
		payload = `{"jsonrpc":"2.0","id":` + string(c.rpcID) + `,"result":` + payload + `}`
	}
	writeJSON(c.w, 200, []byte(payload))
}

// rpcError 以 JSON-RPC 錯誤物件回覆，reason 非空時附 ErrorInfo。
func (c *call) rpcError(status, code int, reason string) {
	e := map[string]any{"code": code, "message": secretEcho}
	if reason != "" {
		e["data"] = []any{errorInfo(reason)}
	}
	writeJSON(c.w, status, marshal(map[string]any{"jsonrpc": "2.0", "id": c.rpcID, "error": e}))
}

// restError 以 google.rpc.Status 格式回覆。
func (c *call) restError(status int, reason string) {
	e := map[string]any{"code": status, "status": "SYNTHETIC", "message": secretEcho}
	if reason != "" {
		e["details"] = []any{errorInfo(reason)}
	}
	writeJSON(c.w, status, marshal(map[string]any{"error": e}))
}

func errorInfo(reason string) map[string]any {
	return map[string]any{
		"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason,
		"domain": "a2a-protocol.org", "metadata": map[string]any{"note": secretEcho},
	}
}

// named 依繫結回覆一個 A2A 具名錯誤。
func (c *call) named(e namedError) {
	if c.rpc {
		c.rpcError(200, e.code, e.reason)
		return
	}
	c.restError(e.status, e.reason)
}

// plain 回覆沒有 A2A 原因代碼的 HTTP 錯誤。
func (c *call) plain(status int) {
	c.w.Header().Set("Content-Type", "text/plain")
	c.w.WriteHeader(status)
	io.WriteString(c.w, secretEcho)
}

// hang 讓處理器停住，直到用戶端斷線或測試結束。
func (c *call) hang() {
	select {
	case <-c.r.Context().Done():
	case <-c.f.release:
	}
}

// drop 在收完請求後不回覆就斷線。
func (c *call) drop() {
	conn, _, err := c.w.(http.Hijacker).Hijack()
	if err == nil {
		conn.Close()
	}
}

// truncate 宣告較長的本文後提早斷線。
func (c *call) truncate(prefix string) {
	conn, buffered, err := c.w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 4096\r\n\r\n" + prefix)
	buffered.Flush()
}

func (f *fake) endpoint() string { return f.server.URL + basePath }

func (f *fake) cardURL() string { return f.server.URL + f.cardPath }

func (f *fake) setCard(raw []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cardRaw = raw
}

func (f *fake) onCard(h handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.card = h
}

func (f *fake) on(h handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.op = h
}

func (f *fake) ops(kinds ...opKind) []*call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*call
	for _, c := range f.calls {
		if len(kinds) == 0 || slices.Contains(kinds, c.op) {
			out = append(out, c)
		}
	}
	return out
}

// assertCounts 核對名片與各操作的實收次數。other 一律不得出現。
func (f *fake) assertCounts(t *testing.T, cards, sends, gets, cancels int) {
	t.Helper()
	got := map[opKind]int{}
	for _, c := range f.ops() {
		got[c.op]++
	}
	for op, want := range map[opKind]int{opCard: cards, opSend: sends, opGet: gets, opCancel: cancels, opStream: 0, opSubscribe: 0, opOther: 0} {
		if got[op] != want {
			t.Errorf("%s 請求 %d 次，預期 %d 次", op, got[op], want)
		}
	}
}

// assertStreamCounts 核對名片、串流送件與訂閱次數，其他操作一律不得出現。
func (f *fake) assertStreamCounts(t *testing.T, cards, streams, subscribes int) {
	t.Helper()
	got := map[opKind]int{}
	for _, c := range f.ops() {
		got[c.op]++
	}
	want := map[opKind]int{opCard: cards, opStream: streams, opSubscribe: subscribes, opSend: 0, opGet: 0, opCancel: 0, opOther: 0}
	for op, n := range want {
		if got[op] != n {
			t.Errorf("%s 請求 %d 次，預期 %d 次", op, got[op], n)
		}
	}
}

func (f *fake) last(t *testing.T, op opKind) *call {
	t.Helper()
	calls := f.ops(op)
	if len(calls) == 0 {
		t.Fatalf("伺服器沒有收到 %s 請求", op)
	}
	return calls[len(calls)-1]
}

// assertNoConnections 先送一個自己的哨兵請求。伺服器依序接受連線，
// 哨兵完成後，較早的連線必定已計數，總數應只有哨兵這一條。
func (f *fake) assertNoConnections(t *testing.T) {
	t.Helper()
	transport := &http.Transport{DisableKeepAlives: true}
	if f.server.TLS != nil {
		transport = f.server.Client().Transport.(*http.Transport).Clone()
		transport.DisableKeepAlives = true
	}
	resp, err := (&http.Client{Transport: transport}).Get(f.server.URL + "/sentinel")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := f.conns.Load(); got != 1 {
		t.Errorf("預期零連線，實際多了 %d 條", got-1)
	}
}

func writeJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(body)
}

// ---- 名片 ----

func iface(url, protocolBinding string) map[string]any {
	return map[string]any{"url": url, "protocolBinding": protocolBinding, "protocolVersion": "1.0"}
}

func (f *fake) cardDoc() map[string]any {
	return map[string]any{
		"name": "synthetic-agent", "version": "7.1.0", "description": "合成外部 Agent",
		"supportedInterfaces": []any{iface(f.endpoint(), f.b.card)},
		"capabilities":        map[string]any{"streaming": false},
		"defaultInputModes":   []any{"text/plain", "application/json"},
		"defaultOutputModes":  []any{"text/plain", "application/json"},
		"skills": []any{map[string]any{
			"id": "synthetic-skill", "name": "合成技能", "description": "合成", "tags": []any{"synthetic"},
		}},
	}
}

// editCard 以 edit 修改預設名片後提供，回傳實際送出的位元組。
func (f *fake) editCard(edit func(doc map[string]any)) []byte {
	doc := f.cardDoc()
	edit(doc)
	raw := marshal(doc)
	f.setCard(raw)
	return raw
}

// ---- 來源與用戶端 ----

type resolver struct {
	mu     sync.Mutex
	calls  map[string]int
	values map[string]string
	fail   map[string]error
}

func newResolver() *resolver {
	return &resolver{calls: map[string]int{}, values: map[string]string{credRef: secretKey}, fail: map[string]error{}}
}

func (r *resolver) Resolve(_ context.Context, ref string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[ref]++
	if err := r.fail[ref]; err != nil {
		return "", err
	}
	return r.values[ref], nil
}

func (r *resolver) set(ref, value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[ref] = value
}

func (r *resolver) revoke(ref string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail[ref] = errors.New(secretEcho)
}

func (r *resolver) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, v := range r.calls {
		n += v
	}
	return n
}

func (f *fake) source() rudy.Source {
	return rudy.Source{
		ID: "synthetic-agent-source", Version: "3", Kind: rudy.SourceAgent,
		Endpoint: f.endpoint(), Protocol: f.b.protocol, CredentialRef: credRef,
		Network: rudy.NetworkPolicy{
			Allowlist:            []string{"127.0.0.1"},
			PrivateHTTPEndpoints: []string{f.endpoint(), f.cardURL()},
		},
		Runtime: rudy.Runtime{Credentials: newResolver()},
	}
}

func creds(s rudy.Source) *resolver { return s.Runtime.Credentials.(*resolver) }

func newClient(t *testing.T, source rudy.Source) *agent.Client {
	t.Helper()
	c, err := agent.New(source)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c == nil {
		t.Fatal("New 回傳 nil 用戶端")
	}
	return c
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func newRequest() rudy.Request {
	return rudy.Request{
		RequestID: "req-synthetic-1", MessageID: "msg-synthetic-1",
		Instruction: secretPrompt, Input: rudy.Input{Text: secretInput},
	}
}

// ---- 回覆內容 ----

func taskJSON(id, state string) string {
	return `{"id":"` + id + `","contextId":"ctx-synthetic","status":{"state":"` + state + `"}}`
}

// ---- 序列化 ----

func marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func unmarshal(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("不是預期的 JSON: %v\n%s", err, raw)
	}
}

// ---- 斷言 ----

// assertKinds 要求 err 恰好符合列出的分類，不多不少。
func assertKinds(t *testing.T, err error, want ...rudy.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Errorf("預期分類 %v，實際沒有錯誤", want)
		return
	}
	for k := rudy.InvalidConfig; k <= rudy.UnknownOutcome; k++ {
		if got, expected := errors.Is(err, k), slices.Contains(want, k); got != expected {
			t.Errorf("errors.Is(err, %v) = %v，預期 %v（err=%v）", k, got, expected, err)
		}
	}
}

func assertStatus(t *testing.T, got, want rudy.Status) {
	t.Helper()
	if got != want {
		t.Errorf("Status = %q，預期 %q", got, want)
	}
}

func sourceError(t *testing.T, err error) *rudy.Error {
	t.Helper()
	var detail *rudy.Error
	if !errors.As(err, &detail) {
		t.Fatalf("errors.As 取不到 *rudy.Error: %v", err)
	}
	return detail
}

// assertNoLeak 走訪整條錯誤鏈，任何一層都不得帶出合成金鑰、業務文字或來源原文。
func assertNoLeak(t *testing.T, err error, extra ...string) {
	t.Helper()
	secrets := append([]string{secretKey, secretPrompt, secretInput, secretReply, secretEcho}, extra...)
	var walk func(error)
	walk = func(err error) {
		if err == nil {
			return
		}
		texts := []string{err.Error()}
		if d, ok := err.(*rudy.Error); ok {
			texts = append(texts, d.Reason, d.SourceCode, d.TraceID)
		}
		for _, text := range texts {
			for _, secret := range secrets {
				if strings.Contains(text, secret) {
					t.Errorf("錯誤字串帶出敏感內容 %q（型別 %T）", secret, err)
				}
			}
		}
		switch wrapped := err.(type) {
		case interface{ Unwrap() error }:
			walk(wrapped.Unwrap())
		case interface{ Unwrap() []error }:
			for _, child := range wrapped.Unwrap() {
				walk(child)
			}
		}
	}
	walk(err)
}

// assertNoStop 停止證據一項都不得填入。
func assertNoStop(t *testing.T, stop rudy.StopEvidence) {
	t.Helper()
	if stop.CancelAccepted != nil || stop.ProcessStopped != nil || stop.ResourcesReleased != nil {
		t.Errorf("停止證據應全部未知，實際 %s", marshal(stop))
	}
}

// assertUnverified 外部 Agent 成果的用量一律未知，驗證一律 unverified。
func assertUnverified(t *testing.T, res rudy.Result) {
	t.Helper()
	v := res.Verification
	for name, got := range map[string]rudy.VerificationStatus{"Status": v.Status, "Schema": v.Schema.Status, "Receipt": v.Receipt.Status} {
		if got != rudy.Unverified {
			t.Errorf("Verification.%s = %q，預期 unverified", name, got)
		}
	}
	u := res.Usage
	for name, m := range map[string]rudy.Measurement[int64]{"Input": u.InputTokens, "Output": u.OutputTokens, "Total": u.TotalTokens} {
		if m.Value != nil || m.Source != "" && m.Source != rudy.Unknown {
			t.Errorf("Usage.%sTokens 應為未知", name)
		}
	}
	if u.Cost.Value != nil || u.Cost.Source != "" && u.Cost.Source != rudy.Unknown {
		t.Error("Usage.Cost 應為未知")
	}
	if len(res.Receipt) != 0 {
		t.Error("直連 Agent 本階段沒有回條")
	}
}

// wantRecord 是受理、拒絕或不明時應固定下來的紀錄。
func wantRecord(source rudy.Source, req rudy.Request, id, tenant string, protocol rudy.Protocol, status rudy.Status) rudy.TaskRecord {
	return rudy.TaskRecord{
		RequestID: req.RequestID, SourceID: source.ID, SourceVersion: source.Version,
		Target:    rudy.Target{Kind: rudy.SourceAgent, Protocol: protocol, Endpoint: source.Endpoint, Tenant: tenant},
		MessageID: req.MessageID, TaskID: id, Status: status,
	}
}

// assertRecord 核對 Result 與其紀錄一致。
func assertRecord(t *testing.T, res rudy.Result, want rudy.TaskRecord) {
	t.Helper()
	assertStatus(t, res.Status, want.Status)
	if res.TaskID != want.TaskID {
		t.Errorf("TaskID = %q，預期 %q", res.TaskID, want.TaskID)
	}
	if res.Task == nil {
		t.Errorf("缺少任務紀錄，預期 %s", marshal(want))
		return
	}
	if got, expected := marshal(*res.Task), marshal(want); !bytes.Equal(got, expected) {
		t.Errorf("任務紀錄\n得到 %s\n預期 %s", got, expected)
	}
}
