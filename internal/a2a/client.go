// Package a2a 轉換 A2A 1.0 協定。公開型別與 SDK 型別在此隔離。
package a2a

import (
	"net/http"
	"net/url"

	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/kywk/rudy"
)

// New 直接建立指定繫結，不使用 SDK 的預設傳輸或名片協商。
func New(endpoint *url.URL, protocol rudy.Protocol, client *http.Client) a2aclient.Transport {
	if protocol == rudy.A2AJSONRPC {
		return a2aclient.NewJSONRPCTransport(endpoint.String(), client)
	}
	return a2aclient.NewRESTTransport(endpoint, client)
}
