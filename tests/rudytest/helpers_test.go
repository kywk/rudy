package rudytest_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// 原始請求不重用連線，避免 net/http 自動重送打亂請求次數。
// 以 RST 關閉，重複執行時才不會因 TIME_WAIT 耗盡本機臨時埠。
var rawClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: dialNoLinger}}

func dialNoLinger(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	return conn, err
}

func testCtx(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func shortCtx(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}

func ptr[T any](v T) *T { return &v }

// noRetry 停用唯讀操作的自動重試，請求次數才能精確斷言。
func noRetry(s rudy.Source) rudy.Source {
	s.MaxReadRetries = ptr(0)
	return s
}

func wantKind(t testing.TB, err error, kind rudy.ErrorKind) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Errorf("錯誤 = %v，要求 %v", err, kind)
	}
}

func credential(t testing.TB, src rudy.Source) string {
	t.Helper()
	if src.Runtime.Credentials == nil {
		t.Fatal("Source 沒有憑證解析器")
	}
	value, err := src.Runtime.Credentials.Resolve(context.Background(), src.CredentialRef)
	if err != nil || value == "" {
		t.Fatalf("無法解析合成憑證：%q %v", value, err)
	}
	return value
}

type response struct {
	status int
	header http.Header
	body   []byte
	err    error // 傳輸錯誤，或讀取本文時中斷。
}

func newRequest(t testing.TB, ctx context.Context, src rudy.Source, method, target, body string, headers ...string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body == "" {
		req.Body, req.GetBody, req.ContentLength = http.NoBody, nil, 0
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	if name := src.APIKeyHeader; name != "" {
		req.Header.Set(name, credential(t, src))
	} else {
		req.Header.Set("Authorization", "Bearer "+credential(t, src))
	}
	// 成對給定標頭，空值代表移除。
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] == "" {
			req.Header.Del(headers[i])
		} else {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	return req
}

func exchange(req *http.Request) response {
	res, err := rawClient.Do(req)
	if err != nil {
		return response{err: err}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return response{res.StatusCode, res.Header, body, err}
}

func do(t testing.TB, src rudy.Source, method, target, body string, headers ...string) response {
	t.Helper()
	return exchange(newRequest(t, testCtx(t), src, method, target, body, headers...))
}

type sse struct {
	status int
	header http.Header
	events []string // 完整事件的 data。
	err    error    // 正常結束為 nil。
}

func stream(t testing.TB, src rudy.Source, method, target, body string, headers ...string) sse {
	t.Helper()
	res, err := rawClient.Do(newRequest(t, testCtx(t), src, method, target, body, headers...))
	if err != nil {
		t.Fatalf("串流請求沒有回應標頭：%v", err)
	}
	defer res.Body.Close()
	out := sse{status: res.StatusCode, header: res.Header}
	reader := bufio.NewReader(res.Body)
	var data []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err != io.EOF {
				out.err = err
			}
			return out
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(data) > 0 {
				out.events = append(out.events, strings.Join(data, "\n"))
				data = nil
			}
			continue
		}
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
	}
}

func object(t testing.TB, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("不是 JSON 物件：%v：%.200q", err, raw)
	}
	return out
}

// dig 依鍵與索引往下取值，路徑不存在時回傳 nil。
func dig(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			fields, _ := value.(map[string]any)
			value = fields[key]
		case int:
			list, _ := value.([]any)
			if key >= len(list) {
				return nil
			}
			value = list[key]
		}
	}
	return value
}

func str(value any, path ...any) string {
	s, _ := dig(value, path...).(string)
	return s
}

// reasons 取出 google.rpc.Status 的 error.details[].reason。
func reasons(t testing.TB, raw []byte) string {
	t.Helper()
	var out []string
	details, _ := dig(object(t, raw), "error", "details").([]any)
	for _, detail := range details {
		out = append(out, str(detail, "reason"))
	}
	return strings.Join(out, ",")
}

func hostURL(t testing.TB, endpoint string) *url.URL {
	t.Helper()
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("等不到：%s", what)
		}
	}
}

// earlyFailure 核對串流或訂閱在送出任何事件前就失敗時的兩種形式。
// Accept 含 JSON 時回一般錯誤，否則回 200 串流與一筆錯誤事件。
func earlyFailure(t testing.TB, src rudy.Source, target, body string, headers []string, check func(accept string, res response, event bool)) {
	t.Helper()
	with := func(accept string) []string { return append(slices.Clone(headers), "Accept", accept) }
	for _, accept := range []string{"application/json", "application/a2a+json", "application/a2a+json, text/event-stream"} {
		res := do(t, src, "POST", target, body, with(accept)...)
		if res.err != nil || strings.HasPrefix(res.header.Get("Content-Type"), "text/event-stream") {
			t.Errorf("Accept %q 要求一般錯誤：%d %q %v", accept, res.status, res.header.Get("Content-Type"), res.err)
			continue
		}
		check(accept, res, false)
	}
	for _, accept := range []string{"text/event-stream", ""} {
		got := stream(t, src, "POST", target, body, with(accept)...)
		if got.status != 200 || !strings.HasPrefix(got.header.Get("Content-Type"), "text/event-stream") || got.err != nil || len(got.events) != 1 {
			t.Errorf("Accept %q 要求一筆錯誤事件：%d %q %q %v", accept, got.status, got.header.Get("Content-Type"), got.events, got.err)
			continue
		}
		check(accept, response{status: got.status, header: got.header, body: []byte(got.events[0])}, true)
	}
}
