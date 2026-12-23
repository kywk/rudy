package model

import (
	"context"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/openai"
)

// Client 綁定單一模型來源，可並行使用。
type Client struct {
	source rudy.Source
	api    *openai.Client
}

// New 只檢查設定，不連線、不取得憑證。來源種類不是模型時回報 InvalidConfig。
func New(source rudy.Source) (*Client, error) {
	return nil, rudy.UnsupportedCapability
}

// Capabilities 回傳消費端在來源設定宣告的能力，不連線。
func (c *Client) Capabilities() []rudy.Capability { return nil }

// CheckConnection 以模型清單核對連線與身分，不推論。
// 端點沒有模型清單時回報 UnsupportedCapability，不改用試跑。
func (c *Client) CheckConnection(ctx context.Context) error { return rudy.UnsupportedCapability }

// Discover 列出端點公布的模型，不推論。
func (c *Client) Discover(ctx context.Context) ([]Info, error) {
	return nil, rudy.UnsupportedCapability
}

// Probe 送出一次實際推論，可能產生費用。只在呼叫端明確要求時使用。
func (c *Client) Probe(ctx context.Context) (Response, error) {
	return Response{}, rudy.UnsupportedCapability
}

// Generate 送出一次推論並等待完整回覆，不自動重送。
// 取得錯誤時仍須檢查 Status 與已取得的內容。
func (c *Client) Generate(ctx context.Context, req Request) (Response, error) {
	return Response{}, rudy.UnsupportedCapability
}

// Stream 送出一次串流推論，逐段呼叫 onEvent，結束後回傳重組的完整回覆。
func (c *Client) Stream(ctx context.Context, req Request, onEvent EventFunc) (Response, error) {
	return Response{}, rudy.UnsupportedCapability
}
