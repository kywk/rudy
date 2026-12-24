package corgi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"strings"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/transport/policy"
	sdk "github.com/whippet/corgi/sdks/go"
)

type credentialKey struct{}

// pinnedCredential 讓傳輸層取用本次操作已取得的憑證。
type pinnedCredential struct{}

func (pinnedCredential) Resolve(ctx context.Context, _ string) (string, error) {
	value, _ := ctx.Value(credentialKey{}).(string)
	return value, nil
}

// authorize 取得本次操作的憑證，期限與傳輸層取得憑證時相同。
func (c *Client) authorize(ctx context.Context) (context.Context, error) {
	limit := c.source.Timeouts.Connect
	if limit == 0 {
		limit = 10 * time.Second
	}
	bounded, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	value, err := c.source.Runtime.Credentials.Resolve(bounded, c.source.CredentialRef)
	if bounded.Err() != nil {
		return nil, retry.Classify(bounded.Err())
	}
	if err != nil || strings.TrimSpace(value) == "" || !policy.Value(value) {
		return nil, failure(rudy.AuthenticationFailed, "")
	}
	return context.WithValue(ctx, credentialKey{}, value), nil
}

// failure 是不屬於單次回應的錯誤。code 只用固定代碼。
func failure(kind rudy.ErrorKind, code string) error {
	return &rudy.Error{Kind: kind, SourceCode: code, Reason: kind.Error()}
}

// exchange 記下單次請求的送件證據與回應原文。
type exchange struct {
	sent   bool // 已取得連線，Gateway 可能已收到請求。
	status int
	header http.Header
	body   []byte
	err    error // 傳輸或讀取本文的錯誤，status 非零時表示本文不完整。

	task      bool // 任務操作，錯誤本文可能採 A2A 格式。
	streaming bool
	events    *eventBody // 已開啟的事件串流，由 SDK 讀取。
}

type exchangeKey struct{}

// observe 讓傳輸層將下一次請求記入 ex。
func (ex *exchange) observe(ctx context.Context) context.Context {
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { ex.sent = true }})
	return context.WithValue(ctx, exchangeKey{}, ex)
}

// recorder 先讀完本文再交給 SDK，才能區分本文中斷與格式錯誤。事件串流不緩存。
type recorder struct{ base http.RoundTripper }

func record(client *http.Client) *http.Client {
	recorded := *client
	recorded.Transport = recorder{client.Transport}
	return &recorded
}

func (r recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	ex := req.Context().Value(exchangeKey{}).(*exchange)
	// SDK 一律加上 Authorization。移除後由傳輸層依設定放入正確的標頭。
	req = req.Clone(req.Context())
	req.Header.Del("Authorization")
	resp, err := r.base.RoundTrip(req)
	if err != nil {
		ex.err = err
		return nil, err
	}
	ex.status, ex.header = resp.StatusCode, resp.Header
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); ex.streaming && ex.status/100 == 2 && mediaType == "text/event-stream" {
		ex.events = &eventBody{ReadCloser: resp.Body}
		resp.Body = ex.events
		return resp, nil
	}
	ex.body, ex.err = io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(ex.body))
	return resp, nil
}

// call 依共用期限與重試執行 SDK 請求，回傳最後一次的紀錄。尚未發出請求即失敗時紀錄為 nil。
// SDK 的錯誤含來源原文，只用來判斷回覆能否採用，不回傳。
func (c *Client) call(ctx context.Context, op retry.Operation, send func(context.Context) error) (*exchange, error) {
	var last *exchange
	err := c.policy.Do(ctx, op, func(ctx context.Context) error {
		ex := &exchange{task: op == retry.Send || op == retry.Query || op == retry.CancelTask}
		last = ex
		return ex.outcome(ctx, send(ex.observe(ctx)))
	})
	return last, err
}

// outcome 分類單次請求。cause 為 SDK 的錯誤。
func (ex *exchange) outcome(ctx context.Context, cause error) error {
	switch {
	case ex.err != nil && ctx.Err() != nil && !ex.rejected():
		return ctx.Err()
	case ex.status == 0 && ex.err == nil:
		// SDK 未發出請求，只會是請求內容無法編碼。
		return rudy.InvalidRequest
	case ex.status == 0:
		return ex.err
	case ex.status == http.StatusNotModified && cause == nil:
		// SDK 只在請求帶有條件時接受 304。
		return nil
	case ex.task && ex.status/100 == 3:
		return ex.fail(rudy.EndpointDenied)
	case ex.status/100 != 2:
		return ex.httpError()
	case ex.err != nil:
		return ex.err
	case !json.Valid(ex.body):
		// SDK 只解析第一個 JSON 值，須另外核對整份本文。
		return ex.fail(rudy.InvalidResponse)
	case errors.Is(cause, sdk.ErrUnverifiedCard):
		return ex.fail(rudy.VerificationFailed)
	case cause != nil:
		return ex.fail(rudy.InvalidResponse)
	}
	return nil
}

// rejected 表示可確認 Gateway 未執行，本文讀取中斷也不改變結論。
func (ex *exchange) rejected() bool {
	return ex.status/100 == 4 && ex.status != http.StatusRequestTimeout || ex.status == http.StatusNotImplemented
}

// delivery 說明未取得可用回覆的請求是否已送達。
func (ex *exchange) delivery() rudy.Status {
	switch {
	case ex == nil || ex.status == 0 && !ex.sent:
		return rudy.StatusNotSent
	case ex.rejected():
		return rudy.StatusRejected
	}
	return rudy.StatusUnknown
}

const problemPrefix = "https://corgi.internal/errors/"

func (ex *exchange) httpError() *rudy.Error {
	if ex.task {
		if err := a2a.HTTPError(ex.status, ex.header, ex.body); err != nil {
			return err
		}
	}
	var problem struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(ex.body, &problem)
	code, ok := strings.CutPrefix(problem.Type, problemPrefix)
	if !ok {
		code = ""
	}
	return retry.HTTP(ex.status, code, ex.header.Get("X-Request-Id"), ex.header.Get("Retry-After"))
}

// fail 保留狀態碼與追蹤識別碼，分類由呼叫端決定。
func (ex *exchange) fail(kind rudy.ErrorKind) *rudy.Error {
	err := retry.HTTP(ex.status, "", ex.header.Get("X-Request-Id"), "")
	err.Kind, err.Reason = kind, kind.Error()
	return err
}

const maxPages = 100

// pages 從第一頁讀到沒有游標為止。
func pages(fetch func(cursor string) (next string, err error)) error {
	seen := make(map[string]bool)
	cursor := ""
	for range maxPages {
		next, err := fetch(cursor)
		if err != nil || next == "" {
			return err
		}
		if seen[next] {
			break
		}
		seen[next], cursor = true, next
	}
	return failure(rudy.InvalidResponse, "")
}
