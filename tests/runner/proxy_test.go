// 模擬服務做不到的回應，由代理改寫。
package runner_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kywk/rudy/rudytest"
)

// call 是經過代理的一次請求。
type call struct {
	n      int // 同一路徑的第幾次，從 1 起算。
	w      http.ResponseWriter
	r      *http.Request
	body   []byte
	target string
}

func (c *call) is(suffix string) bool { return strings.HasSuffix(c.r.URL.Path, suffix) }

// taskGet 是查件，不含訂閱與取消。
func (c *call) taskGet() bool {
	return c.r.Method == http.MethodGet && strings.Contains(c.r.URL.Path, "/tasks/") && !strings.Contains(c.r.URL.Path, ":")
}

func (c *call) forward() *http.Response {
	out, err := http.NewRequestWithContext(c.r.Context(), c.r.Method, c.target+c.r.URL.RequestURI(), bytes.NewReader(c.body))
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	out.Header = c.r.Header.Clone()
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(out)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	return resp
}

func (c *call) pass() { c.edit(nil) }

func (c *call) edit(f func([]byte) []byte) {
	resp := c.forward()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err == nil && f != nil && resp.StatusCode == http.StatusOK {
		body = f(body)
	}
	maps.Copy(c.w.Header(), resp.Header)
	c.w.Header().Del("Content-Length")
	c.w.WriteHeader(resp.StatusCode)
	c.w.Write(body)
	if err != nil {
		c.w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
}

func (c *call) send(status int, body string) {
	c.w.Header().Set("Content-Type", "application/json")
	c.w.WriteHeader(status)
	io.WriteString(c.w, body)
}

// stall 轉送串流的第一筆事件後停住，直到用戶端中斷。
func (c *call) stall() {
	resp := c.forward()
	defer resp.Body.Close()
	var event []byte
	buf := make([]byte, 1)
	for !bytes.HasSuffix(event, []byte("\n\n")) {
		if _, err := resp.Body.Read(buf); err != nil {
			break
		}
		event = append(event, buf[0])
	}
	maps.Copy(c.w.Header(), resp.Header)
	c.w.WriteHeader(resp.StatusCode)
	c.w.Write(event)
	c.w.(http.Flusher).Flush()
	<-c.r.Context().Done()
	panic(http.ErrAbortHandler)
}

// stallStream 讓串流送出首筆事件後停住。模擬服務同時中斷該串流，任務才不會自行完成。
func (m *mock) stallStream(t *testing.T) {
	t.Helper()
	m.Fail(rudytest.Stream, rudytest.Interrupt(1))
	m.intercept(t, func(c *call) {
		if c.is("message:stream") {
			c.stall()
		}
		c.pass()
	})
}

// intercept 讓模擬來源的請求先經過 f。以 CONNECT 代理接手，端點網址維持不變。
func (m *mock) intercept(t *testing.T, f func(*call)) {
	t.Helper()
	var mu sync.Mutex
	seen := map[string]int{}
	target := "http://" + strings.SplitN(strings.TrimPrefix(m.source.Endpoint, "http://"), "/", 2)[0]
	conns := &connListener{ch: make(chan net.Conn), done: make(chan struct{})}
	inner := &http.Server{ErrorLog: log.New(io.Discard, "", 0), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen[r.URL.Path]++
		c := &call{n: seen[r.URL.Path], w: w, r: r, body: body, target: target}
		mu.Unlock()
		f(c)
	})}
	inner.SetKeepAlivesEnabled(false)
	go inner.Serve(conns)
	outer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	outer.Start()
	t.Cleanup(func() {
		conns.Close()
		inner.Close()
		outer.CloseClientConnections()
		outer.Close()
	})
	m.source.Network.ProxyURL = outer.URL
	m.source.Network.PrivateHTTPEndpoints = append(m.source.Network.PrivateHTTPEndpoints, outer.URL)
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

// editJSON 改寫 JSON 物件。
func editJSON(f func(map[string]any)) func([]byte) []byte {
	return func(body []byte) []byte {
		var doc map[string]any
		d := json.NewDecoder(bytes.NewReader(body))
		d.UseNumber()
		if d.Decode(&doc) != nil {
			return body
		}
		f(doc)
		out, _ := json.Marshal(doc)
		return out
	}
}
