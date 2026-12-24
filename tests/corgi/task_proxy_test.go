// RU-15：把模擬 Gateway 放在反向代理之後，才能改寫它做不到的回應。
package corgi_test

import (
	"bytes"
	"crypto/ed25519"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

// rig 是一個模擬 Gateway，加上可改寫回應的代理。
type rig struct {
	*rudytest.Corgi
	t      *testing.T
	source rudy.Source
	key    ed25519.PrivateKey // 代理另用的簽章金鑰。
	target string             // 模擬 Gateway 的位址。

	mu     sync.Mutex
	on     map[rudytest.Operation]func(*call)
	counts map[rudytest.Operation]int
	tokens map[rudytest.Operation][]string
	refuse bool // 拒絕之後的 CONNECT，請求不會送出。
}

type call struct {
	rig  *rig
	n    int // 同一操作的第幾次，從 1 起算。
	w    http.ResponseWriter
	r    *http.Request
	body []byte
}

func newRig(t *testing.T, replies ...reply) *rig {
	t.Helper()
	g := &rig{Corgi: rudytest.NewCorgi(t), t: t, key: newKey(t), on: map[rudytest.Operation]func(*call){},
		counts: map[rudytest.Operation]int{}, tokens: map[rudytest.Operation][]string{}}
	g.Reply(replies...)
	g.source = g.Source()
	g.target = g.source.Endpoint

	conns := &connListener{ch: make(chan net.Conn), done: make(chan struct{})}
	inner := &http.Server{Handler: http.HandlerFunc(g.handle), ErrorLog: log.New(io.Discard, "", 0)}
	inner.SetKeepAlivesEnabled(false)
	go inner.Serve(conns)
	outer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		refuse := g.refuse
		g.mu.Unlock()
		if r.Method != http.MethodConnect || refuse {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		select {
		case conns.ch <- conn:
		case <-conns.done:
			conn.Close()
		}
	}))
	outer.Config.ErrorLog = log.New(io.Discard, "", 0)
	outer.Start()
	t.Cleanup(func() {
		conns.Close()
		inner.Close()
		outer.Close()
	})
	g.source.Network.ProxyURL = outer.URL
	g.source.Network.PrivateHTTPEndpoints = append(g.source.Network.PrivateHTTPEndpoints, outer.URL)
	return g
}

type connListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *connListener) Addr() net.Addr { return &net.TCPAddr{} }

func operation(r *http.Request) rudytest.Operation {
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/jwks.json"):
		return rudytest.Keys
	case strings.HasSuffix(p, "/agent-card.json"):
		return rudytest.Card
	case strings.HasSuffix(p, "/message:send"):
		return rudytest.Send
	case strings.HasSuffix(p, "/message:stream"):
		return rudytest.Stream
	case strings.HasSuffix(p, ":cancel"):
		return rudytest.Cancel
	case strings.HasSuffix(p, ":subscribe"):
		return rudytest.Subscribe
	case strings.HasSuffix(p, "/http/v1/tasks"):
		return rudytest.Lookup
	case strings.Contains(p, "/http/v1/tasks/"):
		return rudytest.Get
	case strings.Contains(p, "/subprojects"):
		return rudytest.ListSubprojects
	}
	return rudytest.GetAgent
}

func (g *rig) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	op := operation(r)
	g.mu.Lock()
	g.counts[op]++
	c := &call{rig: g, n: g.counts[op], w: w, r: r, body: body}
	g.tokens[op] = append(g.tokens[op], strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	f := g.on[op]
	g.mu.Unlock()
	if f == nil {
		c.pass()
		return
	}
	f(c)
}

func (g *rig) set(op rudytest.Operation, f func(*call)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.on[op] = f
}

func (g *rig) setRefuse() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refuse = true
}

func (g *rig) sentTokens(op rudytest.Operation) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.tokens[op])
}

// forward 轉給模擬 Gateway。合成的輪替憑證換成它接受的那一份。
func (c *call) forward() (int, http.Header, []byte, error) {
	out, err := http.NewRequestWithContext(c.r.Context(), c.r.Method, c.rig.target+c.r.URL.RequestURI(), bytes.NewReader(c.body))
	if err != nil {
		return 0, nil, nil, err
	}
	out.Header = c.r.Header.Clone()
	if strings.HasPrefix(out.Header.Get("Authorization"), "Bearer "+secretKey) {
		out.Header.Set("Authorization", "Bearer "+upstreamKey)
	}
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(out)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, body, err
}

func (c *call) write(status int, header http.Header, body []byte) {
	maps.Copy(c.w.Header(), header)
	c.w.Header().Del("Content-Length")
	c.w.WriteHeader(status)
	c.w.Write(body)
}

// send 以指定狀態與本文回覆，不經模擬 Gateway。
func (c *call) send(status int, contentType, body string) {
	c.write(status, http.Header{"Content-Type": {contentType}}, []byte(body))
}

// abort 不回覆或在送出部分本文後中斷連線。
func abortCall() { panic(http.ErrAbortHandler) }

func (c *call) hang() {
	c.w.(http.Flusher).Flush()
	select {
	case <-c.r.Context().Done():
	case <-time.After(3 * time.Second):
	}
	abortCall()
}

func (c *call) pass() { c.edit(nil) }

// edit 轉送後改寫本文。模擬 Gateway 中斷時，代理也中斷。
func (c *call) edit(f func(http.Header, []byte) []byte) {
	status, header, body, err := c.forward()
	if status == 0 {
		abortCall()
	}
	if err == nil && f != nil && status == http.StatusOK {
		body = f(header, body)
	}
	c.write(status, header, body)
	if err != nil {
		c.w.(http.Flusher).Flush()
		abortCall()
	}
}
