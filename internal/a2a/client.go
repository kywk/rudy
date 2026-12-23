// Package a2a 轉換 A2A 1.0 協定。公開型別與 SDK 型別在此隔離。
package a2a

import (
	"context"
	"net/http"
	"net/url"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/kywk/rudy"
)

// Client 對單一核准端點送出請求，可並行使用。
type Client struct {
	rest, rpc a2aclient.Transport
}

// New 直接建立兩種繫結，不使用 SDK 的預設傳輸或名片協商。
// client 須已套用連線政策。
func New(endpoint string, client *http.Client) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, rudy.InvalidConfig
	}
	client = record(client)
	return &Client{a2aclient.NewRESTTransport(u, client), a2aclient.NewJSONRPCTransport(endpoint, client)}, nil
}

// Send 送出一次工作。req 須先通過 Validate。Status 為 unknown 且有錯誤時，
// 由呼叫端在 Policy.Do 之外補上 UnknownOutcome。
func (c *Client) Send(ctx context.Context, protocol rudy.Protocol, tenant string, req rudy.Request) (rudy.Result, error) {
	payload, ex, status, err := c.call(ctx, protocol, func(ctx context.Context, t a2aclient.Transport, params a2aclient.ServiceParams) {
		_, _ = t.SendMessage(ctx, params, sendRequest(tenant, req))
	})
	if err != nil {
		return NewResult(status), err
	}
	return ex.checked(decodeReply(payload))
}

// call 執行一次 SDK 請求，回傳成功的回覆原文。HTTP+JSON 為整份本文，JSON-RPC 為 result。
// 失敗時 Status 說明送件結果：not_sent、rejected 或 unknown。
//
// send 不回傳 SDK 的結果與錯誤。SDK 會把 data 數值轉為浮點數，錯誤也含來源原文，
// 因此一律依 exchange 記下的狀態碼與本文判斷。
func (c *Client) call(ctx context.Context, protocol rudy.Protocol, send func(context.Context, a2aclient.Transport, a2aclient.ServiceParams)) ([]byte, *exchange, rudy.Status, error) {
	transport := c.rest
	if protocol == rudy.A2AJSONRPC {
		transport = c.rpc
	}
	ctx, ex := observe(ctx)
	send(ctx, transport, a2aclient.ServiceParams{sdk.SvcParamVersion: {string(sdk.Version)}})
	payload, status, err := ex.payload(ctx, protocol)
	return payload, ex, status, err
}
