package transport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/transport/policy"
)

func source(endpoint string) rudy.Source {
	return rudy.Source{ID: "test", Version: "1", Kind: rudy.SourceAgent, Endpoint: endpoint}
}

func TestAddressPolicy(t *testing.T) {
	u := policy.URL("https://agent.invalid")
	public := netip.MustParseAddr("8.8.8.8")
	private := netip.MustParseAddr("10.1.2.3")
	if addr, err := pinned(u, []netip.Addr{public}, nil); err != nil || !slices.Equal(addr, []string{"8.8.8.8:443"}) {
		t.Fatal(addr, err)
	}
	if _, err := pinned(u, []netip.Addr{public, private}, nil); !errors.Is(err, rudy.EndpointDenied) {
		t.Fatal(err)
	}
	for _, entry := range []string{"agent.invalid", "10.1.2.3", "10.0.0.0/8"} {
		if _, err := pinned(u, []netip.Addr{private}, []string{entry}); err != nil {
			t.Fatal(err)
		}
	}
	for _, ip := range []string{"::ffff:169.254.169.254", "fd00:ec2::254", "100.100.100.200", "224.0.0.1", "::", "fe80::1"} {
		if policy.Address(u, netip.MustParseAddr(ip), []string{"agent.invalid"}) {
			t.Fatal(ip)
		}
	}
}

// localhost 只能連到本機，即使已核准 HTTP 或整個內網網段。
func TestLocalhostStaysLocal(t *testing.T) {
	for _, raw := range []string{"http://localhost", "https://LOCALHOST"} {
		u := policy.URL(raw)
		if _, err := pinned(u, []netip.Addr{netip.MustParseAddr("10.1.2.3")}, []string{"10.0.0.0/8", "localhost"}); !errors.Is(err, rudy.EndpointDenied) {
			t.Error(raw, err)
		}
		if _, err := pinned(u, []netip.Addr{netip.IPv6Loopback(), netip.MustParseAddr("127.0.0.1")}, []string{"localhost"}); err != nil {
			t.Error(raw, err)
		}
	}
}

type counter struct{ calls atomic.Int32 }

func (c *counter) Resolve(context.Context, string) (string, error) {
	c.calls.Add(1)
	return "synthetic", nil
}

func TestPrivateHTTPPath(t *testing.T) {
	s := source("http://127.0.0.1/api")
	s.Network.PrivateHTTPEndpoints = []string{s.Endpoint}
	cl, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"http://127.0.0.1/api2", s.Endpoint + "/%2e%2e/admin"} {
		if _, err := cl.Get(raw); !errors.Is(err, rudy.EndpointDenied) {
			t.Fatal(err)
		}
	}
}

func TestNoReplayOrRedirect(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("missing credential")
		}
		if r.Method == "GET" {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
			return
		}
		io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer server.Close()
	s := source(server.URL)
	resolver := new(counter)
	s.CredentialRef, s.Runtime.Credentials = "ref", resolver
	if _, err := New(s); !errors.Is(err, rudy.EndpointDenied) {
		t.Fatal(err)
	}
	s.Network.PrivateHTTPEndpoints = []string{server.URL}
	client, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get("https://other.invalid"); !errors.Is(err, rudy.EndpointDenied) || resolver.calls.Load() != 0 {
		t.Fatal("unexpected credential lookup")
	}
	if _, err := client.Get(server.URL); !errors.Is(err, rudy.EndpointDenied) {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", server.URL, strings.NewReader("sample"))
	req.Header.Set("Idempotency-Key", "test")
	if _, err := client.Do(req); err == nil || calls.Load() != 2 {
		t.Fatal("unexpected replay or response")
	}
}

func TestProxyTLS(t *testing.T) {
	dest := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Enterprise") != "sample" || r.Header.Get("X-Site") != "test" || r.Header.Get("Accept-Encoding") != "" {
			t.Error("headers")
		}
	}))
	dest.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	dest.StartTLS()
	defer dest.Close()
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != dest.Listener.Addr().String() || r.Header.Get("X-Enterprise") != "" || r.Header.Get("X-Site") != "" {
			t.Error("unsafe CONNECT")
			return
		}
		upstream, err := net.Dial("tcp", r.Host)
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.Close()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		go io.Copy(upstream, conn)
		io.Copy(conn, upstream)
	}))
	defer proxy.Close()
	s := source(dest.URL)
	s.Network.ProxyURL = proxy.URL
	s.Network.Allowlist = []string{"127.0.0.1"}
	s.Network.Headers = http.Header{"X-Site": {"test"}}
	s.APIKeyHeader, s.CredentialRef = "X-Enterprise", "ref"
	s.Runtime.Credentials = rudy.MemoryResolver{"ref": "sample"}
	s.Runtime.Transport = &http.Transport{DisableCompression: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	s.Runtime.ClientCertificate = &dest.TLS.Certificates[0]
	s.Runtime.RootCAs = x509.NewCertPool()
	cl, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Get(s.Endpoint); err == nil {
		t.Fatal("accepted untrusted certificate")
	}
	s.Runtime.RootCAs = x509.NewCertPool()
	s.Runtime.RootCAs.AddCert(dest.Certificate())
	s.Runtime.RootCAs.AddCert(proxy.Certificate())
	cl, err = New(s)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := cl.Get(s.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

// 未設定上限時，只有要求串流且確實收到成功的事件串流才放寬。
func TestDefaultLimit(t *testing.T) {
	var size int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", r.URL.Query().Get("type"))
		if r.URL.Query().Has("status") {
			w.WriteHeader(http.StatusInternalServerError)
		}
		io.CopyN(w, zeros{}, size)
	}))
	defer server.Close()
	for _, test := range []struct {
		name, media string
		streaming   bool
		limit, size int64
		want        int64 // 可讀取的位元組，小於 size 時須回報 InvalidResponse。
	}{
		{"等於一般上限", "application/json", false, 0, defaultLimit, defaultLimit},
		{"偽裝成串流", "text/event-stream", false, 0, defaultLimit + 1, defaultLimit},
		{"等於串流上限", "text/event-stream", true, 0, defaultStreamLimit, defaultStreamLimit},
		{"串流請求的一般回應", "application/json", true, 0, defaultLimit + 1, defaultLimit},
		{"串流請求的錯誤回應", "text/event-stream&status=500", true, 0, defaultLimit + 1, defaultLimit},
		{"正數套用串流", "text/event-stream", true, 10, 11, 10},
		{"不限制", "application/json", false, -1, defaultLimit + 1, defaultLimit + 1},
		{"最大整數", "application/json", false, math.MaxInt64, 10, 10},
	} {
		s := source(server.URL)
		s.Network.PrivateHTTPEndpoints = []string{server.URL}
		s.Network.MaxResponseBytes, size = test.limit, test.size
		client, err := New(s)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		if test.streaming {
			ctx = Streaming(ctx)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"?type="+test.media, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		n, err := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if n != test.want || errors.Is(err, rudy.InvalidResponse) != (test.want < test.size) {
			t.Errorf("%s：讀取 %d，%v", test.name, n, err)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

// 網域無法解析，連得上即表示沒有查 DNS。TLS 仍核對原主機名稱。
func TestPinnedAddress(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, _, _ := net.SplitHostPort(r.Host); r.TLS.ServerName != host {
			t.Errorf("host %s, server name %s", r.Host, r.TLS.ServerName)
		}
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	get := func(host string) error {
		s := source("https://" + host + ":" + port)
		s.Network.PinnedAddress, s.Network.Allowlist = "127.0.0.1", []string{"127.0.0.1"}
		s.Runtime.RootCAs = roots
		client, err := New(s)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Get(s.Endpoint)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	// 測試憑證涵蓋 *.example.com，不涵蓋 agent.invalid。
	if err := get("pinned.example.com"); err != nil {
		t.Fatal(err)
	}
	var mismatch x509.HostnameError
	if err := get("agent.invalid"); !errors.As(err, &mismatch) {
		t.Fatal(err)
	}
}
