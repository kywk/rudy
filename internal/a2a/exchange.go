package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/errordetails"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
)

// exchange 記下單次請求的送件證據與回應原文。
type exchange struct {
	sent   bool // 已取得連線，來源可能已收到請求。
	status int
	header http.Header
	body   []byte
	err    error // 傳輸或讀取本文的錯誤，status 非零時表示本文不完整。

	streaming bool
	events    io.ReadCloser // 已開啟的事件串流，由 Stream 讀取及關閉。
}

type exchangeKey struct{}

func observe(ctx context.Context) (context.Context, *exchange) {
	ex := new(exchange)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { ex.sent = true }})
	return context.WithValue(ctx, exchangeKey{}, ex), ex
}

// recorder 先讀完本文再交給 SDK。事件串流不緩存，直接留給 Stream 讀取，
// SDK 只看到空白本文，因為它的事件不保留原文，也無法區分正常結束與截斷。
type recorder struct{ base http.RoundTripper }

func record(client *http.Client) *http.Client {
	recorded := *client
	recorded.Transport = recorder{client.Transport}
	return &recorded
}

func (r recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	ex, ok := req.Context().Value(exchangeKey{}).(*exchange)
	if !ok {
		return resp, err
	}
	if err != nil {
		ex.err = err
		return nil, err
	}
	ex.status, ex.header = resp.StatusCode, resp.Header
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); ex.streaming && ex.status/100 == 2 && mediaType == "text/event-stream" {
		ex.events, resp.Body = resp.Body, http.NoBody
		return resp, nil
	}
	ex.body, ex.err = io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(ex.body))
	return resp, nil
}

// interrupted 回傳沒有取得完整回應的原因，本機期限與取消優先。
func (ex *exchange) interrupted(ctx context.Context) error {
	if ex.err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return ex.err
}

// payload 取出成功的回覆原文，並分類其餘情況。
func (ex *exchange) payload(ctx context.Context, protocol rudy.Protocol) ([]byte, rudy.Status, error) {
	switch {
	case ex.status == 0 && ex.err == nil:
		// SDK 未發出請求，只會是請求內容無法編碼。
		return nil, rudy.StatusNotSent, rudy.InvalidRequest
	case ex.status == 0 && !ex.sent:
		return nil, rudy.StatusNotSent, ex.interrupted(ctx)
	case ex.status/100 == 4 && ex.status != http.StatusRequestTimeout || ex.status == http.StatusNotImplemented:
		// 可確認來源未執行，本文讀取中斷也不改變結論。
		return nil, rudy.StatusRejected, ex.httpError(protocol)
	case ex.err != nil:
		return nil, rudy.StatusUnknown, ex.interrupted(ctx)
	case ex.status/100 != 2:
		return nil, rudy.StatusUnknown, ex.httpError(protocol)
	case protocol != rudy.A2AJSONRPC:
		return ex.body, rudy.StatusUnknown, nil
	}
	return ex.rpcResult(ex.body)
}

// rpcResult 取出 JSON-RPC 的 result 原文，或分類其錯誤。
func (ex *exchange) rpcResult(body []byte) ([]byte, rudy.Status, error) {
	var in rpcReply
	if !Unambiguous(body) || json.Unmarshal(body, &in) != nil || (in.Error == nil) == absent(in.Result) {
		return nil, rudy.StatusUnknown, ex.fail(rudy.InvalidResponse, "")
	}
	if in.Error == nil {
		return in.Result, rudy.StatusUnknown, nil
	}
	status, err := ex.fault(rpcReasons[in.Error.Code])
	return nil, status, err
}

// fault 分類成功狀態碼下的錯誤物件。只有具名且指出請求問題的錯誤可確認來源未執行。
func (ex *exchange) fault(reason string) (rudy.Status, error) {
	kind, named := faults[reason]
	switch {
	case !named:
		return rudy.StatusUnknown, ex.fail(rudy.Unavailable, reason)
	case kind == rudy.InvalidResponse:
		return rudy.StatusUnknown, ex.fail(kind, reason)
	}
	return rudy.StatusRejected, ex.fail(kind, reason)
}

// checked 為格式不符的回覆補上來源資訊。
func (ex *exchange) checked(result rudy.Result, ok bool) (rudy.Result, error) {
	if !ok {
		return result, ex.fail(rudy.InvalidResponse, "")
	}
	return result, nil
}

// fail 保留來源的狀態碼、追蹤識別碼與建議等待時間，分類由呼叫端決定。
func (ex *exchange) fail(kind rudy.ErrorKind, code string) *rudy.Error {
	err := ex.sourceError(code)
	err.Kind = kind
	return err
}

func (ex *exchange) sourceError(code string) *rudy.Error {
	return retry.HTTP(ex.status, code, ex.header.Get("X-Request-Id"), ex.header.Get("Retry-After"))
}

// httpError 以本文的 A2A 原因代碼分類，沒有具名原因時依狀態碼。
func (ex *exchange) httpError(protocol rudy.Protocol) *rudy.Error {
	var reason string
	if protocol == rudy.A2AJSONRPC {
		var in rpcReply
		if Unambiguous(ex.body) && json.Unmarshal(ex.body, &in) == nil && in.Version == "2.0" && in.Error != nil {
			reason = rpcReasons[in.Error.Code]
		}
	} else {
		reason = restReason(ex.body)
	}
	if kind, named := faults[reason]; named {
		return ex.fail(kind, reason)
	}
	return ex.sourceError(reason)
}

type rpcReply struct {
	Version string          `json:"jsonrpc"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code int `json:"code"`
	} `json:"error"`
}

func absent(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// restReason 只取 A2A 網域的原因代碼，不採用錯誤說明。
func restReason(body []byte) string {
	var in struct {
		Error struct {
			Details []json.RawMessage `json:"details"`
		} `json:"error"`
	}
	if !Unambiguous(body) || json.Unmarshal(body, &in) != nil {
		return ""
	}
	for _, raw := range in.Error.Details {
		var info struct {
			Type   string `json:"@type"`
			Reason string `json:"reason"`
			Domain string `json:"domain"`
		}
		if json.Unmarshal(raw, &info) == nil && info.Type == errordetails.ErrorInfoType && info.Domain == sdk.ProtocolDomain {
			return info.Reason
		}
	}
	return ""
}

var rpcReasons = map[int]string{
	-32700: "PARSE_ERROR",
	-32600: "INVALID_REQUEST",
	-32601: "METHOD_NOT_FOUND",
	-32602: "INVALID_PARAMS",
	-32603: "INTERNAL_ERROR",
	-32000: "SERVER_ERROR",
	-32001: "TASK_NOT_FOUND",
	-32002: "TASK_NOT_CANCELABLE",
	-32003: "PUSH_NOTIFICATION_NOT_SUPPORTED",
	-32004: "UNSUPPORTED_OPERATION",
	-32005: "CONTENT_TYPE_NOT_SUPPORTED",
	-32006: "INVALID_AGENT_RESPONSE",
	-32007: "EXTENDED_AGENT_CARD_NOT_CONFIGURED",
	-32008: "EXTENSION_SUPPORT_REQUIRED",
	-32009: "VERSION_NOT_SUPPORTED",
	-31401: "UNAUTHENTICATED",
	-31403: "UNAUTHORIZED",
}

// faults 只列能說明原因的具名錯誤。INTERNAL_ERROR 與 SERVER_ERROR 沒有
// 提供比狀態碼更多的資訊，不列入。
var faults = map[string]rudy.ErrorKind{
	"PARSE_ERROR":                        rudy.InvalidRequest,
	"INVALID_REQUEST":                    rudy.InvalidRequest,
	"INVALID_PARAMS":                     rudy.InvalidRequest,
	"TASK_NOT_FOUND":                     rudy.InvalidRequest,
	"TASK_NOT_CANCELABLE":                rudy.InvalidRequest,
	"METHOD_NOT_FOUND":                   rudy.UnsupportedCapability,
	"PUSH_NOTIFICATION_NOT_SUPPORTED":    rudy.UnsupportedCapability,
	"UNSUPPORTED_OPERATION":              rudy.UnsupportedCapability,
	"CONTENT_TYPE_NOT_SUPPORTED":         rudy.UnsupportedCapability,
	"EXTENDED_AGENT_CARD_NOT_CONFIGURED": rudy.UnsupportedCapability,
	"EXTENSION_SUPPORT_REQUIRED":         rudy.UnsupportedCapability,
	"VERSION_NOT_SUPPORTED":              rudy.UnsupportedCapability,
	"INVALID_AGENT_RESPONSE":             rudy.InvalidResponse,
	"UNAUTHENTICATED":                    rudy.AuthenticationFailed,
	"UNAUTHORIZED":                       rudy.PermissionDenied,
}
