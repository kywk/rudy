package corgi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

// 唯讀請求各自套用共用重試，預設連同首次最多三次。
func TestReadRetries(t *testing.T) {
	t.Parallel()
	run := func(o rudytest.Operation, child bool, call func(*corgi.Client) error) {
		t.Run(string(o), func(t *testing.T) {
			t.Parallel()
			server := rudytest.NewCorgi(t)
			source := server.Source()
			if child {
				source = childSource(source)
				if _, err := newClient(t, source).EnsureSubproject(t.Context(), ensureReq); err != nil {
					t.Fatal(err)
				}
			}
			rec := &recorder{}
			source.Runtime.Observer = rec
			c := newClient(t, source)
			before := server.Count(o)
			server.Fail(o, rudytest.Unavailable(), rudytest.Disconnect())
			if err := call(c); err != nil {
				t.Fatalf("兩次暫時錯誤後應成功：%v", err)
			}
			if got := server.Count(o) - before; got != 3 {
				t.Errorf("請求 %d，應為 3", got)
			}
			if len(rec.got) != 1 || rec.got[0].Retries != 2 || rec.got[0].Failed {
				t.Errorf("觀測：%+v", rec.got)
			}
		})
	}
	discover := func(c *corgi.Client) error { _, err := c.Discover(context.Background()); return err }
	resolve := func(c *corgi.Client) error { _, err := c.Resolve(context.Background()); return err }
	run(rudytest.ListAgents, false, discover)
	run(rudytest.GetAgent, false, resolve)
	run(rudytest.Keys, false, resolve)
	run(rudytest.Card, false, resolve)
	run(rudytest.ListSubprojects, true, func(c *corgi.Client) error { _, _, err := c.FindSubproject(context.Background()); return err })

	t.Run("上限", func(t *testing.T) {
		t.Parallel()
		server := rudytest.NewCorgi(t)
		server.Fail(rudytest.ListAgents, rudytest.Unavailable(), rudytest.Unavailable(), rudytest.Unavailable())
		_, err := newClient(t, server.Source()).Discover(t.Context())
		want(t, err, rudy.Unavailable)
		if server.Count(rudytest.ListAgents) != 3 {
			t.Errorf("請求 %d", server.Count(rudytest.ListAgents))
		}
		server.Fail(rudytest.ListAgents, rudytest.Unavailable())
		_, err = newClient(t, noRetry(server.Source())).Discover(t.Context())
		want(t, err, rudy.Unavailable)
		if server.Count(rudytest.ListAgents) != 4 {
			t.Error("停用重試仍重送")
		}
	})
	t.Run("本文中斷", func(t *testing.T) {
		t.Parallel()
		g := newGateway(t)
		g.set(opList, func(h *hit) {
			if h.n == 1 {
				h.w.Header().Set("Content-Length", "500")
				h.send(200, `{"items":[`)
				h.w.(http.Flusher).Flush()
				h.drop()
			}
			h.send(200, `{"items":[]}`)
		})
		if _, err := newClient(t, g.source()).Discover(t.Context()); err != nil || g.count(opList) != 2 {
			t.Errorf("本文中斷可重試：%v，請求 %d", err, g.count(opList))
		}
	})
}

func TestErrorClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status int
		code   string
		kind   rudy.ErrorKind
	}{
		{400, "synthetic-bad", rudy.InvalidRequest},
		{401, "", rudy.AuthenticationFailed},
		{403, "synthetic-forbidden", rudy.PermissionDenied},
		{404, "", rudy.InvalidRequest},
		{429, "rate-limited", rudy.RateLimited},
		{503, "synthetic-down", rudy.Unavailable},
	} {
		g := newGateway(t)
		g.set(opList, func(h *hit) {
			h.w.Header().Set("Retry-After", "7")
			h.problem(tc.status, tc.code)
		})
		_, err := newClient(t, noRetry(g.source())).Discover(t.Context())
		wantCode(t, err, tc.kind, tc.code)
		d := details(t, err)
		if d.HTTPStatus != tc.status || g.count(opList) != 1 {
			t.Errorf("%d：%+v，請求 %d", tc.status, d, g.count(opList))
		}
		if (tc.status == 429 || tc.status == 503) && (d.RetryAfter == nil || *d.RetryAfter != 7*time.Second) {
			t.Errorf("%d：RetryAfter %v", tc.status, d.RetryAfter)
		}
	}
	// 不可重試的分類即使開啟重試也只送一次。
	server := rudytest.NewCorgi(t)
	c := newClient(t, server.Source())
	server.Fail(rudytest.ListAgents, rudytest.Unauthorized(), rudytest.Forbidden(), rudytest.Malformed())
	for i, kind := range []rudy.ErrorKind{rudy.AuthenticationFailed, rudy.PermissionDenied, rudy.InvalidResponse} {
		_, err := c.Discover(t.Context())
		want(t, err, kind)
		if server.Count(rudytest.ListAgents) != i+1 {
			t.Errorf("%v 重試了：%d", kind, server.Count(rudytest.ListAgents))
		}
	}
}

// 探索、子專案與名片採 Discover 期限，公鑰採 Query 期限。
func TestReadTimeouts(t *testing.T) {
	t.Parallel()
	for _, o := range []rudytest.Operation{rudytest.ListAgents, rudytest.GetAgent, rudytest.Card, rudytest.ListSubprojects, rudytest.Keys} {
		t.Run(string(o), func(t *testing.T) {
			t.Parallel()
			server := rudytest.NewCorgi(t)
			source := noRetry(server.Source())
			source.Timeouts = rudy.Timeouts{Discover: 200 * time.Millisecond, Query: 20 * time.Second, Send: 20 * time.Second}
			if o == rudytest.Keys {
				source.Timeouts.Discover, source.Timeouts.Query = 20*time.Second, 200*time.Millisecond
			}
			if o == rudytest.ListSubprojects {
				source = childSource(source)
			}
			server.Fail(o, rudytest.Stall())
			c := newClient(t, source)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var err error
			if o == rudytest.ListAgents {
				_, err = c.Discover(ctx)
			} else {
				_, err = c.Resolve(ctx)
			}
			want(t, err, rudy.Timeout)
			if ctx.Err() != nil || server.Count(o) != 1 {
				t.Errorf("未採用對應期限：%v，請求 %d", ctx.Err(), server.Count(o))
			}
		})
	}
}

// 錯誤訊息不含憑證、網址、子專案名稱、外部識別碼或來源本文。
func TestRedaction(t *testing.T) {
	t.Parallel()
	leak := func(g *gateway, label string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s 應回錯誤", label)
			return
		}
		text := []string{err.Error(), fmt.Sprintf("%v %+v", err, err)}
		var e *rudy.Error
		if errors.As(err, &e) {
			text = append(text, e.Reason, e.SourceCode, e.TraceID)
		}
		for _, s := range text {
			for _, secret := range []string{secretKey, secretName, secretEcho, external, g.url, strings.TrimPrefix(g.srv.URL, "http://"), basePath} {
				if strings.Contains(s, secret) {
					t.Errorf("%s 洩漏 %q：%s", label, secret, s)
				}
			}
		}
	}
	setups := map[string]func(*gateway){
		"503": func(g *gateway) {
			for _, o := range []op{opList, opSubs} {
				g.set(o, func(h *hit) { h.problem(503, "") })
			}
		},
		"壞本文": func(g *gateway) {
			for _, o := range []op{opList, opSubs} {
				g.set(o, func(h *hit) { h.send(200, secretEcho+secretKey) })
			}
		},
		"斷線": func(g *gateway) {
			for _, o := range []op{opList, opSubs} {
				g.set(o, func(h *hit) { h.drop() })
			}
		},
		"建立失敗": func(g *gateway) {
			g.set(opList, func(h *hit) { h.problem(403, "") })
			g.set(opCreate, func(h *hit) { h.drop() })
		},
		"母專案不符": func(g *gateway) {
			g.existing(sub(child, "project-9", external, "AVAILABLE"))
			g.set(opList, func(h *hit) { h.problem(403, "") })
		},
	}
	for name, setup := range setups {
		g := newGateway(t)
		setup(g)
		c := newClient(t, noRetry(childSource(g.source())))
		for _, o := range operations {
			err := o.run(t.Context(), c)
			// 有些操作在該情境下本來就成功。
			if err != nil {
				leak(g, name+"/"+o.name, err)
			}
		}
		_, err := c.EnsureSubproject(t.Context(), ensureReq)
		leak(g, name, err)
	}
}

func TestObservation(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	rec := &recorder{}
	source := childSource(server.Source())
	source.Runtime.Observer = rec
	c := newClient(t, source)
	// 依序：建立前查無、建立、各操作成功。
	for _, i := range []int{0, 3, 1, 2, 4, 0, 1, 2, 3} {
		before := len(rec.got)
		err := operations[i].run(t.Context(), c)
		if len(rec.got) != before+1 {
			t.Fatalf("%s 觀測 %d 次", operations[i].name, len(rec.got)-before)
		}
		o := rec.got[before]
		if o.Operation != operations[i].name || o.SourceID != source.ID || o.Kind != rudy.SourceCorgi ||
			o.RequestID != "" || o.TaskID != "" || o.Status != "" || o.Verification != "" || o.Retries != 0 {
			t.Errorf("%s 欄位：%+v", operations[i].name, o)
		}
		u := o.Usage
		if u.InputTokens.Value != nil || u.OutputTokens.Value != nil || u.TotalTokens.Value != nil || u.Cost.Value != nil ||
			u.InputTokens.Source != rudy.Unknown || u.Cost.Source != rudy.Unknown {
			t.Errorf("%s 用量應未知：%+v", operations[i].name, u)
		}
		var kind rudy.ErrorKind
		var e *rudy.Error
		if errors.As(err, &e) {
			kind = e.Kind
		}
		if o.Failed != (err != nil) || o.ErrorKind != kind || o.OutcomeUnknown {
			t.Errorf("%s 錯誤欄位：%+v（%v）", operations[i].name, o, err)
		}
	}
	// 送件前就失敗也要觀測。
	fixed := server.Source()
	fixed.Runtime.Observer = rec
	before := len(rec.got)
	newClient(t, fixed).FindSubproject(t.Context())
	newClient(t, source).EnsureSubproject(t.Context(), corgi.SubprojectRequest{})
	if got := rec.got[before:]; len(got) != 2 || got[0].ErrorKind != rudy.InvalidRequest || got[1].ErrorKind != rudy.InvalidRequest {
		t.Errorf("無效請求觀測：%+v", got)
	}
}
