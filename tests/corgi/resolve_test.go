package corgi_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

func TestResolve(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	for _, slash := range []string{"", "/"} {
		source := server.Source()
		base := source.Endpoint
		source.Endpoint += slash
		c := newClient(t, source)
		before := len(server.Requests())
		r, err := c.Resolve(t.Context())
		if err != nil {
			t.Fatalf("Resolve（結尾 %q）：%v", slash, err)
		}
		var ops []rudytest.Operation
		for _, q := range server.Requests()[before:] {
			ops = append(ops, q.Operation)
		}
		if !slices.Equal(ops, []rudytest.Operation{rudytest.GetAgent, rudytest.Keys, rudytest.Card}) {
			t.Errorf("順序：%v", ops)
		}
		target := rudy.Target{Kind: rudy.SourceCorgi, Protocol: rudy.A2AHTTPJSON, ProjectID: parent, Alias: alias,
			Endpoint: base + "/v1/projects/project-1/agents/summary/http/v1", Gateway: base + slash}
		if r.Target != target {
			t.Errorf("Target = %+v", r.Target)
		}
		if r.Agent.Alias != alias || r.Agent.Status != "available" {
			t.Errorf("Agent = %+v", r.Agent)
		}
		card := r.Card
		if card.Name != alias || card.Version != "1" || !card.Streaming || !card.Receipt || !card.Recovery {
			t.Errorf("Card = %+v", card)
		}
		modes := slices.Sorted(slices.Values(card.InputModes))
		if !slices.Equal(modes, []string{"application/json", "application/octet-stream", "text/plain"}) {
			t.Errorf("InputModes = %v", card.InputModes)
		}
		if !bytes.Contains(card.Raw, []byte(`"signatures"`)) {
			t.Error("Raw 應為名片原文")
		}
		// 每次重新核對，不用快取。
		if _, err := c.Resolve(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := len(server.Requests()) - before; got != 6 {
			t.Errorf("兩次 Resolve 共 %d 個請求", got)
		}
		for _, q := range server.Requests(rudytest.GetAgent) {
			if q.Header.Get("If-None-Match") != "" {
				t.Error("Resolve 不使用目錄快取")
			}
		}
	}
}

func resolveEmpty(t *testing.T, c *corgi.Client) error {
	t.Helper()
	r, err := c.Resolve(t.Context())
	if err == nil || !reflect.DeepEqual(r, corgi.Resolved{}) {
		t.Errorf("失敗時應回空白結果與錯誤：%+v %v", r, err)
	}
	return err
}

func TestResolvePauseRevoke(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	c := newClient(t, server.Source())
	server.Pause()
	wantCode(t, resolveEmpty(t, c), rudy.Unavailable, corgi.CodeAgentPaused)
	if len(server.Requests()) != 1 || server.Count(rudytest.GetAgent) != 1 {
		t.Errorf("暫停時不取公鑰與名片也不重試：%v", server.Requests())
	}
	server.Resume()
	if _, err := c.Resolve(t.Context()); err != nil {
		t.Fatalf("恢復後：%v", err)
	}
	server.Revoke()
	want(t, resolveEmpty(t, c), rudy.AuthenticationFailed)
	server.Restore()
	server.Fail(rudytest.GetAgent, rudytest.Forbidden())
	want(t, resolveEmpty(t, c), rudy.PermissionDenied)
	server.Fail(rudytest.Card, rudytest.Forbidden())
	want(t, resolveEmpty(t, c), rudy.PermissionDenied)
}

func TestResolveSignature(t *testing.T) {
	t.Parallel()
	for name, state := range map[string]rudytest.CardState{"缺簽章": rudytest.CardUnsigned, "遭竄改": rudytest.CardTampered} {
		server := rudytest.NewCorgi(t)
		server.SetCard(state)
		if err := resolveEmpty(t, newClient(t, server.Source())); !errors.Is(err, rudy.VerificationFailed) {
			t.Errorf("%s：%v", name, err)
		}
		if server.Count(rudytest.Card) != 1 || server.Count(rudytest.Keys) != 1 {
			t.Errorf("%s 不重試", name)
		}
	}
	var fetched atomic.Int32
	attacker := newKey(t)
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fetched.Add(1) }))
	t.Cleanup(evil.Close)
	cases := map[string]func(*gateway){
		"沒有公鑰": func(g *gateway) { g.set(opKeys, func(h *hit) { h.send(200, `{"keys":[]}`) }) },
		"公鑰不符": func(g *gateway) { g.set(opKeys, func(h *hit) { h.json(200, jwks(attacker)) }) },
		"jku 指向他處": func(g *gateway) {
			g.set(opCard, func(h *hit) { h.send(200, string(signWith(attacker, g.card(parent), evil.URL+"/jwks.json"))) })
		},
	}
	for name, setup := range cases {
		g := newGateway(t)
		setup(g)
		source := g.source()
		source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, evil.URL)
		if err := resolveEmpty(t, newClient(t, source)); !errors.Is(err, rudy.VerificationFailed) {
			t.Errorf("%s：%v", name, err)
		}
		if g.count(opCard) > 1 || g.count(opKeys) != 1 {
			t.Errorf("%s 不重試：名片 %d、公鑰 %d", name, g.count(opCard), g.count(opKeys))
		}
	}
	if fetched.Load() != 0 {
		t.Error("不可採用名片的 jku")
	}
}

func TestResolveEntry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		key  string
		val  func(*gateway) string
		kind rudy.ErrorKind
		code string
	}{
		{"暫停", "status", func(*gateway) string { return "paused" }, rudy.Unavailable, corgi.CodeAgentPaused},
		{"不明狀態", "status", func(*gateway) string { return "synthetic" }, rudy.Unavailable, corgi.CodeAgentStatusUnknown},
		{"缺狀態", "status", func(*gateway) string { return "" }, rudy.Unavailable, corgi.CodeAgentStatusUnknown},
		{"別名不符", "alias", func(*gateway) string { return "other" }, rudy.InvalidResponse, ""},
		{"名片在他處", "cardUrl", func(*gateway) string {
			return "http://127.0.0.1:1/v1/projects/project-1/agents/summary/.well-known/agent-card.json"
		}, rudy.EndpointDenied, ""},
		{"他專案名片", "cardUrl", func(g *gateway) string { return g.agentURL("project-9", alias) + "/.well-known/agent-card.json" }, rudy.EndpointDenied, ""},
		{"他別名名片", "cardUrl", func(g *gateway) string { return g.agentURL(parent, "other") + "/.well-known/agent-card.json" }, rudy.EndpointDenied, ""},
		{"名片網址加查詢", "cardUrl", func(g *gateway) string { return g.agentURL(parent, alias) + "/.well-known/agent-card.json?x=1" }, rudy.EndpointDenied, ""},
		{"缺名片網址", "cardUrl", func(*gateway) string { return "" }, rudy.EndpointDenied, ""},
	}
	for _, tc := range cases {
		g := newGateway(t)
		g.set(opGet, func(h *hit) {
			entry := g.entry(h.project, alias)
			entry[tc.key] = tc.val(g)
			h.json(200, entry)
		})
		err := resolveEmpty(t, newClient(t, g.source()))
		if !errors.Is(err, tc.kind) {
			t.Errorf("%s：%v，應為 %v", tc.name, err, tc.kind)
		}
		if tc.code != "" {
			wantCode(t, err, tc.kind, tc.code)
			if len(g.requests()) != 1 {
				t.Errorf("%s 不取公鑰與名片：%d", tc.name, len(g.requests()))
			}
		}
		if g.count(opGet) != 1 || g.count(opCard) != 0 {
			t.Errorf("%s：查詢 %d、名片 %d", tc.name, g.count(opGet), g.count(opCard))
		}
	}
}

// 以 Slug 設定時名片網址不會相符。
func TestResolveSlug(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	g.set(opGet, func(h *hit) { h.json(200, g.entry(parent, alias)) })
	source := g.source()
	source.Corgi.ProjectID = "my-slug"
	want(t, resolveEmpty(t, newClient(t, source)), rudy.EndpointDenied)
	if g.count(opCard) != 0 {
		t.Error("不應取名片")
	}
}

func TestResolveCard(t *testing.T) {
	t.Parallel()
	iface := func(card *sdk.AgentCard) *sdk.AgentInterface { return card.SupportedInterfaces[0] }
	required := func(uris ...string) func(*sdk.AgentCard) {
		return func(c *sdk.AgentCard) {
			c.Capabilities.Extensions = nil
			for _, uri := range uris {
				c.Capabilities.Extensions = append(c.Capabilities.Extensions, sdk.AgentExtension{URI: uri, Required: true})
			}
		}
	}
	cases := []struct {
		name   string
		policy rudy.ReceiptPolicy
		mutate func(*sdk.AgentCard)
		kind   rudy.ErrorKind // 零值表示可接工作。
	}{
		{"目的地不同", "", func(c *sdk.AgentCard) { iface(c).URL = "http://127.0.0.1:1/http/v1" }, rudy.EndpointDenied},
		{"目的地多斜線", "", func(c *sdk.AgentCard) { iface(c).URL += "/extra" }, rudy.EndpointDenied},
		{"沒有介面", "", func(c *sdk.AgentCard) { c.SupportedInterfaces = []*sdk.AgentInterface{} }, rudy.EndpointDenied},
		{"繫結不符", "", func(c *sdk.AgentCard) { iface(c).ProtocolBinding = sdk.TransportProtocolJSONRPC }, rudy.UnsupportedCapability},
		{"版本不符", "", func(c *sdk.AgentCard) { iface(c).ProtocolVersion = "0.3" }, rudy.UnsupportedCapability},
		{"其他介面不採用", "", func(c *sdk.AgentCard) {
			c.SupportedInterfaces = append([]*sdk.AgentInterface{sdk.NewAgentInterface("http://127.0.0.1:1/x", sdk.TransportProtocolHTTPJSON)}, c.SupportedInterfaces...)
		}, 0},
		{"必要的已知擴充", "", required(receiptURI, resourcesURI, recoveryURI), 0},
		{"必要的未知擴充", "", required(receiptURI, "https://example.invalid/ext"), rudy.UnsupportedCapability},
		{"必要的 stop 擴充", "", required(receiptURI, "https://corgi.internal/ext/stop/v1"), rudy.UnsupportedCapability},
		{"預設政策缺回條", "", required(), rudy.UnsupportedCapability},
		{"required 缺回條", rudy.ReceiptRequired, required(), rudy.UnsupportedCapability},
		{"if_present 缺回條", rudy.ReceiptIfPresent, required(), 0},
		{"disabled 缺回條", rudy.ReceiptDisabled, required(), 0},
	}
	for _, tc := range cases {
		g := newGateway(t)
		g.set(opCard, func(h *hit) {
			card := g.card(parent)
			tc.mutate(&card)
			h.send(200, string(g.signed(card, "")))
		})
		source := g.source()
		source.ReceiptPolicy = tc.policy
		c := newClient(t, source)
		if tc.kind == 0 {
			r, err := c.Resolve(t.Context())
			if err != nil || r.Target.Endpoint != g.agentURL(parent, alias)+"/http/v1" {
				t.Errorf("%s：%+v %v", tc.name, r.Target, err)
			}
		} else if err := resolveEmpty(t, c); !errors.Is(err, tc.kind) {
			t.Errorf("%s：%v，應為 %v", tc.name, err, tc.kind)
		}
		if g.count(opCard) != 1 {
			t.Errorf("%s：名片 %d 次", tc.name, g.count(opCard))
		}
	}
}

func TestResolveCardSummary(t *testing.T) {
	t.Parallel()
	ok := obj{"lookupByMessageId": true, "retention": "taskLifetime"}
	for name, tc := range map[string]struct {
		params   obj
		recovery bool
	}{
		"完整":   {ok, true},
		"缺參數":  {nil, false},
		"不可查回": {obj{"lookupByMessageId": false, "retention": "taskLifetime"}, false},
		"字串真值": {obj{"lookupByMessageId": "true", "retention": "taskLifetime"}, false},
		"保存期短": {obj{"lookupByMessageId": true, "retention": "1h"}, false},
		"缺保存期": {obj{"lookupByMessageId": true}, false},
	} {
		g := newGateway(t)
		var raw []byte
		var mu sync.Mutex
		g.set(opCard, func(h *hit) {
			card := g.card(parent)
			card.Capabilities.Extensions = []sdk.AgentExtension{{URI: recoveryURI, Params: tc.params}}
			card.DefaultInputModes = []string{"text/plain"}
			card.Skills[0].InputModes = []string{"text/plain", "image/png"}
			mu.Lock()
			defer mu.Unlock()
			raw = g.signed(card, "")
			h.send(200, string(raw))
		})
		source := g.source()
		source.ReceiptPolicy = rudy.ReceiptDisabled
		r, err := newClient(t, source).Resolve(t.Context())
		if err != nil {
			t.Fatalf("%s：%v", name, err)
		}
		mu.Lock()
		if !bytes.Equal(r.Card.Raw, raw) {
			t.Errorf("%s：Raw 與原文不同", name)
		}
		mu.Unlock()
		card := r.Card
		if card.Recovery != tc.recovery || card.Receipt || card.Streaming || card.Name != "合成名片" || card.Version != "7" {
			t.Errorf("%s：%+v", name, card)
		}
		if !slices.Equal(slices.Sorted(slices.Values(card.InputModes)), []string{"image/png", "text/plain"}) {
			t.Errorf("%s：InputModes %v", name, card.InputModes)
		}
	}
}

func TestResolveConcurrent(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	c := newClient(t, server.Source())
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := c.Resolve(t.Context())
			if err != nil || !strings.HasSuffix(r.Target.Endpoint, "/http/v1") {
				t.Errorf("並行 Resolve：%+v %v", r.Target, err)
			}
		}()
	}
	wg.Wait()
	for _, o := range []rudytest.Operation{rudytest.GetAgent, rudytest.Card} {
		if server.Count(o) != 8 {
			t.Errorf("%s %d 次", o, server.Count(o))
		}
	}
}
