// RU-10：設定檢查、名片來源與重取、同源限制與名片查取錯誤（A03、A04、A05）。
package agent_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
)

// ---- 名片操作的共用斷言 ----

// discoverFails 要求 Discover、CheckConnection 與需要名片的 Send 都以同一分類失敗且沒有送件。
func discoverFails(t *testing.T, f *fake, source rudy.Source, kinds ...rudy.ErrorKind) {
	t.Helper()
	client := newClient(t, source)
	ctx := testContext(t)
	_, err := client.Discover(ctx)
	assertKinds(t, err, kinds...)
	assertNoLeak(t, err)
	err = client.CheckConnection(ctx)
	assertKinds(t, err, kinds...)
	assertNoLeak(t, err)
	sendFailsOnCard(t, f, client, kinds...)
}

// sendFailsOnCard 要求 Send 因名片未通過而停在送件之前。
func sendFailsOnCard(t *testing.T, f *fake, client *agent.Client, kinds ...rudy.ErrorKind) {
	t.Helper()
	res, err := client.Send(testContext(t), newRequest())
	assertKinds(t, err, kinds...)
	assertNoLeak(t, err)
	assertStatus(t, res.Status, rudy.StatusNotSent)
	if res.Task != nil || res.TaskID != "" {
		t.Errorf("not_sent 不得附任務紀錄：%s", marshal(res.Task))
	}
	if n := len(f.ops(opSend)); n != 0 {
		t.Errorf("名片未通過仍送件 %d 次", n)
	}
}

// needCard 讓來源走需要名片的路徑：不指定繫結。
func needCard(source rudy.Source) rudy.Source {
	source.Protocol = ""
	return source
}

// ---- 設定 ----

func TestNewChecksSettingsOnly(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	source := f.source()
	source.CardTrust = rudy.CardTrust{SigningKeyRef: cardKeyRef, Digest: digestOf([]byte("x"))}
	newClient(t, source)
	newClient(t, needCard(f.source()))
	if n := creds(source).total(); n != 0 {
		t.Errorf("New 取了 %d 次憑證", n)
	}
	f.assertNoConnections(t)
}

func TestNewRejectsInvalidSettings(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	cases := []struct {
		name string
		edit func(s *rudy.Source)
		want rudy.ErrorKind
	}{
		{"模型來源", func(s *rudy.Source) { s.Kind, s.Model, s.Protocol = rudy.SourceModel, "m", rudy.ChatCompletions }, rudy.InvalidConfig},
		{"Corgi 來源", func(s *rudy.Source) {
			s.Kind, s.Protocol, s.Corgi = rudy.SourceCorgi, "", &rudy.CorgiConfig{ProjectID: "p", Alias: "a"}
		}, rudy.InvalidConfig},
		{"模型協定", func(s *rudy.Source) { s.Protocol = rudy.Responses }, rudy.InvalidConfig},
		{"缺少來源 ID", func(s *rudy.Source) { s.ID = "" }, rudy.InvalidConfig},
		{"摘要格式", func(s *rudy.Source) { s.CardTrust.Digest = "sha256:ABC" }, rudy.InvalidConfig},
		{"名片位址不同埠", func(s *rudy.Source) { s.CardTrust.URL = "http://127.0.0.1:1" + wellKnown }, rudy.EndpointDenied},
		{"名片位址不同主機", func(s *rudy.Source) { s.CardTrust.URL = "https://card.example.invalid/card.json" }, rudy.EndpointDenied},
		{"名片位址不同 scheme", func(s *rudy.Source) {
			s.CardTrust.URL = "https" + strings.TrimPrefix(f.cardURL(), "http")
		}, rudy.EndpointDenied},
		{"名片位址未列入內網 HTTP", func(s *rudy.Source) { s.CardTrust.URL = f.server.URL + "/cards/other.json" }, rudy.EndpointDenied},
		{"端點未核准", func(s *rudy.Source) { s.Network.PrivateHTTPEndpoints = nil }, rudy.EndpointDenied},
	}
	for _, c := range cases {
		source := f.source()
		c.edit(&source)
		client, err := agent.New(source)
		if !errors.Is(err, c.want) || client != nil {
			t.Errorf("%s：client=%v err=%v，預期 %v", c.name, client != nil, err, c.want)
		}
	}
	f.assertNoConnections(t)
}

// 預設名片位址未列入內網 HTTP 核准清單時，需要名片的操作一律不連線。
func TestDefaultCardURLMustBeApproved(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		source.Network.PrivateHTTPEndpoints = []string{f.endpoint()}
		discoverFails(t, f, needCard(source), rudy.EndpointDenied)
		f.assertNoConnections(t)
	})
}

// 繫結已指定且沒有名片信任設定時，Send 不需要名片。
func TestSendWithoutCard(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.onCard(func(c *call) { c.plain(500) })
		source := f.source()
		source.Network.PrivateHTTPEndpoints = []string{f.endpoint()}
		client := newClient(t, source)
		for range 2 {
			res, err := client.Send(testContext(t), newRequest())
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", b.protocol, rudy.StatusAccepted))
		}
		f.assertCounts(t, 0, 2, 0, 0)
	})
}

// ---- 名片來源與重取 ----

func TestDiscover(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		// 刻意保留多餘空白與未知欄位，Raw 須是收到的原始位元組。
		raw := []byte("\n  " + strings.Replace(string(marshal(f.cardDoc())), `{`, `{ "x-synthetic" : 1.00 ,`, 1) + " \n")
		f.setCard(raw)
		card, err := newClient(t, f.source()).Discover(testContext(t))
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		if card.Name != "synthetic-agent" || card.Version != "7.1.0" || card.Protocol != b.protocol || card.Tenant != "" || card.Streaming {
			t.Errorf("名片摘要不符：name=%q version=%q protocol=%q tenant=%q streaming=%v",
				card.Name, card.Version, card.Protocol, card.Tenant, card.Streaming)
		}
		for _, mode := range []string{"text/plain", "application/json"} {
			if !slices.Contains(card.InputModes, mode) {
				t.Errorf("InputModes %v 缺少 %q", card.InputModes, mode)
			}
		}
		if card.Trust.Signed || card.Trust.Digest {
			t.Errorf("沒有信任設定卻宣稱已核對：%+v", card.Trust)
		}
		if !bytes.Equal(card.Raw, raw) {
			t.Errorf("Raw 不是原始位元組：%q", card.Raw)
		}
		f.assertCounts(t, 1, 0, 0, 0)
		if got := f.last(t, opCard); got.method != http.MethodGet || got.path != wellKnown || got.query != "" {
			t.Errorf("名片請求 %s %s?%s", got.method, got.path, got.query)
		}
		if got := f.last(t, opCard).header.Get("Authorization"); got != "Bearer "+secretKey {
			t.Errorf("名片請求須使用來源憑證，Authorization = %q", got)
		}
	})
}

func TestDiscoverStreamingFlag(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	f.editCard(func(doc map[string]any) { doc["capabilities"] = map[string]any{"streaming": true} })
	card, err := newClient(t, f.source()).Discover(testContext(t))
	if err != nil || !card.Streaming {
		t.Errorf("Streaming=%v err=%v", card.Streaming, err)
	}
}

func TestCustomCardURL(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.cardPath = "/cards/synthetic-agent.json" // 尚無請求，可直接改。
		source := f.source()
		source.CardTrust.URL = f.cardURL()
		client := newClient(t, source)
		ctx := testContext(t)
		if err := client.CheckConnection(ctx); err != nil {
			t.Fatalf("CheckConnection: %v", err)
		}
		if _, err := client.Send(ctx, newRequest()); err != nil {
			t.Fatalf("Send: %v", err)
		}
		f.assertCounts(t, 1, 1, 0, 0)
	})
}

// Send 沿用已核對的名片，Discover 與 CheckConnection 每次重取。
func TestCardReuseAndRefetch(t *testing.T) {
	t.Parallel()
	needs := map[string]func(f *fake) rudy.Source{
		"繫結空白": func(f *fake) rudy.Source { return needCard(f.source()) },
		"指定摘要": func(f *fake) rudy.Source {
			s := f.source()
			s.CardTrust.Digest = digestOf(marshal(f.cardDoc()))
			return s
		},
		"指定名片位址": func(f *fake) rudy.Source {
			s := f.source()
			s.CardTrust.URL = f.cardURL()
			return s
		},
	}
	for name, source := range needs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, jsonRPC)
			client := newClient(t, source(f))
			ctx := testContext(t)
			send := func() {
				t.Helper()
				if _, err := client.Send(ctx, newRequest()); err != nil {
					t.Fatalf("Send: %v", err)
				}
			}
			send()
			send()
			f.assertCounts(t, 1, 2, 0, 0)
			for range 2 {
				if _, err := client.Discover(ctx); err != nil {
					t.Fatalf("Discover: %v", err)
				}
			}
			if err := client.CheckConnection(ctx); err != nil {
				t.Fatalf("CheckConnection: %v", err)
			}
			send()
			f.assertCounts(t, 4, 3, 0, 0)
		})
	}
}

func TestSendReusesDiscoveredCard(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	client := newClient(t, needCard(f.source()))
	ctx := testContext(t)
	if _, err := client.Discover(ctx); err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if _, err := client.Send(ctx, newRequest()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	f.assertCounts(t, 1, 1, 0, 0)
}

// 未通過的名片不得被快取。
func TestFailedCardIsNotCached(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	good := marshal(f.cardDoc())
	source := f.source()
	source.CardTrust.Digest = digestOf(good)
	f.editCard(func(doc map[string]any) { doc["name"] = "tampered" })
	client := newClient(t, source)
	sendFailsOnCard(t, f, client, rudy.VerificationFailed)
	f.setCard(good)
	if _, err := client.Send(testContext(t), newRequest()); err != nil {
		t.Fatalf("名片恢復後 Send: %v", err)
	}
	f.assertCounts(t, 2, 1, 0, 0)
}

// ---- 名片查取錯誤與重試 ----

// cardAttempts 以 MaxReadRetries 預設值呼叫一次 Discover，回傳名片請求次數。
func cardAttempts(t *testing.T, h handler, edit func(s *rudy.Source), kinds ...rudy.ErrorKind) (int, error) {
	t.Helper()
	f := newFake(t, httpJSON)
	f.onCard(h)
	source := needCard(f.source())
	if edit != nil {
		edit(&source)
	}
	_, err := newClient(t, source).Discover(testContext(t))
	assertKinds(t, err, kinds...)
	assertNoLeak(t, err)
	n := len(f.ops(opCard))
	f.assertCounts(t, n, 0, 0, 0)
	return n, err
}

func status(code int) handler { return func(c *call) { c.plain(code) } }

func TestCardFetchErrors(t *testing.T) {
	t.Parallel()
	body := func(s string) handler { return func(c *call) { writeJSON(c.w, 200, []byte(s)) } }
	cases := []struct {
		name     string
		h        handler
		attempts int
		kinds    []rudy.ErrorKind
	}{
		{"400", status(400), 1, []rudy.ErrorKind{rudy.InvalidRequest}},
		{"401", status(401), 1, []rudy.ErrorKind{rudy.AuthenticationFailed}},
		{"403", status(403), 1, []rudy.ErrorKind{rudy.PermissionDenied}},
		{"404", status(404), 1, []rudy.ErrorKind{rudy.UnsupportedCapability}},
		{"429", status(429), 3, []rudy.ErrorKind{rudy.RateLimited}},
		{"500", status(500), 3, []rudy.ErrorKind{rudy.Unavailable}},
		{"503", status(503), 3, []rudy.ErrorKind{rudy.Unavailable}},
		{"非 JSON", body("<html>" + secretEcho), 1, []rudy.ErrorKind{rudy.InvalidResponse}},
		{"截斷的 JSON", body(`{"name":"` + secretEcho), 1, []rudy.ErrorKind{rudy.InvalidResponse}},
		{"型別不符", body(`["` + secretEcho + `"]`), 1, []rudy.ErrorKind{rudy.InvalidResponse}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if n, _ := cardAttempts(t, c.h, nil, c.kinds...); n != c.attempts {
				t.Errorf("名片請求 %d 次，預期 %d 次", n, c.attempts)
			}
			f := newFake(t, httpJSON)
			f.onCard(c.h)
			sendFailsOnCard(t, f, newClient(t, needCard(f.source())), c.kinds...)
		})
	}
}

// 名片欄位重複時無法確認來源的意思，不送件。
func TestAmbiguousCard(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, name := range []string{"SupportedInterfaces", "CAPABILITIES"} {
			f := newFake(t, b)
			f.setCard(f.editCard(func(doc map[string]any) { doc[name] = nil }))
			discoverFails(t, f, needCard(f.source()), rudy.InvalidResponse)
		}
	})
}

func TestCardFetchRetryDisabled(t *testing.T) {
	t.Parallel()
	n, _ := cardAttempts(t, status(503), func(s *rudy.Source) { s.MaxReadRetries = new(0) }, rudy.Unavailable)
	if n != 1 {
		t.Errorf("停用重試仍請求 %d 次", n)
	}
}

func TestCardFetchRecovers(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.onCard(func(c *call) {
			if c.n < 3 {
				c.plain(503)
				return
			}
			writeJSON(c.w, 200, marshal(f.cardDoc()))
		})
		if _, err := newClient(t, needCard(f.source())).Send(testContext(t), newRequest()); err != nil {
			t.Fatalf("Send: %v", err)
		}
		f.assertCounts(t, 3, 1, 0, 0)
	})
}

func TestCardFetchHonorsRetryAfter(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	f.onCard(func(c *call) {
		if c.n == 1 {
			c.w.Header().Set("Retry-After", "1")
			c.plain(429)
			return
		}
		writeJSON(c.w, 200, marshal(f.cardDoc()))
	})
	if _, err := newClient(t, f.source()).Discover(testContext(t)); err != nil {
		t.Fatalf("Discover: %v", err)
	}
	calls := f.ops(opCard)
	if len(calls) != 2 {
		t.Fatalf("名片請求 %d 次，預期 2 次", len(calls))
	}
	if gap := calls[1].at.Sub(calls[0].at); gap < 900*time.Millisecond {
		t.Errorf("未遵守 Retry-After，只隔 %v", gap)
	}
}

// Retry-After 超過剩餘期限時不再重試。
func TestCardFetchRetryAfterBeyondDeadline(t *testing.T) {
	t.Parallel()
	start := time.Now()
	n, err := cardAttempts(t, func(c *call) {
		c.w.Header().Set("Retry-After", "30")
		c.plain(429)
	}, func(s *rudy.Source) { s.Timeouts.Discover = 3 * time.Second }, rudy.RateLimited)
	if n != 1 || time.Since(start) > 2*time.Second {
		t.Errorf("請求 %d 次，耗時 %v", n, time.Since(start))
	}
	if d := sourceError(t, err).RetryAfter; d == nil || *d != 30*time.Second {
		t.Errorf("RetryAfter = %v，預期 30s", d)
	}
}

func TestCardFetchTimeoutAndCancel(t *testing.T) {
	t.Parallel()
	hang := func(c *call) { c.hang() }

	t.Run("逾時", func(t *testing.T) {
		t.Parallel()
		f := newFake(t, httpJSON)
		f.onCard(hang)
		source := needCard(f.source())
		source.Timeouts.Discover = 300 * time.Millisecond
		sendFailsOnCard(t, f, newClient(t, source), rudy.Timeout)
	})
	t.Run("呼叫端取消", func(t *testing.T) {
		t.Parallel()
		f := newFake(t, httpJSON)
		ctx, cancel := context.WithCancel(testContext(t))
		f.onCard(func(c *call) { cancel(); c.hang() })
		res, err := newClient(t, needCard(f.source())).Send(ctx, newRequest())
		if !errors.Is(err, context.Canceled) || errors.Is(err, rudy.UnknownOutcome) {
			t.Errorf("err = %v", err)
		}
		assertStatus(t, res.Status, rudy.StatusNotSent)
		f.assertCounts(t, 1, 0, 0, 0)
	})
}

// ---- 目的地 ----

func TestCardRedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	for _, code := range []int{302, 307} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			trap := newFake(t, httpJSON)
			f := newFake(t, httpJSON)
			f.onCard(func(c *call) { http.Redirect(c.w, c.r, trap.cardURL(), code) })
			source := needCard(f.source())
			source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.endpoint(), trap.cardURL())
			discoverFails(t, f, source, rudy.EndpointDenied)
			trap.assertNoConnections(t)
		})
	}
}

// ---- TLS、標頭與企業金鑰 ----

func TestCustomRootCAAndHeaders(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := startFake(t, b, true)
		source := needCard(f.source())
		source.Network.PrivateHTTPEndpoints = nil
		source.Network.Headers = http.Header{"X-Synthetic-Tenant": {"synthetic-header"}}
		source.APIKeyHeader = "X-Synthetic-Key"
		pool := x509.NewCertPool()
		pool.AddCert(f.server.Certificate())
		source.Runtime.RootCAs = pool
		if _, err := newClient(t, source).Send(testContext(t), newRequest()); err != nil {
			t.Fatalf("Send: %v", err)
		}
		f.assertCounts(t, 1, 1, 0, 0)
		for _, op := range []opKind{opCard, opSend} {
			h := f.last(t, op).header
			if h.Get("X-Synthetic-Key") != secretKey || h.Get("Authorization") != "" {
				t.Errorf("%s 憑證標頭不符：%v", op, h)
			}
		}
		if h := f.last(t, opSend).header; h.Get("X-Synthetic-Tenant") != "synthetic-header" {
			t.Errorf("缺少自訂標頭：%v", h)
		}
	})
}

func TestUntrustedCertificateIsNotSent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := startFake(t, b, true)
		for _, source := range []rudy.Source{f.source(), needCard(f.source())} {
			source.Network.PrivateHTTPEndpoints = nil
			res, err := newClient(t, source).Send(testContext(t), newRequest())
			assertKinds(t, err, rudy.InvalidConfig)
			assertNoLeak(t, err)
			assertStatus(t, res.Status, rudy.StatusNotSent)
			if res.Task != nil {
				t.Error("not_sent 不得附任務紀錄")
			}
		}
		f.assertCounts(t, 0, 0, 0, 0)
	})
}

// ---- 並行 ----

func TestConcurrentSend(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		client := newClient(t, needCard(f.source()))
		ctx := testContext(t)
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				if res, err := client.Send(ctx, newRequest()); err != nil || res.Status != rudy.StatusAccepted {
					t.Errorf("Send: %q %v", res.Status, err)
				}
			}()
			go func() {
				defer wg.Done()
				if _, err := client.Discover(ctx); err != nil {
					t.Errorf("Discover: %v", err)
				}
			}()
		}
		wg.Wait()
		if n := len(f.ops(opSend)); n != 8 {
			t.Errorf("送件 %d 次，預期 8 次", n)
		}
	})
}

// ---- 主機大小寫與結尾斜線 ----

// localhostFake 在 localhost 的兩個位址族同時接聽同一埠。
func localhostFake(t *testing.T, b binding) (*fake, string) {
	t.Helper()
	for range 10 {
		f := newFake(t, b)
		_, port, err := net.SplitHostPort(f.server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		v6, err := net.Listen("tcp", "[::1]:"+port)
		if errors.Is(err, syscall.EADDRINUSE) {
			continue // 其他程式占用同一埠時，連線會落到該程式。
		}
		if err == nil {
			server := &http.Server{Handler: f.server.Config.Handler, ErrorLog: quiet}
			go server.Serve(v6)
			t.Cleanup(func() { server.Close() })
		}
		return f, "http://localhost:" + port
	}
	t.Fatal("找不到兩個位址族皆可用的埠")
	return nil, ""
}

func TestInterfaceURLIgnoresTrailingSlashAndHostCase(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		cases := []struct{ name, endpointPath, cardHost, cardPath string }{
			{"名片多斜線", basePath, "LocalHost", basePath + "/"},
			{"設定多斜線", basePath + "/", "LOCALHOST", basePath},
		}
		for _, c := range cases {
			f, origin := localhostFake(t, b)
			endpoint := origin + c.endpointPath
			listed := strings.Replace(origin, "localhost", c.cardHost, 1) + c.cardPath
			f.editCard(func(doc map[string]any) { doc["supportedInterfaces"] = []any{iface(listed, b.card)} })
			source := needCard(f.source())
			source.Endpoint = endpoint
			source.Network.PrivateHTTPEndpoints = []string{endpoint, origin + wellKnown}
			client := newClient(t, source)
			card, err := client.Discover(testContext(t))
			if err != nil || card.Protocol != b.protocol {
				t.Errorf("%s（端點 %s、名片 %s）：protocol=%q err=%v", c.name, endpoint, listed, card.Protocol, err)
				continue
			}
			if c.endpointPath == basePath {
				if _, err := client.Send(testContext(t), newRequest()); err != nil {
					t.Errorf("%s：Send: %v", c.name, err)
				}
				f.assertCounts(t, 1, 1, 0, 0)
			}
		}
	})
}

func TestCardFetchRevokedCredential(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	source := needCard(f.source())
	creds(source).revoke(credRef)
	sendFailsOnCard(t, f, newClient(t, source), rudy.AuthenticationFailed)
	f.assertNoConnections(t)
}

// 有已核對的名片時一律套用，即使繫結已指定、不需要名片。
func TestSendAppliesVerifiedCard(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.editCard(func(doc map[string]any) {
			doc["supportedInterfaces"] = []any{tenantIface(f.endpoint(), b.card, "synthetic-tenant")}
		})
		source := f.source()
		client := newClient(t, source)
		ctx := testContext(t)
		attachment := newRequest()
		attachment.Attachments = []rudy.Attachment{{Name: "a.png", MediaType: "image/png", Data: []byte("x")}}

		// 尚無名片：不取名片、沒有租戶、不檢查附件類型。
		if _, err := client.Send(ctx, attachment); err != nil {
			t.Fatalf("Send: %v", err)
		}
		f.assertCounts(t, 0, 1, 0, 0)
		if c := f.last(t, opSend); c.tenant != "" {
			t.Errorf("沒有名片卻帶租戶 %q", c.tenant)
		}

		if _, err := client.Discover(ctx); err != nil {
			t.Fatalf("Discover: %v", err)
		}
		verify := func() {
			t.Helper()
			res, err := client.Send(ctx, newRequest())
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			assertRecord(t, res, wantRecord(source, newRequest(), taskID, "synthetic-tenant", b.protocol, rudy.StatusAccepted))
			if c := f.last(t, opSend); c.tenant != "synthetic-tenant" {
				t.Errorf("租戶 %q", c.tenant)
			}
			res, err = client.Send(ctx, attachment)
			assertKinds(t, err, rudy.UnsupportedCapability)
			assertStatus(t, res.Status, rudy.StatusNotSent)
		}
		verify()

		// Discover 失敗不作廢先前已核對的名片。
		f.onCard(func(c *call) { c.plain(403) })
		if _, err := client.Discover(ctx); !errors.Is(err, rudy.PermissionDenied) {
			t.Errorf("Discover: %v", err)
		}
		if err := client.CheckConnection(ctx); !errors.Is(err, rudy.PermissionDenied) {
			t.Errorf("CheckConnection: %v", err)
		}
		verify()
		f.assertCounts(t, 3, 3, 0, 0)
	})
}

// HTTP+JSON 以租戶組路徑，含 . 或 .. 段落的租戶不得送件。
func TestTenantPathSegments(t *testing.T) {
	t.Parallel()
	for name, tenant := range map[string]string{"點": ".", "兩點": "..", "中段兩點": "a/../b", "中段單點": "a/./b"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, httpJSON)
			f.editCard(func(doc map[string]any) {
				doc["supportedInterfaces"] = []any{tenantIface(f.endpoint(), httpJSON.card, tenant)}
			})
			sendFailsOnCard(t, f, newClient(t, needCard(f.source())), rudy.EndpointDenied)
			f.assertCounts(t, len(f.ops(opCard)), 0, 0, 0)
		})
	}
}
