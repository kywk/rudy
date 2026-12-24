package corgi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

const (
	secret   = "synthetic-credential"
	children = "/gw/v1/projects/parent/subprojects"
	agents   = "/gw/v1/projects/p1/agents"
)

// gateway 逐一回覆指定的內容，涵蓋 rudytest 不提供的異常回應。
type gateway struct {
	*httptest.Server
	seen []*http.Request
}

func serve(t *testing.T, handle func(n int, w http.ResponseWriter, r *http.Request)) (*gateway, rudy.Source) {
	g := new(gateway)
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.seen = append(g.seen, r)
		handle(len(g.seen), w, r)
	}))
	t.Cleanup(g.Close)
	endpoint, none := g.URL+"/gw/", 0
	return g, rudy.Source{ID: "s", Version: "1", Kind: rudy.SourceCorgi, Endpoint: endpoint, CredentialRef: "ref", MaxReadRetries: &none,
		Corgi:   &rudy.CorgiConfig{ProjectID: "p1", Alias: "a"},
		Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{endpoint}},
		Runtime: rudy.Runtime{Credentials: rudy.MemoryResolver{"ref": secret}}}
}

func open(t *testing.T, source rudy.Source) *Client {
	t.Helper()
	c, err := New(source)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func child(id, parent, external string) string {
	return `{"id":"` + id + `","parentProjectId":"` + parent + `","externalProjectId":"` + external + `","name":"n","status":"AVAILABLE"}`
}

func TestPagesStop(t *testing.T) {
	for _, repeat := range []bool{false, true} {
		calls := 0
		err := pages(func(string) (string, error) {
			calls++
			if repeat {
				return "same", nil
			}
			return strconv.Itoa(calls), nil
		})
		want := maxPages
		if repeat {
			want = 2
		}
		if !errors.Is(err, rudy.InvalidResponse) || calls != want {
			t.Errorf("repeat %v: %d calls, %v", repeat, calls, err)
		}
	}
}

func TestDirectoryReplies(t *testing.T) {
	for name, test := range map[string]struct {
		status int
		body   string
		length int
		want   rudy.ErrorKind
	}{
		"格式錯誤":     {200, `{"items":`, 0, rudy.InvalidResponse},
		"多餘內容":     {200, `{"items":[]}{}`, 0, rudy.InvalidResponse},
		"本文中斷":     {200, `{"items":`, 100, rudy.Unavailable},
		"缺少 items": {200, `{}`, 0, rudy.InvalidResponse},
		"無條件 304":  {304, ``, 0, rudy.InvalidResponse},
		"契約為陣列":    {200, `{"items":[{"alias":"a","businessContractSchema":[]}]}`, 0, rudy.InvalidResponse},
		"別名重複":     {200, `{"items":[{"alias":"a"},{"alias":"a"}]}`, 0, rudy.InvalidResponse},
	} {
		_, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
			if test.length > 0 {
				w.Header().Set("Content-Length", strconv.Itoa(test.length))
			}
			w.WriteHeader(test.status)
			io.WriteString(w, test.body)
		})
		if _, err := open(t, source).Discover(t.Context()); !errors.Is(err, test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDirectoryCache(t *testing.T) {
	g, source := serve(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		io.WriteString(w, `{"items":[{"alias":"a","businessContractSchema":{ "x": 1.0 },"resources":[{"kind":"skill","revision":2}]}]}`)
	})
	source.APIKeyHeader = "X-Corp-Key"
	keys := rudy.MemoryResolver{"ref": secret}
	source.Runtime.Credentials = keys
	c := open(t, source)
	for range 2 {
		d, err := c.Discover(t.Context())
		if err != nil || string(d.Agents[0].InputSchema) != `{ "x": 1.0 }` || d.Agents[0].Resources[0].Revision != 2 {
			t.Fatal(d, err)
		}
		// 呼叫端的修改不可進入快取。
		d.Agents[0].InputSchema[0], d.Agents[0].Resources[0].Revision = 'x', 9
	}
	keys["ref"] = "other"
	if _, err := c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"", `"v1"`, ""} {
		r := g.seen[i]
		if r.Header.Get("If-None-Match") != want || r.Header.Get("Authorization") != "" || r.URL.Path != agents {
			t.Error(i, r.URL.Path, r.Header)
		}
	}
	if g.seen[0].Header.Get("X-Corp-Key") != secret || g.seen[2].Header.Get("X-Corp-Key") != "other" {
		t.Error("wrong key header")
	}
}

// TestCreateOutcome 核對建立請求的各種結果，以及何時再查找。
func TestCreateOutcome(t *testing.T) {
	good := child("c1", "parent", "ws")
	for name, test := range map[string]struct {
		reply   func(http.ResponseWriter)
		after   string // 再次查找的項目。
		want    rudy.ErrorKind
		status  int
		unknown bool
		lookups int
	}{
		"建立":     {reply: reply(201, good), lookups: 1},
		"回覆不符查到": {reply: reply(201, child("c1", "other", "ws")), after: good, lookups: 2},
		"母案不符":   {reply: reply(201, child("c1", "other", "ws")), want: rudy.EndpointDenied, status: 201, unknown: true, lookups: 2},
		"等同母案":   {reply: reply(201, child("parent", "parent", "ws")), want: rudy.InvalidResponse, status: 201, unknown: true, lookups: 2},
		"其他 2xx": {reply: reply(202, good), want: rudy.InvalidResponse, status: 202, unknown: true, lookups: 2},
		"衝突":     {reply: reply(409, `{"type":"https://corgi.internal/errors/conflict"}`), want: rudy.InvalidRequest, status: 409, lookups: 2},
		"衝突查到":   {reply: reply(409, `{}`), after: good, lookups: 2},
		"逾時":     {reply: reply(408, `{}`), want: rudy.Timeout, status: 408, unknown: true, lookups: 2},
		"不可用":    {reply: reply(503, `{}`), want: rudy.Unavailable, status: 503, unknown: true, lookups: 2},
		"未實作":    {reply: reply(501, `{}`), want: rudy.UnsupportedCapability, status: 501, lookups: 1},
		"拒權":     {reply: reply(403, `{}`), want: rudy.PermissionDenied, status: 403, lookups: 1},
		"304":    {reply: reply(304, ``), want: rudy.EndpointDenied, unknown: true, lookups: 1},
		"重新導向": {reply: func(w http.ResponseWriter) {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(307)
		}, want: rudy.EndpointDenied, unknown: true, lookups: 1},
		"中斷": {reply: func(http.ResponseWriter) { panic(http.ErrAbortHandler) }, want: rudy.Unavailable, unknown: true, lookups: 2},
	} {
		posts, lookups := 0, 0
		_, source := serve(t, func(_ int, w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				posts++
				test.reply(w)
				return
			}
			items := ""
			if lookups++; lookups > 1 {
				items = test.after
			}
			reply(200, `{"subprojects":[`+items+`],"nextCursor":null}`)(w)
		})
		source.Corgi = &rudy.CorgiConfig{ParentProjectID: "parent", ExternalProjectID: "ws", Alias: "a"}
		sub, err := open(t, source).EnsureSubproject(t.Context(), SubprojectRequest{Name: "n", IdempotencyKey: "k"})
		if posts != 1 || lookups != test.lookups || errors.Is(err, rudy.UnknownOutcome) != test.unknown {
			t.Errorf("%s: %d posts, %d lookups, %v", name, posts, lookups, err)
		}
		if test.want == 0 {
			if err != nil || sub.ID != "c1" {
				t.Errorf("%s: %+v %v", name, sub, err)
			}
			continue
		}
		var detail *rudy.Error
		if !errors.As(err, &detail) || detail.Kind != test.want || detail.HTTPStatus != test.status || sub != (Subproject{}) {
			t.Errorf("%s: %+v %+v", name, sub, detail)
		}
	}
}

func reply(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func TestCreateCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	g, source := serve(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			io.Copy(io.Discard, r.Body)
			cancel()
			<-r.Context().Done()
			return
		}
		reply(200, `{"subprojects":[]}`)(w)
	})
	source.Corgi = &rudy.CorgiConfig{ParentProjectID: "parent", ExternalProjectID: "ws", Alias: "a"}
	_, err := open(t, source).EnsureSubproject(ctx, SubprojectRequest{Name: "n", IdempotencyKey: "k"})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, rudy.UnknownOutcome) || len(g.seen) != 2 {
		t.Fatal(len(g.seen), err)
	}
}

func TestFindFollowsPages(t *testing.T) {
	for second, want := range map[string]rudy.ErrorKind{
		"":                              0,
		child("c1", "parent", "ws"):     0,
		child("c2", "parent", "ws"):     rudy.InvalidResponse,
		child("..", "parent", "ws"):     rudy.InvalidResponse,
		child("c1", "parent", "WS"):     rudy.InvalidResponse,
		child("c1", "elsewhere", "ws"):  rudy.EndpointDenied,
		`null`:                          rudy.InvalidResponse,
		`{"id":1,"parentProjectId":""}`: rudy.InvalidResponse,
	} {
		g, source := serve(t, func(n int, w http.ResponseWriter, _ *http.Request) {
			if n == 1 {
				reply(200, `{"subprojects":[`+child("c1", "parent", "ws")+`],"nextCursor":"a b"}`)(w)
				return
			}
			reply(200, `{"subprojects":[`+second+`],"nextCursor":null}`)(w)
		})
		source.Corgi = &rudy.CorgiConfig{ParentProjectID: "parent", ExternalProjectID: "ws", Alias: "a"}
		sub, found, err := open(t, source).FindSubproject(t.Context())
		if want == 0 && (err != nil || !found || sub.ID != "c1") || want != 0 && (!errors.Is(err, want) || found) {
			t.Errorf("%s: %+v %v %v", second, sub, found, err)
		}
		if q := g.seen[1].URL; q.Path != children || q.Query().Get("cursor") != "a b" || q.Query().Get("externalProjectId") != "ws" {
			t.Error(q)
		}
	}
}

func TestInspect(t *testing.T) {
	const endpoint = "https://gw.example/v1/projects/p/agents/a/http/v1"
	base := `{"name":"n","supportedInterfaces":[{"url":"` + endpoint + `","protocolBinding":"HTTP+JSON","protocolVersion":"1.0"}],` +
		`"defaultInputModes":["text/plain"],"skills":[{"inputModes":["text/plain","application/json"]}],"capabilities":{"extensions":[` +
		`{"uri":"https://corgi.internal/ext/receipt/v1","required":true},` +
		`{"uri":"https://corgi.internal/ext/recovery/v1","params":{"lookupByMessageId":true,"retention":"taskLifetime"}}]}}`
	card, kind := inspect([]byte(base), endpoint, true)
	if kind != 0 || !card.Receipt || !card.Recovery || len(card.InputModes) != 2 {
		t.Fatal(card, kind)
	}
	for name, test := range map[string]struct {
		old, new string
		want     rudy.ErrorKind
	}{
		"網址不同":  {endpoint, endpoint + "/", rudy.EndpointDenied},
		"繫結不同":  {"HTTP+JSON", "JSONRPC", rudy.UnsupportedCapability},
		"版本不同":  {`"1.0"`, `"0.3"`, rudy.UnsupportedCapability},
		"必要擴充":  {"receipt/v1", "other/v1", rudy.UnsupportedCapability},
		"缺少回條":  {`receipt/v1","required":true`, `other/v1"`, rudy.UnsupportedCapability},
		"型別不符":  {`"name":"n"`, `"name":1`, rudy.InvalidResponse},
		"參數非物件": {`{"lookupByMessageId":true,"retention":"taskLifetime"}`, `[]`, 0},
	} {
		card, kind := inspect([]byte(strings.Replace(base, test.old, test.new, 1)), endpoint, true)
		if kind != test.want || card.Recovery {
			t.Errorf("%s: %+v %v", name, card, kind)
		}
	}
}

// TestCredentialOnce 核對重試期間沿用同一份憑證，且觀測收到的 context 不含憑證。
func TestCredentialOnce(t *testing.T) {
	g, source := serve(t, func(n int, w http.ResponseWriter, _ *http.Request) {
		if n == 1 {
			reply(503, `{}`)(w)
			return
		}
		reply(200, `{"items":[]}`)(w)
	})
	source.MaxReadRetries = nil
	resolver, observer := new(counting), new(watcher)
	source.Runtime.Credentials, source.Runtime.Observer = resolver, observer
	if err := open(t, source).CheckConnection(t.Context()); err != nil {
		t.Fatal(err)
	}
	if resolver.calls != 1 || len(g.seen) != 2 || g.seen[1].Header.Get("Authorization") != "Bearer k1" {
		t.Fatal(resolver.calls, len(g.seen))
	}
	if observer.leaked || observer.seen.Retries != 1 || observer.seen.Operation != "check_connection" {
		t.Fatalf("%+v", observer)
	}
}

type counting struct{ calls int }

func (c *counting) Resolve(context.Context, string) (string, error) {
	c.calls++
	return "k" + strconv.Itoa(c.calls), nil
}

type watcher struct {
	seen   rudy.Observation
	leaked bool
}

func (o *watcher) Observe(ctx context.Context, seen rudy.Observation) {
	o.seen, o.leaked = seen, ctx.Value(credentialKey{}) != nil
}

func TestErrorDetail(t *testing.T) {
	_, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		body, _ := json.Marshal(map[string]any{"type": problemPrefix + "rate-limited", "detail": secret})
		reply(429, string(body))(w)
	})
	_, err := open(t, source).Discover(t.Context())
	var detail *rudy.Error
	if !errors.As(err, &detail) || detail.Kind != rudy.RateLimited || detail.HTTPStatus != 429 || detail.SourceCode != "rate-limited" ||
		detail.RetryAfter == nil || *detail.RetryAfter != 7*time.Second || strings.Contains(detail.Reason, secret) {
		t.Fatalf("%+v", detail)
	}
}
