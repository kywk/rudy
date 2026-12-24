// Package corgi_test 是 RU-14 的黑箱驗收，只依公開介面與 docs/tracking/p4.md 的行為約定。
// 全部使用合成資料、合成金鑰與本機 httptest 伺服器。
package corgi_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
)

const (
	parent     = "project-1"
	child      = "project-2"
	alias      = "summary"
	external   = "workspace-7"
	secretKey  = "synthetic-credential-9e2b41"
	secretName = "合成子專案名稱-甲案"
	secretEcho = "合成來源錯誤全文-乙案"
	basePath   = "/deploy/gw"
	credRef    = "synthetic-ref"

	receiptURI   = "https://corgi.internal/ext/receipt/v1"
	resourcesURI = "https://corgi.internal/ext/resources/v1"
	recoveryURI  = "https://corgi.internal/ext/recovery/v1"
)

var ensureReq = corgi.SubprojectRequest{Name: secretName, IdempotencyKey: "intent-1"}

func ptr[T any](v T) *T { return &v }

func newClient(t *testing.T, source rudy.Source) *corgi.Client {
	t.Helper()
	c, err := corgi.New(source)
	if err != nil {
		t.Fatalf("New：%v", err)
	}
	return c
}

func childSource(source rudy.Source) rudy.Source {
	source.Corgi = &rudy.CorgiConfig{ParentProjectID: parent, ExternalProjectID: external, Alias: alias}
	return source
}

// noRetry 用於只看分類的案例，避免退避等待。
func noRetry(source rudy.Source) rudy.Source {
	source.MaxReadRetries = ptr(0)
	return source
}

func want(t *testing.T, err error, kind rudy.ErrorKind) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Errorf("錯誤 %v，應符合 %v", err, kind)
	}
}

func details(t *testing.T, err error) rudy.Error {
	t.Helper()
	var e *rudy.Error
	if !errors.As(err, &e) {
		t.Errorf("錯誤 %v 不是 *rudy.Error", err)
		return rudy.Error{}
	}
	return *e
}

func wantCode(t *testing.T, err error, kind rudy.ErrorKind, code string) {
	t.Helper()
	want(t, err, kind)
	if got := details(t, err).SourceCode; got != code {
		t.Errorf("SourceCode = %q，應為 %q", got, code)
	}
}

func unknown(err error) bool { return errors.Is(err, rudy.UnknownOutcome) }

// counter 是每次回傳不同憑證的解析器。
type counter struct {
	mu    sync.Mutex
	calls int
	fixed []string // 依序使用，用完沿用最後一個。
	err   error
}

func (c *counter) Resolve(context.Context, string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return "", c.err
	}
	if len(c.fixed) == 0 {
		return secretKey + "-" + strconv.Itoa(c.calls), nil
	}
	v := c.fixed[0]
	if len(c.fixed) > 1 {
		c.fixed = c.fixed[1:]
	}
	return v, nil
}

func (c *counter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// ---- 合成 Gateway ----

type op string

const (
	opList   op = "list_agents"
	opGet    op = "get_agent"
	opKeys   op = "keys"
	opCard   op = "card"
	opSubs   op = "list_subprojects"
	opCreate op = "create_subproject"
	opOther  op = "other"
)

type hit struct {
	op      op
	n       int // 同一種操作的第幾次，從 1 起算。
	project string
	path    string
	query   url.Values
	header  http.Header
	body    []byte

	w http.ResponseWriter
	r *http.Request
}

func (h *hit) token() string { return strings.TrimPrefix(h.header.Get("Authorization"), "Bearer ") }

func (h *hit) send(status int, body string) {
	h.w.Header().Set("Content-Type", "application/json")
	h.w.WriteHeader(status)
	io.WriteString(h.w, body)
}

func (h *hit) json(status int, v any) {
	raw, _ := json.Marshal(v)
	h.send(status, string(raw))
}

func (h *hit) problem(status int, code string) {
	kind := "about:blank"
	if code != "" {
		kind = "https://corgi.internal/errors/" + code
	}
	h.w.Header().Set("Content-Type", "application/problem+json")
	h.w.WriteHeader(status)
	json.NewEncoder(h.w).Encode(map[string]any{"type": kind, "title": secretEcho, "detail": secretEcho, "status": status})
}

// drop 不回覆即中斷連線。
func (h *hit) drop() { panic(http.ErrAbortHandler) }

type obj = map[string]any

type gateway struct {
	srv *httptest.Server
	url string // Source.Endpoint。
	key ed25519.PrivateKey

	mu     sync.Mutex
	hits   []hit
	counts map[op]int
	on     map[op]func(*hit) // 取代預設行為。
}

func newGateway(t *testing.T) *gateway {
	t.Helper()
	g := &gateway{key: newKey(t), counts: map[op]int{}, on: map[op]func(*hit){}}
	g.srv = httptest.NewUnstartedServer(http.HandlerFunc(g.handle))
	g.srv.Config.SetKeepAlivesEnabled(false)
	g.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	g.srv.Start()
	g.url = g.srv.URL + basePath
	t.Cleanup(func() {
		g.srv.CloseClientConnections()
		g.srv.Close()
	})
	return g
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func (g *gateway) source() rudy.Source {
	return rudy.Source{ID: "synthetic-corgi", Version: "1", Kind: rudy.SourceCorgi, Endpoint: g.url, CredentialRef: credRef,
		Corgi:   &rudy.CorgiConfig{ProjectID: parent, Alias: alias},
		Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{g.url}},
		Runtime: rudy.Runtime{Credentials: rudy.MemoryResolver{credRef: secretKey}}}
}

func (g *gateway) set(o op, f func(*hit)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.on[o] = f
}

func (g *gateway) requests(ops ...op) []hit {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []hit
	for _, h := range g.hits {
		if len(ops) == 0 || slices.Contains(ops, h.op) {
			out = append(out, h)
		}
	}
	return out
}

func (g *gateway) count(o op) int { return len(g.requests(o)) }

func (g *gateway) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	h := hit{op: opOther, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone(), body: body, w: w, r: r}
	rest, ok := strings.CutPrefix(r.URL.Path, basePath+"/v1/")
	p := strings.Split(rest, "/")
	switch {
	case !ok:
	case rest == ".well-known/jwks.json":
		h.op = opKeys
	case len(p) < 3 || p[0] != "projects":
	default:
		h.project = p[1]
		switch {
		case p[2] == "agents" && len(p) == 3:
			h.op = opList
		case p[2] == "agents" && len(p) == 4:
			h.op = opGet
		case p[2] == "agents" && strings.HasSuffix(rest, "/.well-known/agent-card.json"):
			h.op = opCard
		case p[2] == "subprojects" && len(p) == 3 && r.Method == http.MethodGet:
			h.op = opSubs
		case p[2] == "subprojects" && len(p) == 3 && r.Method == http.MethodPost:
			h.op = opCreate
		}
	}
	g.mu.Lock()
	g.counts[h.op]++
	h.n = g.counts[h.op]
	g.hits = append(g.hits, h)
	f := g.on[h.op]
	g.mu.Unlock()
	if f != nil {
		f(&h)
		return
	}
	switch h.op {
	case opKeys:
		h.json(200, jwks(g.key))
	case opList:
		h.json(200, obj{"items": []obj{g.entry(h.project, alias)}})
	case opGet:
		h.json(200, g.entry(h.project, alias))
	case opCard:
		h.send(200, string(g.signed(g.card(h.project), "")))
	case opSubs:
		h.json(200, subPage(""))
	default:
		h.problem(404, "")
	}
}

func jwks(key ed25519.PrivateKey) obj {
	return obj{"keys": []obj{{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "synthetic-kid",
		"x": base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))}}}
}

func (g *gateway) agentURL(project, name string) string {
	return strings.TrimRight(g.url, "/") + "/v1/projects/" + project + "/agents/" + name
}

func (g *gateway) entry(project, name string) obj {
	return obj{"alias": name, "kind": "managed", "status": "available",
		"cardUrl": g.agentURL(project, name) + "/.well-known/agent-card.json", "businessContractSchema": nil, "resources": []any{}}
}

// card 是可接新工作的名片，案例自行修改後簽章。
func (g *gateway) card(project string) sdk.AgentCard {
	modes := []string{"text/plain"}
	return sdk.AgentCard{Name: "合成名片", Version: "7", Description: "synthetic",
		SupportedInterfaces: []*sdk.AgentInterface{sdk.NewAgentInterface(g.agentURL(project, alias)+"/http/v1", sdk.TransportProtocolHTTPJSON)},
		Capabilities: sdk.AgentCapabilities{Extensions: []sdk.AgentExtension{{URI: receiptURI},
			{URI: recoveryURI, Params: obj{"lookupByMessageId": true, "retention": "taskLifetime"}}}},
		DefaultInputModes: modes, DefaultOutputModes: modes,
		Skills: []sdk.AgentSkill{{ID: "s", Name: "s", Description: "s", Tags: []string{"t"}}}}
}

// signed 以 Gateway 金鑰簽章，jku 非空時放入簽章標頭。
func (g *gateway) signed(card sdk.AgentCard, jku string) []byte { return signWith(g.key, card, jku) }

func signWith(key ed25519.PrivateKey, card sdk.AgentCard, jku string) []byte {
	raw, err := json.Marshal(card)
	if err != nil {
		panic(err)
	}
	signer, err := a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: key, KeyID: "synthetic-kid", JWKSURL: jku})
	if err != nil {
		panic(err)
	}
	sig, err := signer.Sign(context.Background(), raw)
	if err != nil {
		panic(err)
	}
	card.Signatures = []sdk.AgentCardSignature{*sig}
	raw, err = json.Marshal(card)
	if err != nil {
		panic(err)
	}
	return raw
}

func sub(id, parentID, ext, status string) obj {
	return obj{"id": id, "parentProjectId": parentID, "externalProjectId": ext, "name": secretName, "revision": 1, "status": status}
}

func okSub() obj { return sub(child, parent, external, "AVAILABLE") }

func subPage(next string, items ...obj) obj {
	var cursor any
	if next != "" {
		cursor = next
	}
	return obj{"subprojects": append([]obj{}, items...), "nextCursor": cursor}
}

// existing 讓查找回傳指定項目。
func (g *gateway) existing(items ...obj) {
	g.set(opSubs, func(h *hit) { h.json(200, subPage("", items...)) })
}

// appears 讓第一次查找查無，之後回傳指定項目。
func (g *gateway) appears(items ...obj) {
	g.set(opSubs, func(h *hit) {
		if h.n == 1 {
			h.json(200, subPage(""))
			return
		}
		h.json(200, subPage("", items...))
	})
}

// recorder 收集觀測。
type recorder struct {
	mu  sync.Mutex
	got []rudy.Observation
	ctx []error
}

func (r *recorder) Observe(ctx context.Context, o rudy.Observation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got, r.ctx = append(r.got, o), append(r.ctx, ctx.Err())
}

// operations 依序執行五種公開操作。
var operations = []struct {
	name string
	run  func(context.Context, *corgi.Client) error
}{
	{"check_connection", func(ctx context.Context, c *corgi.Client) error { return c.CheckConnection(ctx) }},
	{"discover", func(ctx context.Context, c *corgi.Client) error { _, err := c.Discover(ctx); return err }},
	{"resolve", func(ctx context.Context, c *corgi.Client) error { _, err := c.Resolve(ctx); return err }},
	{"find_subproject", func(ctx context.Context, c *corgi.Client) error { _, _, err := c.FindSubproject(ctx); return err }},
	{"ensure_subproject", func(ctx context.Context, c *corgi.Client) error {
		_, err := c.EnsureSubproject(ctx, ensureReq)
		return err
	}},
}

type resolverFunc func() string

func (f resolverFunc) Resolve(context.Context, string) (string, error) { return f(), nil }
