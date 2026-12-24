package corgi_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

func agentPage(next string, items ...string) string {
	body := `{"items":[` + strings.Join(items, ",") + `]`
	if next != "" {
		body += `,"nextCursor":"` + next + `"`
	}
	return body + "}"
}

func item(name string) string {
	return `{"alias":"` + name + `","kind":"managed","status":"available"}`
}

func aliases(d corgi.Directory) string {
	var out []string
	for _, a := range d.Agents {
		out = append(out, a.Alias)
	}
	return strings.Join(out, ",")
}

func TestDiscoverContent(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	schema := `{"type":"object",  "maximum":9007199254740993, "x":1.50}`
	g.set(opList, func(h *hit) {
		h.send(200, `{"future":1,"items":[
			{"alias":"a","kind":"synthetic-kind","status":"synthetic-status","future":{},"businessContractSchema":`+schema+`,
			 "resources":[{"kind":"skill","slug":"s","name":"N","revision":3}]},
			{"alias":"b","status":"paused","businessContractSchema":true},
			{"alias":"c","status":"available","businessContractSchema":false},
			{"alias":"d","status":"available","businessContractSchema":null},
			{"alias":"e","status":"available"}]}`)
	})
	d, err := newClient(t, g.source()).Discover(t.Context())
	if err != nil || d.ProjectID != parent || aliases(d) != "a,b,c,d,e" {
		t.Fatalf("Discover：%+v %v", d, err)
	}
	a := d.Agents[0]
	if a.Kind != "synthetic-kind" || a.Status != "synthetic-status" || string(a.InputSchema) != schema ||
		!reflect.DeepEqual(a.Resources, []corgi.Resource{{Kind: "skill", Slug: "s", Name: "N", Revision: 3}}) {
		t.Errorf("內容：%+v", a)
	}
	if string(d.Agents[1].InputSchema) != "true" || string(d.Agents[2].InputSchema) != "false" ||
		d.Agents[3].InputSchema != nil || d.Agents[4].InputSchema != nil {
		t.Errorf("業務契約：%q", []json.RawMessage{d.Agents[1].InputSchema, d.Agents[2].InputSchema, d.Agents[3].InputSchema, d.Agents[4].InputSchema})
	}
	if len(g.requests()) != 1 {
		t.Errorf("Discover 不取名片或公鑰：%d", len(g.requests()))
	}
}

func TestDiscoverEmptyAndInvalid(t *testing.T) {
	t.Parallel()
	run := func(body string) (corgi.Directory, error, int) {
		g := newGateway(t)
		g.set(opList, func(h *hit) { h.send(200, body) })
		d, err := newClient(t, g.source()).Discover(t.Context())
		return d, err, g.count(opList)
	}
	if d, err, _ := run(`{"items":[]}`); err != nil || len(d.Agents) != 0 || d.ProjectID != parent {
		t.Errorf("沒有目標不是錯誤：%+v %v", d, err)
	}
	for name, body := range map[string]string{
		"缺 items": `{}`,
		"空白別名":    agentPage("", item("  ")),
		"缺別名":     agentPage("", `{"status":"available"}`),
		"重複別名":    agentPage("", item("a"), item("a")),
		"契約為字串":   agentPage("", `{"alias":"a","businessContractSchema":"x"}`),
		"契約為數字":   agentPage("", `{"alias":"a","businessContractSchema":1}`),
		"契約為陣列":   agentPage("", `{"alias":"a","businessContractSchema":[]}`),
		"無法解析":    `{`,
	} {
		d, err, n := run(body)
		if !errors.Is(err, rudy.InvalidResponse) || n != 1 || len(d.Agents) != 0 {
			t.Errorf("%s：%+v %v，請求 %d", name, d, err, n)
		}
	}
}

func TestDiscoverPaging(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	g.set(opList, func(h *hit) {
		h.w.Header().Set("ETag", `"v1"`)
		switch h.query.Get("cursor") {
		case "":
			h.send(200, agentPage("p2", item("a")))
		case "p2":
			h.send(200, agentPage("p3", item("b")))
		default:
			h.send(200, agentPage("", item("c")))
		}
	})
	c := newClient(t, g.source())
	for range 2 {
		d, err := c.Discover(t.Context())
		if err != nil || aliases(d) != "a,b,c" {
			t.Fatalf("分頁：%q %v", aliases(d), err)
		}
	}
	hits := g.requests(opList)
	if len(hits) != 6 {
		t.Fatalf("請求 %d，應為 6", len(hits))
	}
	for _, h := range hits {
		if h.header.Get("If-None-Match") != "" {
			t.Errorf("多頁目錄不快取：%v", h.header.Get("If-None-Match"))
		}
	}

	limit := func(next func(n int) string) (error, int) {
		g := newGateway(t)
		g.set(opList, func(h *hit) {
			if h.n > 120 {
				h.problem(403, "")
				return
			}
			h.send(200, agentPage(next(h.n), item("a"+strconv.Itoa(h.n))))
		})
		_, err := newClient(t, g.source()).Discover(t.Context())
		return err, g.count(opList)
	}
	if err, n := limit(func(int) string { return "same" }); !errors.Is(err, rudy.InvalidResponse) || n > 3 {
		t.Errorf("游標重複：%v，請求 %d", err, n)
	}
	if err, n := limit(func(n int) string { return "c" + strconv.Itoa(n) }); !errors.Is(err, rudy.InvalidResponse) || n != 100 {
		t.Errorf("超過 100 頁：%v，請求 %d", err, n)
	}
	// 跨頁別名重複。
	g = newGateway(t)
	g.set(opList, func(h *hit) {
		next := ""
		if h.query.Get("cursor") == "" {
			next = "p2"
		}
		h.send(200, agentPage(next, item("a")))
	})
	_, err := newClient(t, g.source()).Discover(t.Context())
	want(t, err, rudy.InvalidResponse)
}

// etagged 依憑證與專案回傳不同目錄，條件相符時回 304。
func etagged(g *gateway) {
	g.set(opList, func(h *hit) {
		name := h.token() + "@" + h.project
		tag := `"` + name + `"`
		h.w.Header().Set("ETag", tag)
		if h.header.Get("If-None-Match") == tag {
			h.w.WriteHeader(304)
			return
		}
		h.send(200, `{"items":[{"alias":"`+name+`","status":"available","businessContractSchema":{"k":1},"resources":[{"kind":"skill","slug":"s"}]}]}`)
	})
}

func conditions(g *gateway) []string {
	var out []string
	for _, h := range g.requests(opList) {
		out = append(out, h.header.Get("If-None-Match"))
	}
	return out
}

func TestDiscoverCache(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	etagged(g)
	creds := &counter{fixed: []string{"A", "A", "A", "B", "C"}}
	source := g.source()
	source.Runtime.Credentials = creds
	c := newClient(t, source)
	var got []string
	for i := range 5 {
		d, err := c.Discover(t.Context())
		if err != nil || len(d.Agents) != 1 {
			t.Fatalf("第 %d 次：%+v %v", i+1, d, err)
		}
		got = append(got, d.Agents[0].Alias)
		// 回傳內容為獨立副本，修改不影響快取。
		if string(d.Agents[0].InputSchema) != `{"k":1}` || d.Agents[0].Resources[0].Slug != "s" {
			t.Fatalf("快取遭修改：%+v", d.Agents[0])
		}
		d.Agents[0].InputSchema[2] = 'z'
		d.Agents[0].Resources[0].Slug = "changed"
		d.Agents[0].Alias = "changed"
	}
	wantAliases := []string{"A@project-1", "A@project-1", "A@project-1", "B@project-1", "C@project-1"}
	tags := []string{"", `"A@project-1"`, `"A@project-1"`, "", ""}
	if !reflect.DeepEqual(got, wantAliases) || !reflect.DeepEqual(conditions(g), tags) {
		t.Errorf("內容 %q\n條件 %q", got, conditions(g))
	}
}

func TestDiscoverCachePerProject(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	etagged(g)
	g.set(opSubs, func(h *hit) {
		id := child
		if h.n > 1 {
			id = "project-3"
		}
		h.json(200, subPage("", sub(id, parent, external, "AVAILABLE")))
	})
	c := newClient(t, childSource(g.source()))
	for _, id := range []string{child, "project-3"} {
		d, err := c.Discover(t.Context())
		if err != nil || d.ProjectID != id || aliases(d) != secretKey+"@"+id {
			t.Fatalf("專案 %s：%+v %v", id, d, err)
		}
	}
	if !reflect.DeepEqual(conditions(g), []string{"", ""}) {
		t.Errorf("換專案不帶條件：%q", conditions(g))
	}
}

func TestDiscoverUnconditional304(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	g.set(opList, func(h *hit) { h.w.WriteHeader(304) })
	_, err := newClient(t, g.source()).Discover(t.Context())
	want(t, err, rudy.InvalidResponse)

	// 換憑證後收到 304，不可拿先前身分的內容。
	g = newGateway(t)
	g.set(opList, func(h *hit) {
		if h.n == 1 {
			h.w.Header().Set("ETag", `"v1"`)
			h.send(200, agentPage("", item("a")))
			return
		}
		h.w.WriteHeader(304)
	})
	source := g.source()
	source.Runtime.Credentials = &counter{}
	c := newClient(t, source)
	if _, err := c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	d, err := c.Discover(t.Context())
	want(t, err, rudy.InvalidResponse)
	if len(d.Agents) != 0 {
		t.Errorf("不可回傳快取：%+v", d)
	}
}

func TestDiscoverErrorsNeverUseCache(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	c := newClient(t, noRetry(server.Source()))
	check := func(kind rudy.ErrorKind) {
		t.Helper()
		d, err := c.Discover(t.Context())
		want(t, err, kind)
		if len(d.Agents) != 0 {
			t.Errorf("錯誤時回傳了目錄：%+v", d)
		}
	}
	first, err := c.Discover(t.Context())
	if err != nil || aliases(first) != alias || first.Agents[0].Status != "available" {
		t.Fatalf("Discover：%+v %v", first, err)
	}
	server.Revoke()
	check(rudy.AuthenticationFailed)
	server.Restore()
	server.Fail(rudytest.ListAgents, rudytest.Forbidden(), rudytest.Unavailable(), rudytest.Disconnect(), rudytest.Malformed())
	check(rudy.PermissionDenied)
	check(rudy.Unavailable)
	check(rudy.Unavailable)
	check(rudy.InvalidResponse)
	// 每次都向 Gateway 確認，暫停立即反映。
	server.Pause()
	d, err := c.Discover(t.Context())
	if err != nil || d.Agents[0].Status != "paused" {
		t.Errorf("暫停後：%+v %v", d, err)
	}
	if server.Count(rudytest.ListAgents) != 7 {
		t.Errorf("請求 %d，應為 7", server.Count(rudytest.ListAgents))
	}
}

func TestDiscoverConcurrentIdentities(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	etagged(g)
	var mu sync.Mutex
	n := 0
	source := g.source()
	source.Runtime.Credentials = resolverFunc(func() string {
		mu.Lock()
		defer mu.Unlock()
		n++
		return "id" + strconv.Itoa(n%3)
	})
	c := newClient(t, source)
	var wg sync.WaitGroup
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := c.Discover(t.Context())
			if err != nil || len(d.Agents) != 1 {
				t.Errorf("並行：%+v %v", d, err)
			}
		}()
	}
	wg.Wait()
	// 請求次數等於操作次數，每個條件只屬於自己的憑證。
	hits := g.requests(opList)
	if len(hits) != 24 {
		t.Errorf("請求 %d", len(hits))
	}
	for _, h := range hits {
		if tag := h.header.Get("If-None-Match"); tag != "" && tag != `"`+h.token()+`@project-1"` {
			t.Errorf("跨身分條件：%s 用 %s", h.token(), tag)
		}
	}
	// 之後逐一核對各身分拿到自己的內容。
	for range 3 {
		d, err := c.Discover(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		hits = g.requests(opList)
		if got := hits[len(hits)-1].token() + "@project-1"; aliases(d) != got {
			t.Errorf("拿到 %q，應為 %q", aliases(d), got)
		}
	}
}
