// A04：五種協定經完整 Run 的連線組合與反例。
package candidate_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/runner"
)

var routes = []string{"direct", "proxy"}

func (e *env) run(t *testing.T) (rudy.Result, error) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	return runner.Runner{}.Run(ctx, e.source, request(), rudy.RunOptions{})
}

func eachRoute(t *testing.T, kinds []string, f func(*testing.T, *env, *proxy)) {
	for _, protocol := range kinds {
		for _, route := range routes {
			t.Run(protocol+"/"+route, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, protocol)
				var p *proxy
				if route == "proxy" {
					p = e.useProxy(t, "127.0.0.1")
				}
				f(t, e, p)
			})
		}
	}
}

func TestTLSConnection(t *testing.T) {
	eachRoute(t, protocols, func(t *testing.T, e *env, p *proxy) {
		res, err := e.run(t)
		if err != nil || res.Status != rudy.StatusCompleted || string(res.Data) != `{"text":"ok"}` {
			t.Fatalf("%+v, %v", res, err)
		}
		if e.works() != 1 {
			t.Errorf("送件 %d 次", e.works())
		}
		for _, s := range e.requests() {
			public := strings.HasSuffix(s.path, "/jwks.json")
			if !s.clientCert || s.tenant != tenant || (!public && s.auth != "Bearer rudytest-credential") {
				t.Errorf("%s %s：用戶端憑證 %v、標頭 %q、認證 %v", s.method, s.path, s.clientCert, s.tenant, s.auth != "")
			}
		}
		if p == nil {
			return
		}
		headers, targets, certs := p.snapshot()
		if len(targets) == 0 || certs != 0 {
			t.Errorf("代理請求 %d 次，收到用戶端憑證 %d 張", len(targets), certs)
		}
		for i, h := range headers {
			if targets[i] != "CONNECT "+strings.TrimPrefix(e.front, "https://") {
				t.Errorf("代理收到 %q", targets[i])
			}
			if h.Get("Authorization") != "" || h.Get(tenantHeader) != "" {
				t.Errorf("來源標頭出現在代理：%v", h)
			}
		}
	})
}

// 來源的 CA 或用戶端憑證不齊時，任何應用層請求都不能到達來源。
func TestTLSRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*env)
	}{
		{"缺來源CA", func(e *env) { e.source.Runtime.RootCAs = newAuthorityPool(e) }},
		{"缺用戶端憑證", func(e *env) { e.source.Runtime.ClientCertificate = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachRoute(t, protocols, func(t *testing.T, e *env, p *proxy) {
				tc.edit(e)
				if p != nil { // 代理本身仍可信任。
					e.source.Runtime.RootCAs.AddCert(e.proxyCA.cert)
				}
				res, err := e.run(t)
				if err == nil || res.Status == rudy.StatusCompleted {
					t.Errorf("%+v, %v", res, err)
				}
				if n := len(e.requests()); n != 0 {
					t.Errorf("來源收到 %d 個請求", n)
				}
			})
		})
	}
}

// 字面位址在驗證設定時即可拒絕，主機名稱要到解析時才能判定。
// localhost 的解析結果含 ::1，不在只核准 127.0.0.1 的清單內。
func TestProxyNotApproved(t *testing.T) {
	for _, host := range []string{"::1", "localhost"} {
		for _, protocol := range protocols {
			t.Run(host+"/"+protocol, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, protocol)
				p := e.useProxy(t, "::1")
				e.source.Network.ProxyURL = strings.Replace(p.url, "[::1]", bracket(host), 1)
				res, err := e.run(t)
				if !errors.Is(err, rudy.EndpointDenied) || res.Status != rudy.StatusNotSent {
					t.Errorf("%+v, %v", res, err)
				}
				_, targets, _ := p.snapshot()
				if len(targets) != 0 || len(e.requests()) != 0 {
					t.Errorf("代理 %d 次，來源 %d 次", len(targets), len(e.requests()))
				}
			})
		}
	}
}

func bracket(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// 名片與目錄即使簽章正確，也不能把目的地指到未核准位址。
func TestDestinationFromCardOrDirectory(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds []string
		edit  func(*env)
	}{
		{"名片", []string{"a2a_http_json", "a2a_json_rpc", "corgi"}, func(e *env) { e.cardURL = e.evil }},
		{"目錄", []string{"corgi"}, func(e *env) { e.directoryURL = e.evil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachRoute(t, tc.kinds, func(t *testing.T, e *env, p *proxy) {
				tc.edit(e)
				res, err := e.run(t)
				if !errors.Is(err, rudy.EndpointDenied) || res.Status != rudy.StatusNotSent {
					t.Errorf("%+v, %v", res, err)
				}
				wantUntouched(t, e, p)
				if e.works() != 0 {
					t.Errorf("送件 %d 次", e.works())
				}
			})
		})
	}
}

func TestRedirect(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds []string
		at    func(*http.Request) bool
		works int
	}{
		{"送件", protocols, isWork, 1},
		{"名片", []string{"a2a_http_json", "a2a_json_rpc", "corgi"},
			func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/agent-card.json") }, 0},
		{"目錄", []string{"corgi"}, func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/agents/summary") }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachRoute(t, tc.kinds, func(t *testing.T, e *env, p *proxy) {
				e.hook = func(w http.ResponseWriter, r *http.Request) bool {
					if !tc.at(r) {
						return false
					}
					w.Header().Set("Location", e.evil+r.URL.Path)
					w.WriteHeader(http.StatusTemporaryRedirect)
					return true
				}
				res, err := e.run(t)
				if !errors.Is(err, rudy.EndpointDenied) {
					t.Errorf("錯誤 %v", err)
				}
				want := rudy.StatusNotSent
				if tc.works == 1 {
					want = rudy.StatusUnknown
					if !errors.Is(err, rudy.UnknownOutcome) {
						t.Errorf("應附 UnknownOutcome：%v", err)
					}
				}
				if res.Status != want || e.works() != tc.works {
					t.Errorf("狀態 %q，送件 %d 次", res.Status, e.works())
				}
				wantUntouched(t, e, p)
			})
		})
	}
}

func wantUntouched(t *testing.T, e *env, p *proxy) {
	t.Helper()
	if n := e.trap.Load(); n != 0 {
		t.Errorf("未核准位址收到 %d 個連線", n)
	}
	if p == nil {
		return
	}
	_, targets, _ := p.snapshot()
	for _, target := range targets {
		if strings.Contains(target, "[::1]") {
			t.Errorf("代理被要求連到未核准位址：%s", target)
		}
	}
}
