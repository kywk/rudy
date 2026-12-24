package corgi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/kywk/rudy"
)

const secret = "synthetic-credential"

// gateway 逐一回覆指定的內容。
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

// TestReplies 只核對 tests/corgi 沒有涵蓋的回覆格式。
func TestReplies(t *testing.T) {
	for body, valid := range map[string]bool{
		`{"items":[]}`:   true,
		`{"items":[]}{}`: false, // SDK 只解析第一個 JSON 值。
		`{"items":{}}`:   false,
	} {
		_, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) { reply(200, body)(w) })
		if _, err := open(t, source).Discover(t.Context()); valid != (err == nil) || !valid && !errors.Is(err, rudy.InvalidResponse) {
			t.Errorf("%s: %v", body, err)
		}
	}
	for item, found := range map[string]bool{
		child("c1", "parent", "ws"):     true, // 分頁重複列出同一子專案。
		`null`:                          false,
		`{"id":1,"parentProjectId":""}`: false,
	} {
		_, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
			reply(200, `{"subprojects":[`+child("c1", "parent", "ws")+`,`+item+`]}`)(w)
		})
		source.Corgi = &rudy.CorgiConfig{ParentProjectID: "parent", ExternalProjectID: "ws", Alias: "a"}
		_, ok, err := open(t, source).FindSubproject(t.Context())
		if ok != found || !found && !errors.Is(err, rudy.InvalidResponse) {
			t.Errorf("%s: %v %v", item, ok, err)
		}
	}
	if _, kind := inspect([]byte(`{"name":1}`), "", false); kind != rudy.InvalidResponse {
		t.Error(kind)
	}
}

// TestCreateReplies 補上 tests/corgi 沒有涵蓋的建立回覆，這些情況都無法確認是否建立。
func TestCreateReplies(t *testing.T) {
	for name, test := range map[string]struct {
		status  int
		body    string
		want    rudy.ErrorKind
		lookups int
	}{
		"等同母案":   {201, child("parent", "parent", "ws"), rudy.InvalidResponse, 2},
		"其他 2xx": {202, child("c1", "parent", "ws"), rudy.InvalidResponse, 2},
		"304":    {304, ``, rudy.EndpointDenied, 1},
	} {
		posts, lookups := 0, 0
		_, source := serve(t, func(_ int, w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				posts++
				reply(test.status, test.body)(w)
				return
			}
			lookups++
			reply(200, `{"subprojects":[]}`)(w)
		})
		source.Corgi = &rudy.CorgiConfig{ParentProjectID: "parent", ExternalProjectID: "ws", Alias: "a"}
		sub, err := open(t, source).EnsureSubproject(t.Context(), SubprojectRequest{Name: "n", IdempotencyKey: "k"})
		if posts != 1 || lookups != test.lookups || !errors.Is(err, test.want) || !errors.Is(err, rudy.UnknownOutcome) || sub != (Subproject{}) {
			t.Errorf("%s: %d posts, %d lookups, %+v %v", name, posts, lookups, sub, err)
		}
	}
}

func reply(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		io.WriteString(w, body)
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
