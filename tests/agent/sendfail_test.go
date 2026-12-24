// RU-10：送件失敗的狀態、分類、至多一次與去敏（A03、A04、A05）。
package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// ---- 具名錯誤表 ----

type namedError struct {
	reason string
	code   int // JSON-RPC 代碼。
	status int // HTTP+JSON 狀態碼。
	kind   rudy.ErrorKind
}

var namedErrors = []namedError{
	{"PARSE_ERROR", -32700, 400, rudy.InvalidRequest},
	{"INVALID_REQUEST", -32600, 400, rudy.InvalidRequest},
	{"METHOD_NOT_FOUND", -32601, 501, rudy.UnsupportedCapability},
	{"INVALID_PARAMS", -32602, 400, rudy.InvalidRequest},
	{"TASK_NOT_FOUND", -32001, 404, rudy.InvalidRequest},
	{"TASK_NOT_CANCELABLE", -32002, 400, rudy.InvalidRequest},
	{"PUSH_NOTIFICATION_NOT_SUPPORTED", -32003, 400, rudy.UnsupportedCapability},
	{"UNSUPPORTED_OPERATION", -32004, 400, rudy.UnsupportedCapability},
	{"CONTENT_TYPE_NOT_SUPPORTED", -32005, 400, rudy.UnsupportedCapability},
	{"EXTENDED_AGENT_CARD_NOT_CONFIGURED", -32007, 400, rudy.UnsupportedCapability},
	{"EXTENSION_SUPPORT_REQUIRED", -32008, 400, rudy.UnsupportedCapability},
	{"VERSION_NOT_SUPPORTED", -32009, 400, rudy.UnsupportedCapability},
	{"UNAUTHENTICATED", -31401, 401, rudy.AuthenticationFailed},
	{"UNAUTHORIZED", -31403, 403, rudy.PermissionDenied},
}

// ---- 共用斷言 ----

// failSend 以 h 回覆送件，核對實收恰好一次、狀態、分類、紀錄與去敏。
// rejected 與 unknown 附紀錄，unknown 的錯誤另含 UnknownOutcome。
func failSend(t *testing.T, b binding, h handler, edit func(*rudy.Source), status rudy.Status, kinds ...rudy.ErrorKind) error {
	t.Helper()
	f := newFake(t, b)
	f.on(h)
	source := f.source()
	if edit != nil {
		edit(&source)
	}
	res, err := newClient(t, source).Send(testContext(t), newRequest())
	if status == rudy.StatusUnknown {
		kinds = append(kinds, rudy.UnknownOutcome)
	}
	assertKinds(t, err, kinds...)
	assertNoLeak(t, err)
	assertRecord(t, res, wantRecord(source, newRequest(), "", "", b.protocol, status))
	assertOutput(t, res, "", "", "")
	f.assertCounts(t, 0, 1, 0, 0)
	return err
}

// ---- 無效輸入 ----

func TestSendInvalidInput(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*rudy.Request){
		"缺 MessageID": func(r *rudy.Request) { r.MessageID = "" },
		"文字與 JSON 皆無": func(r *rudy.Request) { r.Input = rudy.Input{} },
		"只有附件": func(r *rudy.Request) {
			r.Instruction, r.Input = "", rudy.Input{}
			r.Attachments = []rudy.Attachment{{Name: "a.txt", MediaType: "text/plain", Data: []byte("x")}}
		},
		"文字與 JSON 並存": func(r *rudy.Request) { r.Input.JSON = json.RawMessage(`{"a":1}`) },
		"JSON 毀損":     func(r *rudy.Request) { r.Input = rudy.Input{JSON: json.RawMessage(`{"a":` + secretInput)} },
		"JSON 多餘內容":   func(r *rudy.Request) { r.Input = rudy.Input{JSON: json.RawMessage(`{} {}`)} },
		"JSON 空位元組":   func(r *rudy.Request) { r.Input = rudy.Input{JSON: json.RawMessage{}} },
		"metadata 毀損": func(r *rudy.Request) {
			r.Metadata = map[string]json.RawMessage{"k": json.RawMessage(`{` + secretInput)}
		},
	}
	f := newFake(t, httpJSON)
	source := f.source()
	for name, edit := range cases {
		for _, s := range []rudy.Source{source, needCard(source)} {
			req := newRequest()
			edit(&req)
			res, err := newClient(t, s).Send(testContext(t), req)
			if !errors.Is(err, rudy.InvalidRequest) || errors.Is(err, rudy.UnknownOutcome) {
				t.Errorf("%s：err = %v", name, err)
			}
			assertNoLeak(t, err)
			if res.Status != rudy.StatusNotSent || res.Task != nil {
				t.Errorf("%s：Status=%q Task=%v", name, res.Status, res.Task != nil)
			}
		}
	}
	if n := creds(source).total(); n != 0 {
		t.Errorf("無效輸入仍取憑證 %d 次", n)
	}
	f.assertNoConnections(t)
}

// ---- HTTP 狀態碼 ----

func TestSendHTTPStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		code   int
		status rudy.Status
		kind   rudy.ErrorKind
	}{
		{400, rudy.StatusRejected, rudy.InvalidRequest},
		{401, rudy.StatusRejected, rudy.AuthenticationFailed},
		{402, rudy.StatusRejected, rudy.QuotaExceeded},
		{403, rudy.StatusRejected, rudy.PermissionDenied},
		{409, rudy.StatusRejected, rudy.InvalidRequest},
		{422, rudy.StatusRejected, rudy.InvalidRequest},
		{429, rudy.StatusRejected, rudy.RateLimited},
		{501, rudy.StatusRejected, rudy.UnsupportedCapability},
		{408, rudy.StatusUnknown, rudy.Timeout},
		{500, rudy.StatusUnknown, rudy.Unavailable},
		{502, rudy.StatusUnknown, rudy.Unavailable},
		{503, rudy.StatusUnknown, rudy.Unavailable},
		{504, rudy.StatusUnknown, rudy.Timeout},
	}
	for _, c := range cases {
		t.Run(http.StatusText(c.code), func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				err := failSend(t, b, func(call *call) {
					call.w.Header().Set("Retry-After", "7")
					call.plain(c.code)
				}, nil, c.status, c.kind)
				d := sourceError(t, err)
				if d.HTTPStatus != c.code {
					t.Errorf("HTTPStatus = %d", d.HTTPStatus)
				}
				if d.RetryAfter == nil || *d.RetryAfter != 7*time.Second {
					t.Errorf("RetryAfter = %v，預期 7s", d.RetryAfter)
				}
			})
		})
	}
}

// ---- 具名錯誤 ----

func TestSendNamedErrors(t *testing.T) {
	t.Parallel()
	for _, e := range namedErrors {
		t.Run(e.reason, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				err := failSend(t, b, func(c *call) { c.named(e) }, nil, rudy.StatusRejected, e.kind)
				if got := sourceError(t, err).SourceCode; got != e.reason {
					t.Errorf("SourceCode = %q，預期 %q", got, e.reason)
				}
			})
		})
	}
}

// JSON-RPC 錯誤也可能以 HTTP 4xx 回覆（例如認證中介層）。
func TestSendJSONRPCErrorOverHTTPStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status, code int
		reason       string
		kind         rudy.ErrorKind
	}{
		{401, -31401, "UNAUTHENTICATED", rudy.AuthenticationFailed},
		{403, -31403, "UNAUTHORIZED", rudy.PermissionDenied},
		{400, -32602, "INVALID_PARAMS", rudy.InvalidRequest},
	}
	for _, c := range cases {
		t.Run(c.reason, func(t *testing.T) {
			t.Parallel()
			err := failSend(t, jsonRPC, func(call *call) { call.rpcError(c.status, c.code, c.reason) }, nil, rudy.StatusRejected, c.kind)
			if d := sourceError(t, err); d.HTTPStatus != c.status {
				t.Errorf("HTTPStatus = %d", d.HTTPStatus)
			}
		})
	}
}

func TestSendJSONRPCAmbiguousErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		code   int
		reason string
		kind   rudy.ErrorKind
	}{
		{-32006, "INVALID_AGENT_RESPONSE", rudy.InvalidResponse},
		{-32603, "INTERNAL_ERROR", rudy.Unavailable},
		{-32000, "SERVER_ERROR", rudy.Unavailable},
		{-32099, "", rudy.Unavailable},
		{-32010, "", rudy.Unavailable},
		{-31999, "", rudy.Unavailable},
		{1, "", rudy.Unavailable},
	}
	for _, c := range cases {
		t.Run(c.reason+strings.ReplaceAll(string(marshal(c.code)), "-", "n"), func(t *testing.T) {
			t.Parallel()
			err := failSend(t, jsonRPC, func(call *call) { call.rpcError(200, c.code, c.reason) }, nil, rudy.StatusUnknown, c.kind)
			if got := sourceError(t, err).SourceCode; c.reason != "" && got != c.reason {
				t.Errorf("SourceCode = %q，預期 %q", got, c.reason)
			}
		})
	}
}

// HTTP+JSON 有原因代碼時採其分類，狀態仍依 HTTP 狀態碼。
func TestSendRESTReasonTakesPrecedence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		code   int
		reason string
		status rudy.Status
		kind   rudy.ErrorKind
	}{
		{400, "UNAUTHORIZED", rudy.StatusRejected, rudy.PermissionDenied},
		{403, "UNAUTHENTICATED", rudy.StatusRejected, rudy.AuthenticationFailed},
		{404, "UNSUPPORTED_OPERATION", rudy.StatusRejected, rudy.UnsupportedCapability},
		{429, "INVALID_PARAMS", rudy.StatusRejected, rudy.InvalidRequest},
		{500, "UNSUPPORTED_OPERATION", rudy.StatusUnknown, rudy.UnsupportedCapability},
		{500, "INVALID_AGENT_RESPONSE", rudy.StatusUnknown, rudy.InvalidResponse},
		{503, "TASK_NOT_FOUND", rudy.StatusUnknown, rudy.InvalidRequest},
	}
	for _, c := range cases {
		t.Run(c.reason+"_"+http.StatusText(c.code), func(t *testing.T) {
			t.Parallel()
			err := failSend(t, httpJSON, func(call *call) { call.restError(c.code, c.reason) }, nil, c.status, c.kind)
			if d := sourceError(t, err); d.SourceCode != c.reason || d.HTTPStatus != c.code {
				t.Errorf("SourceCode=%q HTTPStatus=%d", d.SourceCode, d.HTTPStatus)
			}
		})
	}
}

// ---- 無法解析的 2xx ----

func TestSendUnparseableSuccess(t *testing.T) {
	t.Parallel()
	body := func(s string) handler { return func(c *call) { writeJSON(c.w, 200, []byte(s)) } }
	ok := func(s string) handler { return func(c *call) { c.ok(s) } }
	cases := []struct {
		name string
		h    handler
	}{
		{"HTML", body("<html>" + secretEcho)},
		{"截斷", body(`{"task":{"id":"` + secretEcho)},
		{"空本文", body("")},
		{"204", func(c *call) { c.w.WriteHeader(204) }},
		{"空物件", ok(`{}`)},
		{"未知外層", ok(`{"` + "other" + `":{"note":"` + secretEcho + `"}}`)},
		{"task 與 message 並存", ok(`{"task":` + taskJSON(taskID, "TASK_STATE_WORKING") + `,"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":"x"}]}}`)},
		{"task 缺 id", ok(`{"task":{"contextId":"c","status":{"state":"TASK_STATE_WORKING"}}}`)},
		{"型別不符", ok(`{"task":"` + secretEcho + `"}`)},
		{"片段欄位大小寫重複", ok(`{"message":{"role":"ROLE_AGENT","parts":[{"text":"a"}],"PARTS":[{"text":"b"}]}}`)},
		{"任務識別碼大小寫重複", ok(`{"task":{"id":"t","ID":"u","status":{"state":"TASK_STATE_COMPLETED"}}}`)},
		{"訊息缺少角色", ok(`{"message":{"parts":[{"text":"` + secretEcho + `"}]}}`)},
		{"訊息來自使用者", ok(`{"message":{"role":"ROLE_USER","parts":[{"text":"` + secretEcho + `"}]}}`)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				failSend(t, b, c.h, nil, rudy.StatusUnknown, rudy.InvalidResponse)
			})
		})
	}
	t.Run("JSON-RPC 缺 result 與 error", func(t *testing.T) {
		t.Parallel()
		failSend(t, jsonRPC, func(c *call) {
			writeJSON(c.w, 200, []byte(`{"jsonrpc":"2.0","id":`+string(c.rpcID)+`}`))
		}, nil, rudy.StatusUnknown, rudy.InvalidResponse)
	})
}

// ---- 中斷、逾時與取消 ----

func TestSendDisconnect(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		failSend(t, b, func(c *call) { c.drop() }, nil, rudy.StatusUnknown, rudy.Unavailable)
	})
}

func TestSendTruncatedBody(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) { c.truncate(`{"task":{"id":"` + secretEcho) })
		source := f.source()
		res, err := newClient(t, source).Send(testContext(t), newRequest())
		// 分類為 Unavailable 或 InvalidResponse 皆可。
		if !errors.Is(err, rudy.UnknownOutcome) || !errors.Is(err, rudy.Unavailable) && !errors.Is(err, rudy.InvalidResponse) {
			t.Errorf("err = %v", err)
		}
		assertNoLeak(t, err)
		assertRecord(t, res, wantRecord(source, newRequest(), "", "", b.protocol, rudy.StatusUnknown))
		f.assertCounts(t, 0, 1, 0, 0)
	})
}

func TestSendTimeout(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		start := time.Now()
		failSend(t, b, func(c *call) { c.hang() },
			func(s *rudy.Source) { s.Timeouts.Send = 400 * time.Millisecond }, rudy.StatusUnknown, rudy.Timeout)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("送件逾時耗時 %v", d)
		}
	})
}

// 呼叫端期限較早時優先。
func TestSendCallerDeadlineAndCancel(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, cancelled := range []bool{false, true} {
			f := newFake(t, b)
			ctx, cancel := context.WithTimeout(testContext(t), 500*time.Millisecond)
			if cancelled {
				ctx, cancel = context.WithCancel(testContext(t))
			}
			defer cancel()
			f.on(func(c *call) {
				if cancelled {
					cancel()
				}
				c.hang()
			})
			source := f.source()
			res, err := newClient(t, source).Send(ctx, newRequest())
			if cancelled {
				assertKinds(t, err, rudy.UnknownOutcome)
				if !errors.Is(err, context.Canceled) {
					t.Errorf("應可辨識 context.Canceled：%v", err)
				}
			} else {
				assertKinds(t, err, rudy.Timeout, rudy.UnknownOutcome)
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("應可辨識 context.DeadlineExceeded：%v", err)
				}
			}
			assertNoLeak(t, err)
			assertRecord(t, res, wantRecord(source, newRequest(), "", "", b.protocol, rudy.StatusUnknown))
			f.assertCounts(t, 0, 1, 0, 0)
		}
	})
}

// ---- 連線前失敗 ----

func assertNotSent(t *testing.T, res rudy.Result, err error, kinds ...rudy.ErrorKind) {
	t.Helper()
	assertKinds(t, err, kinds...)
	assertNoLeak(t, err)
	assertStatus(t, res.Status, rudy.StatusNotSent)
	if res.Task != nil || res.TaskID != "" {
		t.Errorf("not_sent 不得附任務紀錄：%s", marshal(res.Task))
	}
}

func TestSendNotSent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)

		cancelled, cancel := context.WithCancel(testContext(t))
		cancel()
		res, err := newClient(t, f.source()).Send(cancelled, newRequest())
		assertNotSent(t, res, err)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("應可辨識 context.Canceled：%v", err)
		}

		source := f.source()
		creds(source).revoke(credRef)
		res, err = newClient(t, source).Send(testContext(t), newRequest())
		assertNotSent(t, res, err, rudy.AuthenticationFailed)
		f.assertNoConnections(t)

		// 接聽埠關閉後連線被拒。
		listener, lerr := net.Listen("tcp", "127.0.0.1:0")
		if lerr != nil {
			t.Fatal(lerr)
		}
		endpoint := "http://" + listener.Addr().String() + basePath
		listener.Close()
		source = f.source()
		source.Endpoint = endpoint
		source.Network.PrivateHTTPEndpoints = []string{endpoint}
		res, err = newClient(t, source).Send(testContext(t), newRequest())
		assertNotSent(t, res, err, rudy.Unavailable)
	})
}

// 3xx 時來源可能已處理：不跟隨，狀態為 unknown。
func TestSendRedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, code := range []int{301, 302, 303, 307, 308} {
			trap, f := newFake(t, b), newFake(t, b)
			f.on(func(c *call) { http.Redirect(c.w, c.r, trap.endpoint()+"/message:send", code) })
			source := f.source()
			source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.endpoint())
			res, err := newClient(t, source).Send(testContext(t), newRequest())
			assertKinds(t, err, rudy.EndpointDenied, rudy.UnknownOutcome)
			assertNoLeak(t, err)
			assertRecord(t, res, wantRecord(source, newRequest(), "", "", b.protocol, rudy.StatusUnknown))
			f.assertCounts(t, 0, 1, 0, 0)
			trap.assertNoConnections(t)
		}
	})
}

// 附件缺少類型或內容為無效輸入。
func TestSendInvalidAttachment(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	source := f.source()
	for name, attachment := range map[string]rudy.Attachment{
		"空內容": {Name: "a.txt", MediaType: "text/plain", Data: []byte{}},
		"nil": {Name: "a.txt", MediaType: "text/plain"},
		"缺類型": {Name: "a.txt", Data: []byte("x")},
	} {
		for _, s := range []rudy.Source{source, needCard(source)} {
			req := newRequest()
			req.Attachments = []rudy.Attachment{{Name: "ok.txt", MediaType: "text/plain", Data: []byte("ok")}, attachment}
			res, err := newClient(t, s).Send(testContext(t), req)
			if !errors.Is(err, rudy.InvalidRequest) || errors.Is(err, rudy.UnknownOutcome) {
				t.Errorf("%s：err = %v", name, err)
			}
			if res.Status != rudy.StatusNotSent || res.Task != nil {
				t.Errorf("%s：Status=%q", name, res.Status)
			}
		}
	}
	if n := creds(source).total(); n != 0 {
		t.Errorf("無效輸入仍取憑證 %d 次", n)
	}
	f.assertNoConnections(t)
}
