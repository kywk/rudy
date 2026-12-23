// Package openai 轉換 OpenAI 相容協定。公開型別與 SDK 型別在此隔離。
package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptrace"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	sdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
)

// Client 直接組合 service，避免 SDK 從環境變數讀取憑證、標頭或端點。
type Client struct {
	chat      sdk.ChatCompletionService
	responses responses.ResponseService
	models    sdk.ModelService
}

// New 由呼叫端提供已套用連線政策的 HTTP 用戶端，並停用 SDK 重試。
func New(endpoint string, client *http.Client) *Client {
	opts := []option.RequestOption{option.WithBaseURL(endpoint), option.WithHTTPClient(client), option.WithMaxRetries(0)}
	return &Client{sdk.NewChatCompletionService(opts...), responses.NewResponseService(opts...), sdk.NewModelService(opts...)}
}

type Model struct {
	ID      string `json:"id"`
	OwnedBy string `json:"owned_by"`
}

// Models 讀取一次模型清單。重試與期限由呼叫端套用。
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	body, resp, err := call(ctx, func(opts ...option.RequestOption) error {
		_, err := c.models.List(ctx, opts...)
		return err
	})
	if err != nil {
		var detail *rudy.Error
		if errors.As(err, &detail) {
			switch detail.HTTPStatus {
			case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
				detail.Kind = rudy.UnsupportedCapability
			}
		}
		return nil, err
	}
	var list struct {
		Data []Model `json:"data"`
	}
	if json.Unmarshal(body, &list) != nil || list.Data == nil {
		return nil, invalidResponse(resp, "")
	}
	return list.Data, nil
}

// Generate 送出一次推論。Status 為 unknown 時，由呼叫端在 Policy.Do 之外
// 補上 UnknownOutcome，因為 Classify 不保留合併後的取消錯誤。
func (c *Client) Generate(ctx context.Context, protocol rudy.Protocol, req Request) (Reply, error) {
	sent := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { sent = true }})
	body, resp, err := call(ctx, func(opts ...option.RequestOption) error {
		if protocol == rudy.ChatCompletions {
			_, err := c.chat.New(ctx, chatParams(req), opts...)
			return err
		}
		_, err := c.responses.New(ctx, responseParams(req), opts...)
		return err
	})
	if err != nil {
		return NewReply(undelivered(sent, resp)), err
	}
	var reply Reply
	if protocol == rudy.ChatCompletions {
		reply, err = decodeChat(body, resp)
	} else {
		reply, err = decodeResponse(body, resp, NewReply(rudy.StatusUnknown))
	}
	if err == nil {
		err = reply.structure(req, resp)
	}
	return reply, err
}

// undelivered 依送件證據決定沒有取得回覆時的狀態。
func undelivered(sent bool, resp *http.Response) rudy.Status {
	switch {
	case resp == nil && !sent:
		return rudy.StatusNotSent
	case resp != nil && rejected(resp.StatusCode):
		return rudy.StatusRejected
	}
	return rudy.StatusUnknown
}

// call 取回原始本文，不採用 SDK 的寬鬆解析。
func call(ctx context.Context, send func(...option.RequestOption) error) (body []byte, resp *http.Response, err error) {
	err = send(option.WithResponseBodyInto(&body), option.WithResponseInto(&resp))
	return body, resp, requestError(ctx, resp, err)
}

// requestError 分類請求錯誤。只要收到狀態碼，即使錯誤本文不是 JSON
// 或讀取中斷，仍依狀態碼分類。
func requestError(ctx context.Context, resp *http.Response, err error) error {
	switch {
	case resp != nil && rejected(resp.StatusCode):
	case err != nil && ctx.Err() != nil:
		return interrupted(ctx)
	case resp == nil || resp.StatusCode/100 == 2:
		return err
	}
	var code string
	var detail *sdk.Error
	if errors.As(err, &detail) {
		code = detail.Code
	}
	return retry.HTTP(resp.StatusCode, code, resp.Header.Get("X-Request-Id"), resp.Header.Get("Retry-After"))
}

// rejected 只列可確認來源未執行的狀態碼，其餘一律視為結果不明。
func rejected(status int) bool {
	return status/100 == 4 && status != http.StatusRequestTimeout || status == http.StatusNotImplemented
}

func invalidResponse(resp *http.Response, code string) *rudy.Error {
	return sourceError(rudy.InvalidResponse, resp, code)
}

func sourceError(kind rudy.ErrorKind, resp *http.Response, code string) *rudy.Error {
	return &rudy.Error{Kind: kind, HTTPStatus: resp.StatusCode, SourceCode: code, TraceID: resp.Header.Get("X-Request-Id")}
}
