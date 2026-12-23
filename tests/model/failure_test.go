package model_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

type operation struct {
	name string
	run  func(context.Context, *model.Client) (model.Response, error)
}

// Generate、Probe 與 Stream 都是推論，錯誤語意與送出次數相同。
// 使用 stream 的來源須宣告串流能力，其他兩者不受影響。
var inferences = []operation{
	{"generate", func(ctx context.Context, c *model.Client) (model.Response, error) {
		return c.Generate(ctx, textRequest())
	}},
	{"probe", func(ctx context.Context, c *model.Client) (model.Response, error) { return c.Probe(ctx) }},
	{"stream", func(ctx context.Context, c *model.Client) (model.Response, error) {
		return c.Stream(ctx, textRequest(), func(context.Context, rudy.Event) error { return nil })
	}},
}

// failingSource 刻意放寬唯讀重試上限，確認推論仍至多送一次。
func failingSource(f *fake, p protocol) rudy.Source {
	source := newSource(f.endpoint(), p.protocol, rudy.CapabilityStreaming)
	source.MaxReadRetries = new(5)
	return source
}

func assertOnce(t *testing.T, f *fake, p protocol) {
	t.Helper()
	records := f.requests()
	if len(records) != 1 {
		t.Fatalf("推論實收 %d 次，預期 1 次", len(records))
	}
	if records[0].method != http.MethodPost || records[0].path != p.path {
		t.Errorf("請求為 %s %s", records[0].method, records[0].path)
	}
}

func errorBody(code string) []byte {
	return marshal(map[string]any{"error": map[string]any{"code": code, "type": "synthetic_error", "message": secretEcho + " " + secretKey}})
}

func TestProbeSucceeds(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, p.reply(answer{text: "ok", usage: fullUsage()})))
		resp, err := newClient(t, newSource(f.endpoint(), p.protocol)).Probe(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		assertOnce(t, f, p)
		sent := decode(t, f.requests()[0].body)
		if sent["model"] != modelName {
			t.Errorf("model = %v", sent["model"])
		}
		if p.protocol == rudy.Responses && sent["store"] != false {
			t.Errorf("store = %v", sent["store"])
		}
		assertStatus(t, resp.Status, rudy.StatusCompleted)
		assertUsage(t, resp.Usage, fullUsage())
	})
}

func TestHTTPErrors(t *testing.T) {
	t.Parallel()
	rejected, unknown := rudy.StatusRejected, rudy.StatusUnknown
	cases := []struct {
		name       string
		status     int
		code       string
		retryAfter string
		want       rudy.Status
		kinds      []rudy.ErrorKind
	}{
		{"400", 400, "synthetic_code", "", rejected, []rudy.ErrorKind{rudy.InvalidRequest}},
		{"401", 401, "invalid_api_key", "", rejected, []rudy.ErrorKind{rudy.AuthenticationFailed}},
		{"402", 402, "synthetic_code", "", rejected, []rudy.ErrorKind{rudy.QuotaExceeded}},
		{"403", 403, "synthetic_code", "", rejected, []rudy.ErrorKind{rudy.PermissionDenied}},
		{"404", 404, "model_not_found", "", rejected, []rudy.ErrorKind{rudy.InvalidRequest}},
		{"409", 409, "synthetic_code", "", rejected, []rudy.ErrorKind{rudy.InvalidRequest}},
		{"422", 422, "synthetic_code", "", rejected, []rudy.ErrorKind{rudy.InvalidRequest}},
		{"429", 429, "rate_limit_exceeded", "7", rejected, []rudy.ErrorKind{rudy.RateLimited}},
		{"429 額度", 429, "insufficient_quota", "", rejected, []rudy.ErrorKind{rudy.QuotaExceeded}},
		{"501", 501, "synthetic_code", "", rejected, []rudy.ErrorKind{rudy.UnsupportedCapability}},
		{"408", 408, "synthetic_code", "", unknown, []rudy.ErrorKind{rudy.Timeout, rudy.UnknownOutcome}},
		{"500", 500, "server_error", "", unknown, []rudy.ErrorKind{rudy.Unavailable, rudy.UnknownOutcome}},
		{"502", 502, "synthetic_code", "", unknown, []rudy.ErrorKind{rudy.Unavailable, rudy.UnknownOutcome}},
		{"503", 503, "synthetic_code", "0", unknown, []rudy.ErrorKind{rudy.Unavailable, rudy.UnknownOutcome}},
		{"504", 504, "synthetic_code", "", unknown, []rudy.ErrorKind{rudy.Timeout, rudy.UnknownOutcome}},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, op := range inferences {
			for _, tc := range cases {
				t.Run(op.name+"/"+tc.name, func(t *testing.T) {
					t.Parallel()
					f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
						w.Header().Set("X-Request-Id", "req-synthetic-1")
						if tc.retryAfter != "" {
							w.Header().Set("Retry-After", tc.retryAfter)
						}
						writeJSON(w, tc.status, errorBody(tc.code))
					})
					resp, err := op.run(t.Context(), newClient(t, failingSource(f, p)))
					assertOnce(t, f, p)
					assertStatus(t, resp.Status, tc.want)
					assertKinds(t, err, tc.kinds...)
					assertNoLeak(t, err)
					d := sourceError(t, err)
					if d.HTTPStatus != tc.status || d.SourceCode != tc.code || d.TraceID != "req-synthetic-1" {
						t.Errorf("HTTPStatus=%d SourceCode=%q TraceID=%q", d.HTTPStatus, d.SourceCode, d.TraceID)
					}
					switch tc.retryAfter {
					case "":
						if d.RetryAfter != nil {
							t.Errorf("來源沒有提示，RetryAfter=%v", *d.RetryAfter)
						}
					case "7":
						if d.RetryAfter == nil || *d.RetryAfter != 7*time.Second {
							t.Error("未保留 Retry-After")
						}
					}
				})
			}
		}
	})
}

// 代理或閘道回傳非 JSON 的錯誤頁時，仍依狀態碼分類。
func TestNonJSONErrorBody(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status int
		want   rudy.Status
		kinds  []rudy.ErrorKind
	}{
		{429, rudy.StatusRejected, []rudy.ErrorKind{rudy.RateLimited}},
		{403, rudy.StatusRejected, []rudy.ErrorKind{rudy.PermissionDenied}},
		{503, rudy.StatusUnknown, []rudy.ErrorKind{rudy.Unavailable, rudy.UnknownOutcome}},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range cases {
			t.Run(http.StatusText(tc.status), func(t *testing.T) {
				f := newFake(t, reply(tc.status, []byte("<html>"+secretEcho+"</html>")))
				resp, err := newClient(t, failingSource(f, p)).Generate(t.Context(), textRequest())
				assertOnce(t, f, p)
				assertStatus(t, resp.Status, tc.want)
				assertKinds(t, err, tc.kinds...)
				assertNoLeak(t, err)
			})
		}
	})
}

func TestUnparsableSuccess(t *testing.T) {
	t.Parallel()
	bodies := []struct{ name, contentType, body string }{
		{"純文字", "application/json", secretReply},
		{"截斷", "application/json", `{"id":"x","choices":[{"message":{"content":"` + secretReply},
		{"空本文", "application/json", ""},
		{"HTML", "text/html", "<html>" + secretEcho + "</html>"},
		{"陣列", "application/json", "[]"},
		{"空物件", "application/json", "{}"},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, op := range inferences {
			for _, tc := range bodies {
				t.Run(op.name+"/"+tc.name, func(t *testing.T) {
					t.Parallel()
					f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
						w.Header().Set("Content-Type", tc.contentType)
						io.WriteString(w, tc.body)
					})
					resp, err := op.run(t.Context(), newClient(t, failingSource(f, p)))
					assertOnce(t, f, p)
					assertStatus(t, resp.Status, rudy.StatusUnknown)
					assertKinds(t, err, rudy.InvalidResponse, rudy.UnknownOutcome)
					assertNoLeak(t, err)
				})
			}
		}
	})
}

// hijack 讀完請求後直接處理底層連線。
func hijack(t *testing.T, raw string) handler {
	return func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		io.WriteString(conn, raw)
		conn.Close()
	}
}

func TestDisconnect(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, op := range inferences {
			t.Run(op.name+"/回應前", func(t *testing.T) {
				f := newFake(t, hijack(t, ""))
				resp, err := op.run(t.Context(), newClient(t, failingSource(f, p)))
				assertOnce(t, f, p)
				assertStatus(t, resp.Status, rudy.StatusUnknown)
				assertKinds(t, err, rudy.Unavailable, rudy.UnknownOutcome)
				assertNoLeak(t, err)
			})
			t.Run(op.name+"/本文中途", func(t *testing.T) {
				f := newFake(t, hijack(t, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 900\r\n\r\n{\"id\":"))
				resp, err := op.run(t.Context(), newClient(t, failingSource(f, p)))
				assertOnce(t, f, p)
				assertStatus(t, resp.Status, rudy.StatusUnknown)
				// 讀本文時中斷，視為中斷或格式錯誤皆可。
				kind := rudy.Unavailable
				if errors.Is(err, rudy.InvalidResponse) {
					kind = rudy.InvalidResponse
				}
				assertKinds(t, err, kind, rudy.UnknownOutcome)
				assertNoLeak(t, err)
			})
		}
	})
}

func TestInferenceDeadlines(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, op := range inferences {
			t.Run(op.name+"/推論期限", func(t *testing.T) {
				t.Parallel()
				var f *fake
				f = newFake(t, func(_ http.ResponseWriter, r *http.Request, _ int, _ []byte) { f.hang(r) })
				source := failingSource(f, p)
				source.Timeouts.Inference = time.Second
				client := newClient(t, source)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				resp, err := op.run(ctx, client)
				assertOnce(t, f, p)
				assertStatus(t, resp.Status, rudy.StatusUnknown)
				assertKinds(t, err, rudy.Timeout, rudy.UnknownOutcome)
				assertNoLeak(t, err)
				if ctx.Err() != nil {
					t.Error("未採用來源的推論期限")
				}
			})
			t.Run(op.name+"/呼叫端期限較早", func(t *testing.T) {
				t.Parallel()
				var f *fake
				f = newFake(t, func(_ http.ResponseWriter, r *http.Request, _ int, _ []byte) { f.hang(r) })
				client := newClient(t, failingSource(f, p))
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				resp, err := op.run(ctx, client)
				assertOnce(t, f, p)
				assertStatus(t, resp.Status, rudy.StatusUnknown)
				assertKinds(t, err, rudy.Timeout, rudy.UnknownOutcome)
				assertNoLeak(t, err)
			})
			t.Run(op.name+"/送出後取消", func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var f *fake
				f = newFake(t, func(_ http.ResponseWriter, r *http.Request, _ int, _ []byte) {
					cancel()
					f.hang(r)
				})
				resp, err := op.run(ctx, newClient(t, failingSource(f, p)))
				assertOnce(t, f, p)
				assertStatus(t, resp.Status, rudy.StatusUnknown)
				if !errors.Is(err, context.Canceled) {
					t.Errorf("應符合 context.Canceled: %v", err)
				}
				assertKinds(t, err, rudy.UnknownOutcome)
				assertNoLeak(t, err)
			})
		}
	})
}

// 重新導向不得跟隨。狀態值在行為約定中未定義，這裡不斷言。
func TestRedirectNotFollowed(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, func(w http.ResponseWriter, r *http.Request, _ int, _ []byte) {
			http.Redirect(w, r, "/deploy/v1/elsewhere", http.StatusTemporaryRedirect)
		})
		_, err := newClient(t, failingSource(f, p)).Generate(t.Context(), textRequest())
		assertOnce(t, f, p)
		if !errors.Is(err, rudy.EndpointDenied) {
			t.Errorf("預期 EndpointDenied: %v", err)
		}
		assertNoLeak(t, err)
	})
}

// 取得連線前的失敗一律 not_sent，不得標為結果不明。
func TestNotSent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, op := range inferences {
			t.Run(op.name+"/連線被拒", func(t *testing.T) {
				server := httptest.NewServer(http.NotFoundHandler())
				endpoint := server.URL + "/deploy/v1"
				server.Close()
				resp, err := op.run(t.Context(), newClient(t, newSource(endpoint, p.protocol, rudy.CapabilityStreaming)))
				assertStatus(t, resp.Status, rudy.StatusNotSent)
				assertKinds(t, err, rudy.Unavailable)
				assertNoLeak(t, err)
			})
			t.Run(op.name+"/憑證不受信任", func(t *testing.T) {
				var served atomic.Int32
				server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) }))
				defer server.Close()
				source := newSource(server.URL+"/deploy/v1", p.protocol, rudy.CapabilityStreaming)
				source.Network.PrivateHTTPEndpoints = nil // 僅適用 HTTP，內網 HTTPS 由 Allowlist 核准。
				resp, err := op.run(t.Context(), newClient(t, source))
				assertStatus(t, resp.Status, rudy.StatusNotSent)
				assertKinds(t, err, rudy.InvalidConfig)
				assertNoLeak(t, err)
				if served.Load() != 0 {
					t.Error("TLS 驗證失敗仍送出請求")
				}
			})
			t.Run(op.name+"/取憑證失敗", func(t *testing.T) {
				f := newFake(t, nil)
				source := newSource(f.endpoint(), p.protocol, rudy.CapabilityStreaming)
				const detail = "synthetic-vault-detail"
				source.Runtime.Credentials = &resolver{value: func(int) (string, error) {
					return "", errors.New(detail + " " + secretKey)
				}}
				resp, err := op.run(t.Context(), newClient(t, source))
				assertStatus(t, resp.Status, rudy.StatusNotSent)
				assertKinds(t, err, rudy.AuthenticationFailed)
				assertNoLeak(t, err, detail)
				if f.count() != 0 {
					t.Errorf("取不到憑證仍送出 %d 次", f.count())
				}
			})
			t.Run(op.name+"/事先取消", func(t *testing.T) {
				f := newFake(t, nil)
				client := newClient(t, newSource(f.endpoint(), p.protocol, rudy.CapabilityStreaming))
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				resp, err := op.run(ctx, client)
				assertStatus(t, resp.Status, rudy.StatusNotSent)
				if !errors.Is(err, context.Canceled) || errors.Is(err, rudy.UnknownOutcome) {
					t.Errorf("預期單純的 context.Canceled: %v", err)
				}
				f.assertNoConnections(t)
			})
		}
	})
}
