// RU-28 第二階段：Corgi 串流超限與深層事件。
package corgi_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
	"github.com/kywk/rudy/runner"
)

func v020Events(context.Context, rudy.Event) error { return nil }

// Corgi 串流超限視為中斷，Run 改用查件，不重送。
func TestV020CorgiStreamOverflow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		working bool // 超限前是否已交付任務。
	}{{"受理後", true}, {"受理前", false}} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t)
			g.source.Network.MaxResponseBytes = 64 << 10
			g.set(rudytest.Stream, func(c *call) {
				c.edit(func(_ http.Header, body []byte) []byte {
					pad := ":" + strings.Repeat("x", 128<<10) + "\n"
					if !tc.working {
						return append([]byte(pad), body...)
					}
					first, rest, _ := strings.Cut(string(body), "\n\n")
					return []byte(first + "\n\n" + pad + rest)
				})
			})
			res, err := runner.Runner{}.Run(t.Context(), g.source, req("overflow"), rudy.RunOptions{OnEvent: v020Events})
			counts := g.v020Snapshot()
			if counts[rudytest.Stream] != 1 || counts[rudytest.Send] != 0 {
				t.Errorf("不得重送：%v", counts)
			}
			if tc.working {
				if err != nil || res.Status != rudy.StatusCompleted || counts[rudytest.Get] != 1 {
					t.Errorf("應由查件完成：%q, %v, %v", res.Status, err, counts)
				}
				return
			}
			if !errors.Is(err, rudy.Unavailable) || !errors.Is(err, rudy.UnknownOutcome) || res.Status != rudy.StatusUnknown || counts[rudytest.Get] != 0 {
				t.Errorf("%q, %v, %v", res.Status, err, counts)
			}
		})
	}
}

// 深層事件：有空行為 InvalidResponse，沒有空行 SDK 不交付而為 Unavailable。
func TestV020CorgiStreamDepth(t *testing.T) {
	for _, tc := range []struct {
		name, tail string
		kind       rudy.ErrorKind
	}{{"有空行", "\n\n", rudy.InvalidResponse}, {"無空行", "", rudy.Unavailable}} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t)
			g.set(rudytest.Stream, func(c *call) {
				c.edit(func(http.Header, []byte) []byte {
					return []byte(`data: {"task":{"metadata":` + strings.Repeat("[", 20000) + tc.tail)
				})
			})
			res, err := runner.Runner{}.Run(t.Context(), g.source, req("deep-stream"), rudy.RunOptions{OnEvent: v020Events})
			if !errors.Is(err, tc.kind) || !errors.Is(err, rudy.UnknownOutcome) || res.Status != rudy.StatusUnknown {
				t.Errorf("%q, %v", res.Status, err)
			}
			if n := g.v020Snapshot()[rudytest.Stream]; n != 1 {
				t.Errorf("%d 次", n)
			}
		})
	}
}
