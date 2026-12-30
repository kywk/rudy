// Package transport 建立綁定單一來源的 HTTP 用戶端。
package transport

import (
	"context"
	"crypto/tls"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/transport/policy"
)

// 未設定 MaxResponseBytes 時的上限，以解壓後的位元組計算。
const (
	defaultLimit       = 32 << 20
	defaultStreamLimit = 256 << 20
)

type streamingKey struct{}

// Streaming 標示以此 context 送出的請求要求事件串流。回應確實是成功的事件串流時才採用較寬的上限，
// 未標示的請求不因回應自稱串流而放寬。
func Streaming(ctx context.Context) context.Context {
	return context.WithValue(ctx, streamingKey{}, true)
}

type client struct {
	endpoint, proxy *url.URL
	allow           []string
	pin             netip.Addr // 零值時查 DNS。
	headers         http.Header
	ref, key        string
	resolver        rudy.CredentialResolver
	base            *http.Transport
	timeout         time.Duration
	limit           int64 // 零值採預設，負數不限制。
}

// New 不查 DNS 或讀取憑證。跨來源操作必須另建用戶端。
func New(s rudy.Source) (*http.Client, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	c := &client{endpoint: policy.URL(s.Endpoint), proxy: policy.URL(s.Network.ProxyURL),
		allow: slices.Clone(s.Network.Allowlist), headers: s.Network.Headers.Clone(),
		ref: s.CredentialRef, key: s.APIKeyHeader, resolver: s.Runtime.Credentials, timeout: s.Timeouts.Connect, limit: s.Network.MaxResponseBytes}
	if s.Network.PinnedAddress != "" {
		c.pin = netip.MustParseAddr(s.Network.PinnedAddress) // Validate 已核對。
	}
	if c.timeout == 0 {
		c.timeout = 10 * time.Second
	}
	if c.ref != "" && c.resolver == nil {
		return nil, &rudy.Error{Kind: rudy.InvalidConfig, Reason: "CredentialRef requires Runtime.Credentials"}
	}

	// 僅取用不改變路由、TLS 信任或重送行為的欄位。禁止 HTTP/2 自動重試及重用失效連線。
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	c.base = &http.Transport{Protocols: protocols, DisableKeepAlives: true, TLSHandshakeTimeout: c.timeout,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: s.Runtime.RootCAs, ServerName: c.endpoint.Hostname()}}
	if cert := s.Runtime.ClientCertificate; cert != nil {
		c.base.TLSClientConfig.Certificates = []tls.Certificate{*cert}
	}
	if t := s.Runtime.Transport; t != nil {
		c.base.DisableCompression = t.DisableCompression
		c.base.MaxResponseHeaderBytes = t.MaxResponseHeaderBytes
		c.base.ResponseHeaderTimeout = t.ResponseHeaderTimeout
		c.base.ExpectContinueTimeout = t.ExpectContinueTimeout
		c.base.ReadBufferSize = t.ReadBufferSize
		c.base.WriteBufferSize = t.WriteBufferSize
	}
	return &http.Client{Transport: c, CheckRedirect: func(*http.Request, []*http.Request) error { return rudy.EndpointDenied }}, nil
}

// HTTP 例外僅涵蓋核准的基底路徑及其子路徑。
func (c *client) permits(req *http.Request) bool {
	u := req.URL
	if u == nil || u.Scheme != c.endpoint.Scheme || u.Host != c.endpoint.Host || u.User != nil || u.Opaque != "" ||
		req.Host != "" && req.Host != u.Host || req.Method == http.MethodConnect {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if strings.ContainsAny(u.Path, "%\\") {
		return false
	}
	base := path.Clean("/" + c.endpoint.Path)
	target := path.Clean("/" + u.Path)
	return base == "/" || target == base || strings.HasPrefix(target, base+"/")
}

func (c *client) RoundTrip(req *http.Request) (*http.Response, error) {
	handedOff := false
	defer func() {
		if !handedOff && req.Body != nil {
			req.Body.Close()
		}
	}()
	if !c.permits(req) {
		return nil, rudy.EndpointDenied
	}

	ctx, cancel := context.WithTimeout(req.Context(), c.timeout)
	defer cancel()
	var target []string
	var err error
	if c.pin.IsValid() {
		target, err = pinned(c.endpoint, []netip.Addr{c.pin}, c.allow)
	} else {
		target, err = resolve(ctx, c.endpoint, c.allow)
	}
	if err != nil {
		return nil, err
	}
	var proxy []string
	if c.proxy != nil {
		proxy, err = resolve(ctx, c.proxy, c.allow)
		if err != nil {
			return nil, err
		}
	}

	r := req.Clone(req.Context())
	r.GetBody = nil
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	for k, v := range c.headers {
		r.Header[http.CanonicalHeaderKey(k)] = slices.Clone(v)
	}
	if c.ref != "" {
		value, err := c.resolver.Resolve(ctx, c.ref)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || strings.TrimSpace(value) == "" || !policy.Value(value) {
			return nil, rudy.AuthenticationFailed
		}
		if c.key == "" {
			r.Header.Set("Authorization", "Bearer "+value)
		} else {
			r.Header.Set(c.key, value)
		}
	}
	tr := c.base.Clone()
	dial := func(context.Context, string, string) (net.Conn, error) {
		conn, err := c.dial(ctx, target, proxy)
		if err != nil || c.endpoint.Scheme == "http" {
			return conn, err
		}
		secure := tls.Client(conn, tr.TLSClientConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		return secure, nil
	}
	tr.DialContext = dial
	tr.DialTLSContext = dial
	handedOff = true
	resp, err := tr.RoundTrip(r)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		return nil, err
	}
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
		resp.Body.Close()
		return nil, rudy.EndpointDenied
	}
	resp.Request = req
	limit := c.limit
	if limit == 0 {
		limit = defaultLimit
		if req.Context().Value(streamingKey{}) != nil && eventStream(resp) {
			limit = defaultStreamLimit
		}
	}
	if limit > 0 {
		resp.Body = &limited{resp.Body, limit}
	}
	return resp, nil
}

// eventStream 判斷回應是否為成功的事件串流。其他回應會整份讀入記憶體。
func eventStream(resp *http.Response) bool {
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return resp.StatusCode/100 == 2 && media == "text/event-stream"
}

// limited 在本文超過上限時中止讀取。剛好等於上限仍為完整回應。
type limited struct {
	io.ReadCloser
	left int64
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left < 0 {
		return 0, rudy.InvalidResponse
	}
	if int64(len(p)) > l.left { // 不先加一，上限為最大整數時才不會溢位。
		p = p[:l.left+1]
	}
	n, err := l.ReadCloser.Read(p)
	l.left -= int64(n)
	if l.left < 0 {
		return n - 1, rudy.InvalidResponse
	}
	return n, err
}
