// Package openai 轉換 OpenAI 相容協定。公開型別與 SDK 型別在此隔離。
package openai

import (
	"net/http"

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
