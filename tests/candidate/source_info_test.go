// A06：來源有提供的狀態碼、代碼、追蹤識別碼與等候提示，經 Run 保留。
package candidate_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// anyCode 表示文件沒有規定：JSON-RPC 只給數字代碼、沒有原因代碼時 SourceCode 的內容。
const anyCode = "*"

func restError(status int, reason string) string {
	body := `{"error":{"code":` + itoa(status) + `,"status":"UNKNOWN","message":"synthetic"`
	if reason != "" {
		body += `,"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"` + reason + `","domain":"a2a-protocol.org"}]`
	}
	return body + `}}`
}

func TestSourceDetails(t *testing.T) {
	problem := func(status int, code string) string {
		return `{"type":"https://corgi.internal/errors/` + code + `","title":"synthetic","status":` + itoa(status) + `}`
	}
	for _, tc := range []struct {
		name, protocol, contentType, body string
		status                            int
		kind                              rudy.ErrorKind
		code                              string
	}{
		{"REST具名", "a2a_http_json", "application/a2a+json", restError(400, "UNSUPPORTED_OPERATION"), 400, rudy.UnsupportedCapability, "UNSUPPORTED_OPERATION"},
		{"REST限流", "a2a_http_json", "application/a2a+json", restError(429, ""), 429, rudy.RateLimited, ""},
		{"REST額度", "a2a_http_json", "application/a2a+json", restError(402, ""), 402, rudy.QuotaExceeded, ""},
		{"RPC限流", "a2a_json_rpc", "application/json", `{"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"synthetic"}}`, 429, rudy.RateLimited, anyCode},
		{"Corgi限流", "corgi", "application/problem+json", problem(429, "rate-limited"), 429, rudy.RateLimited, "rate-limited"},
		{"Corgi額度", "corgi", "application/problem+json", problem(402, "synthetic-quota"), 402, rudy.QuotaExceeded, "synthetic-quota"},
		{"Corgi權限", "corgi", "application/problem+json", problem(403, "synthetic-forbidden"), 403, rudy.PermissionDenied, "synthetic-forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, tc.protocol)
			e.hook = func(w http.ResponseWriter, r *http.Request) bool {
				if !isWork(r) {
					return false
				}
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", tc.contentType)
				w.Header().Set("X-Request-Id", "trace-synthetic")
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
				return true
			}
			res, err := e.run(t)
			var got *rudy.Error
			if !errors.Is(err, tc.kind) || !errors.As(err, &got) {
				t.Fatalf("錯誤 %v，應為 %v", err, tc.kind)
			}
			if got.HTTPStatus != tc.status || (tc.code != anyCode && got.SourceCode != tc.code) {
				t.Errorf("HTTP %d、代碼 %q", got.HTTPStatus, got.SourceCode)
			}
			if got.TraceID != "trace-synthetic" {
				t.Errorf("追蹤識別碼 %q", got.TraceID)
			}
			if got.RetryAfter == nil || *got.RetryAfter != 7*time.Second {
				t.Errorf("等候提示 %v", got.RetryAfter)
			}
			if res.Status != rudy.StatusRejected || e.works() != 1 || strings.Contains(err.Error(), "synthetic") {
				t.Errorf("狀態 %q，送件 %d 次，訊息 %v", res.Status, e.works(), err)
			}
		})
	}
}
