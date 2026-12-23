package probe

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
)

// 所有請求只進入此傳輸替身，不接觸網路或實際模型。
type fixture struct {
	t             *testing.T
	path, payload string
	code, calls   int
	brokenSSE     bool
}

func (f *fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	f.calls++
	if r.Method != "POST" || r.URL.Host != "probe.invalid" || r.URL.Path != f.path {
		f.t.Fatalf("unexpected request %s %s", r.Method, r.URL)
	}
	typ := "application/json"
	payload := f.payload
	if r.URL.Path == "/rpc" {
		var req struct{ ID, Method string }
		method := "SendMessage"
		if f.brokenSSE {
			method = "SendStreamingMessage"
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != method || req.ID == "" {
			f.t.Fatal("RPC envelope")
		}
		if f.code == 200 {
			id, _ := json.Marshal(req.ID)
			payload = `{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + payload + "}"
		}
	}
	var body io.Reader = strings.NewReader(payload)
	if f.brokenSSE {
		typ = "text/event-stream"
		body = io.MultiReader(strings.NewReader("data: "+payload+"\n\n"), iotest.ErrReader(io.ErrUnexpectedEOF))
	}
	return &http.Response{StatusCode: f.code, Request: r, Header: http.Header{"Content-Type": {typ}}, Body: io.NopCloser(body)}, nil
}

func (f *fixture) count(want int) {
	f.t.Helper()
	if f.calls != want {
		f.t.Fatalf("POST=%d, want %d", f.calls, want)
	}
	f.calls = 0
}
