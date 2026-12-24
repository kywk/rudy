// 模擬服務只有本機 HTTP，這裡在前面架 TLS 前端與 HTTPS 代理。憑證與金鑰即時產生。
package candidate_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

const (
	tenantHeader = "X-Synthetic-Tenant"
	tenant       = "synthetic-tenant"
)

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func certificate(t *testing.T, template, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (tls.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	template.SerialNumber, template.Subject = serial, pkix.Name{CommonName: "synthetic-" + serial.String()}
	template.NotBefore, template.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	if parent == nil {
		parent, parentKey = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, key
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	pair, key := certificate(t, &x509.Certificate{IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil, nil)
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return authority{cert, key, pool}
}

func (a authority) issue(t *testing.T, usage x509.ExtKeyUsage) tls.Certificate {
	pair, _ := certificate(t, &x509.Certificate{ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature,
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}}, a.cert, a.key)
	return pair
}

// serve 啟動 TLS 伺服器。loopback 為 "::1" 時代表未核准的位址。
func serve(t *testing.T, loopback string, config *tls.Config, handler http.Handler) *httptest.Server {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(loopback, "0"))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(handler)
	s.Listener.Close()
	s.Listener, s.TLS = l, config
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return s
}

// counted 回傳 ::1 上的端點與它收到的連線數。
func counted(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	n := &atomic.Int32{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			c.Close()
		}
	}()
	return "https://" + l.Addr().String(), n
}

type seen struct {
	path, method, auth, tenant string
	clientCert, work           bool
}

type env struct {
	mock       *rudytest.Server
	source     rudy.Source
	front      string // TLS 前端的位址。
	serverCA   authority
	proxyCA    authority
	clientCert tls.Certificate
	key        ed25519.PrivateKey // 重簽名片用。

	// 以下由案例改寫前端行為。
	cardURL      string // 名片內的介面改指此處。
	directoryURL string // Corgi 目錄改指此處。
	hook         func(http.ResponseWriter, *http.Request) bool

	mu   sync.Mutex
	got  []seen
	trap *atomic.Int32
	evil string
}

func isWork(r *http.Request) bool {
	p := r.URL.Path
	return r.Method == http.MethodPost && (strings.HasSuffix(p, "/chat/completions") || strings.HasSuffix(p, "/responses") ||
		strings.HasSuffix(p, "/message:send") || strings.HasSuffix(p, "/message:stream") || p == "/a2a")
}

var protocols = []string{"chat_completions", "responses", "a2a_http_json", "a2a_json_rpc", "corgi"}

func newEnv(t *testing.T, protocol string) *env {
	t.Helper()
	e := &env{serverCA: newAuthority(t), proxyCA: newAuthority(t)}
	e.clientCert = e.serverCA.issue(t, x509.ExtKeyUsageClientAuth)
	_, e.key, _ = ed25519.GenerateKey(rand.Reader)
	e.evil, e.trap = counted(t)
	result := []byte(`{"text":"ok"}`)
	switch p := rudy.Protocol(protocol); p {
	case rudy.ChatCompletions, rudy.Responses:
		m := rudytest.NewModel(t, p)
		m.Reply(rudytest.ModelReply{Text: string(result)})
		e.mock, e.source = m.Server, m.Source()
	case rudy.A2AHTTPJSON, rudy.A2AJSONRPC:
		a := rudytest.NewAgent(t, p)
		a.Reply(rudytest.TaskReply{Data: result})
		e.mock, e.source = a.Server, a.Source()
	default:
		c := rudytest.NewCorgi(t)
		c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Data: result}})
		e.mock, e.source = c.Server, c.Source()
	}
	mockBase := e.source.Endpoint
	if i := strings.Index(mockBase[len("http://"):], "/"); i >= 0 {
		mockBase = mockBase[:len("http://")+i]
	}
	clients := x509.NewCertPool()
	clients.AddCert(e.serverCA.cert)
	front := serve(t, "127.0.0.1", &tls.Config{Certificates: []tls.Certificate{e.serverCA.issue(t, x509.ExtKeyUsageServerAuth)},
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.forward(t, mockBase, w, r) }))
	e.front = front.URL
	e.source.Endpoint = e.front + strings.TrimPrefix(e.source.Endpoint, mockBase)
	e.source.Network = rudy.NetworkPolicy{Allowlist: []string{"127.0.0.1"}, Headers: http.Header{tenantHeader: {tenant}}}
	e.source.Runtime.RootCAs = e.serverCA.pool.Clone()
	e.source.Runtime.ClientCertificate = &e.clientCert
	if e.source.Kind == rudy.SourceAgent {
		der, err := x509.MarshalPKIXPublicKey(e.key.Public())
		if err != nil {
			t.Fatal(err)
		}
		e.source.CardTrust.SigningKeyRef = "card"
		e.source.Runtime.Credentials = rudy.MemoryResolver{e.source.CredentialRef: "rudytest-credential",
			"card": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}
	}
	return e
}

func (e *env) forward(t *testing.T, mockBase string, w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	e.got = append(e.got, seen{r.URL.Path, r.Method, r.Header.Get("Authorization"), r.Header.Get(tenantHeader),
		len(r.TLS.PeerCertificates) > 0, isWork(r)})
	e.mu.Unlock()
	if e.hook != nil && e.hook(w, r) {
		return
	}
	body, _ := io.ReadAll(r.Body)
	out, _ := http.NewRequestWithContext(r.Context(), r.Method, mockBase+r.URL.RequestURI(), bytes.NewReader(body))
	out.Header = r.Header.Clone()
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(out)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(resp.Body)
	switch {
	case strings.HasSuffix(r.URL.Path, "/agent-card.json") && resp.StatusCode == http.StatusOK:
		reply = e.resign(t, reply, mockBase)
	case strings.HasSuffix(r.URL.Path, "/jwks.json"):
		reply = e.addKey(t, reply)
	case e.directoryURL != "" && strings.Contains(r.URL.Path, "/agents/") && strings.Count(r.URL.Path, "/") == 5:
		reply = bytes.ReplaceAll(reply, []byte(mockBase), []byte(e.directoryURL))
	default:
		reply = bytes.ReplaceAll(reply, []byte(mockBase), []byte(e.front))
	}
	for name, values := range resp.Header {
		if name != "Content-Length" {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(resp.StatusCode)
	w.Write(reply)
}

func (e *env) resign(t *testing.T, raw []byte, mockBase string) []byte {
	target := e.front
	if e.cardURL != "" {
		target = e.cardURL
	}
	var card sdk.AgentCard
	if err := json.Unmarshal(bytes.ReplaceAll(raw, []byte(mockBase), []byte(target)), &card); err != nil {
		t.Error(err)
		return nil
	}
	card.Signatures = nil
	unsigned, _ := json.Marshal(card)
	signer, err := a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: e.key, KeyID: "front-key"})
	if err != nil {
		t.Error(err)
		return nil
	}
	signature, err := signer.Sign(context.Background(), unsigned)
	if err != nil {
		t.Error(err)
		return nil
	}
	card.Signatures = []sdk.AgentCardSignature{*signature}
	signed, _ := json.Marshal(card)
	return signed
}

// addKey 保留回條金鑰，另加名片金鑰。
func (e *env) addKey(t *testing.T, raw []byte) []byte {
	var set struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Error(err)
	}
	set.Keys = append(set.Keys, map[string]any{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig", "kid": "front-key",
		"x": base64.RawURLEncoding.EncodeToString(e.key.Public().(ed25519.PublicKey))})
	out, _ := json.Marshal(set)
	return out
}

func (e *env) requests() []seen {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]seen(nil), e.got...)
}

func (e *env) works() (n int) {
	for _, s := range e.requests() {
		if s.work {
			n++
		}
	}
	return n
}

type proxy struct {
	url string

	mu      sync.Mutex
	headers []http.Header
	targets []string
	certs   int
}

// useProxy 讓來源改經 HTTPS 代理。代理由另一個 CA 簽發，並要求看看用戶端有沒有憑證。
func (e *env) useProxy(t *testing.T, loopback string) *proxy {
	t.Helper()
	p := &proxy{}
	s := serve(t, loopback, &tls.Config{Certificates: []tls.Certificate{e.proxyCA.issue(t, x509.ExtKeyUsageServerAuth)},
		ClientAuth: tls.RequestClientCert}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.headers = append(p.headers, r.Header.Clone())
		p.targets = append(p.targets, r.Method+" "+r.Host)
		p.certs += len(r.TLS.PeerCertificates)
		p.mu.Unlock()
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer up.Close()
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() { io.Copy(up, bufio.NewReader(rw)); up.Close() }()
		io.Copy(conn, up)
	}))
	p.url = s.URL
	e.source.Network.ProxyURL = p.url
	cert, err := x509.ParseCertificate(e.proxyCA.cert.Raw)
	if err != nil {
		t.Fatal(err)
	}
	e.source.Runtime.RootCAs.AddCert(cert)
	return p
}

func (p *proxy) snapshot() ([]http.Header, []string, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]http.Header(nil), p.headers...), append([]string(nil), p.targets...), p.certs
}

func itoa(n int) string { return strconv.Itoa(n) }

// newAuthorityPool 是不含來源 CA 的信任清單。
func newAuthorityPool(e *env) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(e.proxyCA.cert)
	return pool
}
