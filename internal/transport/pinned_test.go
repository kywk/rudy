package transport_test

import (
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/model"
)

// v0.1.1：PinnedAddress 在三種管道與名片取得都生效，含代理 CONNECT 與內網 HTTP。
// 來源主機使用 .invalid，只要查了 DNS 就會失敗。
func TestPinnedChannels(t *testing.T) {
	for _, secure := range []bool{false, true} {
		for _, proxied := range []bool{false, true} {
			name := map[bool]string{false: "http", true: "https"}[secure] + map[bool]string{false: "-direct", true: "-proxy"}[proxied]
			t.Run(name, func(t *testing.T) {
				var mu sync.Mutex
				var paths, connects []string
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					paths = append(paths, r.URL.Path)
					mu.Unlock()
					w.WriteHeader(http.StatusTeapot)
				}))
				if secure {
					server.StartTLS()
				} else {
					server.Start()
				}
				defer server.Close()
				_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
				// 測試憑證涵蓋 *.example.com；HTTPS 仍須以此主機名稱通過驗證。
				host := "agent.invalid"
				if secure {
					host = "pinned.example.com"
				}
				scheme := map[bool]string{false: "http", true: "https"}[secure]
				endpoint := scheme + "://" + host + ":" + port + "/base"
				policy := rudy.NetworkPolicy{PinnedAddress: "127.0.0.1", Allowlist: []string{"127.0.0.1"}}
				if !secure {
					policy.PrivateHTTPEndpoints = []string{endpoint, scheme + "://" + host + ":" + port + "/.well-known/agent-card.json", endpoint + "/.well-known/agent-card.json"}
				}
				if proxied {
					proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						mu.Lock()
						connects = append(connects, r.Method+" "+r.Host)
						mu.Unlock()
						upstream, err := net.Dial("tcp", r.Host)
						if err != nil {
							w.WriteHeader(http.StatusBadGateway)
							return
						}
						conn, _, _ := w.(http.Hijacker).Hijack()
						io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
						go func() { io.Copy(upstream, conn); upstream.Close() }()
						io.Copy(conn, upstream)
						conn.Close()
					}))
					t.Cleanup(proxy.Close)
					policy.ProxyURL = proxy.URL
					policy.PrivateHTTPEndpoints = append(policy.PrivateHTTPEndpoints, proxy.URL)
				}
				runtime := rudy.Runtime{Credentials: rudy.MemoryResolver{"ref": "synthetic"}}
				if secure {
					runtime.RootCAs = x509.NewCertPool()
					runtime.RootCAs.AddCert(server.Certificate())
				}
				source := func(kind rudy.SourceKind) rudy.Source {
					return rudy.Source{ID: "s", Version: "1", Kind: kind, Endpoint: endpoint, CredentialRef: "ref", Network: policy, Runtime: runtime}
				}
				m := source(rudy.SourceModel)
				m.Model, m.Protocol = "synthetic", rudy.ChatCompletions
				a := source(rudy.SourceAgent)
				a.Protocol = rudy.A2AHTTPJSON
				c := source(rudy.SourceCorgi)
				c.Corgi = &rudy.CorgiConfig{ProjectID: "project-1", Alias: "summary"}

				mc, err := model.New(m)
				if err != nil {
					t.Fatal(err)
				}
				ac, err := agent.New(a)
				if err != nil {
					t.Fatal(err)
				}
				cc, err := corgi.New(c)
				if err != nil {
					t.Fatal(err)
				}
				for channel, call := range map[string]func() error{
					"model": func() error {
						return mc.CheckConnection(t.Context())
					},
					"agent-card": func() error { return ac.CheckConnection(t.Context()) },
					"corgi":      func() error { return cc.CheckConnection(t.Context()) },
				} {
					mu.Lock()
					before := len(paths)
					mu.Unlock()
					err := call()
					mu.Lock()
					reached := len(paths) > before
					mu.Unlock()
					if !reached {
						t.Errorf("%s 沒有連到固定位址：%v", channel, err)
					}
				}
				if proxied {
					if len(connects) == 0 {
						t.Fatal("沒有經過代理")
					}
					for _, got := range connects {
						if got != "CONNECT 127.0.0.1:"+port {
							t.Errorf("CONNECT 目的地 %q", got)
						}
					}
				}
			})
		}
	}
}

// 未核准與禁用位址拒絕；內網 HTTP 的固定位址必須是內網。
func TestPinnedRejected(t *testing.T) {
	for name, test := range map[string]struct {
		endpoint, pin  string
		allow, private []string
		ok             bool
	}{
		"public-https":          {"https://a.invalid", "8.8.8.8", nil, nil, true},
		"private-unapproved":    {"https://a.invalid", "127.0.0.1", nil, nil, false},
		"cidr":                  {"https://a.invalid", "10.0.0.5", []string{"10.0.0.0/8"}, nil, true},
		"cidr-outside":          {"https://a.invalid", "192.168.0.5", []string{"10.0.0.0/8"}, nil, false},
		"mapped-metadata":       {"https://a.invalid", "::ffff:169.254.169.254", []string{"a.invalid"}, nil, false},
		"cloud-metadata-v6":     {"https://a.invalid", "fd00:ec2::254", []string{"a.invalid"}, nil, false},
		"unspecified":           {"https://a.invalid", "0.0.0.0", []string{"a.invalid"}, nil, false},
		"cgnat":                 {"https://a.invalid", "100.64.0.1", []string{"a.invalid"}, nil, false},
		"http-public-pin":       {"http://a.invalid", "8.8.8.8", nil, []string{"http://a.invalid"}, false},
		"http-private-no-allow": {"http://a.invalid", "10.0.0.5", nil, []string{"http://a.invalid"}, true},
		"http-no-exception":     {"http://a.invalid", "10.0.0.5", []string{"10.0.0.5"}, nil, false},
		"literal-other-pin":     {"https://10.0.0.1", "10.0.0.2", []string{"10.0.0.0/8"}, nil, false},
		"localhost-public-pin":  {"https://LOCALHOST", "8.8.8.8", []string{"localhost"}, nil, false},
	} {
		s := rudy.Source{ID: "s", Version: "1", Kind: rudy.SourceAgent, Endpoint: test.endpoint,
			Network: rudy.NetworkPolicy{PinnedAddress: test.pin, Allowlist: test.allow, PrivateHTTPEndpoints: test.private}}
		if err := s.Validate(); (err == nil) != test.ok || !test.ok && !errors.Is(err, rudy.EndpointDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
