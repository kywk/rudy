// 回應上限與傳輸範本的黑箱驗收。公開介面的增減由 tests/api 核對。
package candidate_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/runner"
)

// nil（含具型別的 nil 指標）使用預設傳輸，非 nil 作為範本。
func TestV020TransportUse(t *testing.T) {
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			for _, transport := range []*http.Transport{nil, {MaxResponseHeaderBytes: 1 << 20}} {
				e := newEnv(t, protocol) // 模擬回覆只排定一次，每次另建環境。
				e.source.Runtime.Transport = transport
				if res, err := e.run(t); err != nil || res.Status != rudy.StatusCompleted {
					t.Errorf("transport=%v：%q, %v", transport != nil, res.Status, err)
				}
			}
		})
	}
}

// -1 有效；其他負數經 Run 一律是 InvalidConfig、not_sent、零請求。
func TestV020LimitSetting(t *testing.T) {
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			e := newEnv(t, protocol)
			requests := 0
			e.hook = func(http.ResponseWriter, *http.Request) bool { requests++; return false }
			for _, limit := range []int64{-2, math.MinInt64} {
				e.source.Network.MaxResponseBytes = limit
				res, err := e.run(t)
				if !errors.Is(err, rudy.InvalidConfig) || res.Status != rudy.StatusNotSent || requests != 0 {
					t.Errorf("%d：%q, %v，請求 %d 次", limit, res.Status, err, requests)
				}
			}
			e.source.Network.MaxResponseBytes = -1
			if err := e.source.Validate(); err != nil {
				t.Errorf("-1：%v", err)
			}
			for _, opts := range []rudy.RunOptions{{}, {OnEvent: func(context.Context, rudy.Event) error { return nil }}} {
				res, err := runner.Runner{}.Run(t.Context(), e.source, rudy.Request{RequestID: "r-v020", MessageID: "m-v020-" + map[bool]string{true: "s", false: "u"}[opts.OnEvent != nil], Input: rudy.Input{Text: "合成輸入"}}, opts)
				if err != nil && !errors.Is(err, rudy.UnsupportedCapability) {
					t.Errorf("-1：%q, %v", res.Status, err)
				}
			}
		})
	}
}
