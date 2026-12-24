package corgi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

func TestNewIsOffline(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	creds, rec := &counter{}, &recorder{}
	for _, source := range []rudy.Source{g.source(), childSource(g.source())} {
		source.Runtime.Credentials, source.Runtime.Observer = creds, rec
		newClient(t, source)
	}
	long := childSource(g.source())
	long.Corgi.ExternalProjectID = "Az09_.-" + strings.Repeat("a", 121)
	newClient(t, long)
	if n := len(g.requests()); n != 0 || creds.count() != 0 || len(rec.got) != 0 {
		t.Errorf("New：請求 %d、取憑證 %d、觀測 %d，均應為 0", n, creds.count(), len(rec.got))
	}
}

func TestNewInvalidConfig(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	cases := map[string]func(*rudy.Source){
		"模型來源": func(s *rudy.Source) {
			s.Kind, s.Corgi, s.Model, s.Protocol = rudy.SourceModel, nil, "m", rudy.ChatCompletions
		},
		"Agent 來源":   func(s *rudy.Source) { s.Kind, s.Corgi = rudy.SourceAgent, nil },
		"缺憑證參照":      func(s *rudy.Source) { s.CredentialRef = "" },
		"缺解析器":       func(s *rudy.Source) { s.Runtime.Credentials = nil },
		"缺 Corgi 設定": func(s *rudy.Source) { s.Corgi = nil },
		"重試次數為負":     func(s *rudy.Source) { s.MaxReadRetries = ptr(-1) },
		"同時指定專案與母專案": func(s *rudy.Source) { s.Corgi.ParentProjectID = parent },
	}
	for _, bad := range []string{".", "..", "a/b", `a\b`} {
		cases["專案 "+bad] = func(s *rudy.Source) { s.Corgi.ProjectID = bad }
		cases["別名 "+bad] = func(s *rudy.Source) { s.Corgi.Alias = bad }
		cases["母專案 "+bad] = func(s *rudy.Source) {
			s.Corgi = &rudy.CorgiConfig{ParentProjectID: bad, ExternalProjectID: external, Alias: alias}
		}
	}
	for _, bad := range []string{"a b", "a/b", "a:b", "識別碼", strings.Repeat("a", 129)} {
		cases["外部識別碼 "+bad] = func(s *rudy.Source) {
			s.Corgi = &rudy.CorgiConfig{ParentProjectID: parent, ExternalProjectID: bad, Alias: alias}
		}
	}
	for name, mutate := range cases {
		source := g.source()
		mutate(&source)
		if _, err := corgi.New(source); !errors.Is(err, rudy.InvalidConfig) {
			t.Errorf("%s：%v，應為 InvalidConfig", name, err)
		}
	}
	// 其餘沿用 Source.Validate 的分類。
	source := g.source()
	source.Network = rudy.NetworkPolicy{}
	expected := source.Validate()
	var kind rudy.ErrorKind
	if !errors.As(expected, &kind) {
		t.Fatalf("前提：Validate 應回分類，得到 %v", expected)
	}
	if _, err := corgi.New(source); !errors.Is(err, kind) {
		t.Errorf("未核准端點：%v，應為 %v", err, kind)
	}
}

// 所有請求保留部署前綴，企業金鑰只放指定標頭，整次操作使用同一份憑證。
func TestRequestShapeAndCredential(t *testing.T) {
	t.Parallel()
	for _, header := range []string{"", "X-Synthetic-Key"} {
		g := newGateway(t)
		creds := &counter{}
		source := childSource(g.source())
		source.APIKeyHeader, source.Runtime.Credentials = header, creds
		g.existing(okSub())
		c := newClient(t, source)
		seen := 0
		for i, name := range []string{"resolve", "discover"} {
			var err error
			if name == "resolve" {
				_, err = c.Resolve(t.Context())
			} else {
				_, err = c.Discover(t.Context())
			}
			if err != nil {
				t.Fatalf("%s：%v", name, err)
			}
			if creds.count() != i+1 {
				t.Errorf("%s 後取憑證 %d 次，應為 %d", name, creds.count(), i+1)
			}
			token := secretKey + "-" + string(rune('1'+i))
			for _, h := range g.requests()[seen:] {
				if !strings.HasPrefix(h.path, basePath+"/v1/") || h.op == opOther {
					t.Errorf("路徑 %s 未保留部署前綴與 /v1", h.path)
				}
				got := h.token()
				if header != "" {
					if h.header.Get("Authorization") != "" {
						t.Errorf("%s 不應送 Authorization", h.op)
					}
					got = strings.TrimPrefix(h.header.Get(header), "Bearer ")
				}
				// 公鑰端點不核對憑證，有送才比對。
				if got != token && (h.op != opKeys || got != "") {
					t.Errorf("%s 的憑證 %q，應為本次操作的 %q", h.op, got, token)
				}
			}
			seen = len(g.requests())
		}
	}
}

func TestCredentialFailure(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	source := childSource(g.source())
	source.Runtime.Credentials = &counter{err: errors.New(secretEcho)}
	c := newClient(t, source)
	for _, o := range operations {
		err := o.run(t.Context(), c)
		if !errors.Is(err, rudy.AuthenticationFailed) || unknown(err) {
			t.Errorf("%s：%v，應為 AuthenticationFailed 且結果明確", o.name, err)
		}
	}
	if n := len(g.requests()); n != 0 {
		t.Errorf("取不到憑證仍送出 %d 個請求", n)
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	t.Parallel()
	var followed atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Add(1) }))
	t.Cleanup(other.Close)
	g := newGateway(t)
	g.set(opList, func(h *hit) { http.Redirect(h.w, h.r, other.URL+"/x", http.StatusTemporaryRedirect) })
	source := noRetry(g.source())
	source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, other.URL)
	if _, err := newClient(t, source).Discover(t.Context()); err == nil || followed.Load() != 0 {
		t.Errorf("重新導向：錯誤 %v、跟隨 %d 次", err, followed.Load())
	}
}

func TestCheckConnection(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	c := newClient(t, server.Source())
	if err := c.CheckConnection(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := server.Count(rudytest.ListAgents); n != 1 || len(server.Requests()) != n {
		t.Errorf("既有專案應只讀目錄：%v", server.Requests())
	}
	server.Fail(rudytest.ListAgents, rudytest.Forbidden())
	want(t, c.CheckConnection(t.Context()), rudy.PermissionDenied)

	sub := rudytest.NewCorgi(t)
	c = newClient(t, childSource(sub.Source()))
	if err := c.CheckConnection(t.Context()); err != nil {
		t.Errorf("子專案尚未建立不視為失敗：%v", err)
	}
	if _, err := newClient(t, childSource(sub.Source())).EnsureSubproject(t.Context(), ensureReq); err != nil {
		t.Fatal(err)
	}
	before := len(sub.Requests())
	if err := c.CheckConnection(t.Context()); err != nil {
		t.Fatal(err)
	}
	added := sub.Requests()[before:]
	if len(added) != 1 || added[0].Operation != rudytest.ListSubprojects || !strings.HasPrefix(added[0].Path, "/v1/projects/"+parent+"/") {
		t.Errorf("子專案設定只在母專案下查找：%v", added)
	}
	if len(sub.Subprojects()) != 1 || sub.Count(rudytest.CreateSubproject) != 1 {
		t.Error("CheckConnection 不可建立子專案")
	}
	sub.Revoke()
	want(t, c.CheckConnection(context.Background()), rudy.AuthenticationFailed)
}
