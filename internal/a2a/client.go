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

// Get 查詢原任務一次，不要求歷史訊息。回傳的狀態為 accepted 表示已取得該任務的回覆，
// 此時即使格式不符，結果仍保留可用的部分。其他狀態的意義同 call，結果為空。
func (c *Client) Get(ctx context.Context, target rudy.Target, id string) (rudy.Result, rudy.Status, error) {
	return c.task(ctx, target, id, func(ctx context.Context, t a2aclient.Transport, params a2aclient.ServiceParams) {
		_, _ = t.GetTask(ctx, params, &sdk.GetTaskRequest{Tenant: target.Tenant, ID: sdk.TaskID(id), HistoryLength: new(int)})
	})
}

// Cancel 要求取消原任務一次，回傳值同 Get。
func (c *Client) Cancel(ctx context.Context, target rudy.Target, id string) (rudy.Result, rudy.Status, error) {
	return c.task(ctx, target, id, func(ctx context.Context, t a2aclient.Transport, params a2aclient.ServiceParams) {
		_, _ = t.CancelTask(ctx, params, &sdk.CancelTaskRequest{Tenant: target.Tenant, ID: sdk.TaskID(id)})
	})
}

func (c *Client) task(ctx context.Context, target rudy.Target, id string, send func(context.Context, a2aclient.Transport, a2aclient.ServiceParams)) (rudy.Result, rudy.Status, error) {
	if !contained(target, id) {
		return rudy.Result{}, rudy.StatusNotSent, rudy.EndpointDenied
	}
	payload, ex, status, err := c.call(ctx, target.Protocol, send)
	if err != nil {
		return rudy.Result{}, status, err
	}
	result, ok := decodeTask(payload)
	if result.TaskID != id {
		return rudy.Result{}, status, ex.fail(rudy.InvalidResponse, "")
	}
	result, err = ex.checked(result, ok)
	return result, rudy.StatusAccepted, err
}

// contained 核對來自來源或保存紀錄的識別碼，放入路徑後不會離開核准的端點。
func contained(target rudy.Target, id string) bool {
	return target.Protocol == rudy.A2AJSONRPC || segment(target.Tenant) && segment(id)
}

// call 執行一次 SDK 請求，回傳成功的回覆原文。HTTP+JSON 為整份本文，JSON-RPC 為 result。
// 失敗時 Status 說明送件結果：not_sent、rejected 或 unknown。
//
// send 不回傳 SDK 的結果與錯誤。SDK 會把 data 數值轉為浮點數，錯誤也含來源原文，
// 因此一律依 exchange 記下的狀態碼與本文判斷。
func (c *Client) call(ctx context.Context, protocol rudy.Protocol, send func(context.Context, a2aclient.Transport, a2aclient.ServiceParams)) ([]byte, *exchange, rudy.Status, error) {
	ctx, ex := observe(ctx)
	send(ctx, c.transport(protocol), version())
	payload, status, err := ex.payload(ctx, protocol)
	return payload, ex, status, err
}

func (c *Client) transport(protocol rudy.Protocol) a2aclient.Transport {
	if protocol == rudy.A2AJSONRPC {
		return c.rpc
	}
	return c.rest
}

// version 是每次請求都要帶的協定版本，SDK 的傳輸不會自動加入。
func version() a2aclient.ServiceParams {
	return a2aclient.ServiceParams{sdk.SvcParamVersion: {string(sdk.Version)}}
}
