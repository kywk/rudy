package model_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

var modelList = marshal(map[string]any{"object": "list", "data": []any{
	map[string]any{"id": "synthetic-a", "object": "model", "created": 1, "owned_by": "owner-a"},
	map[string]any{"id": "synthetic-b", "object": "model", "created": 2, "owned_by": "owner-b"},
}})

var readOps = []struct {
	name string
	run  func(context.Context, *model.Client) error
}{
	{"check", func(ctx context.Context, c *model.Client) error { return c.CheckConnection(ctx) }},
	{"discover", func(ctx context.Context, c *model.Client) error { _, err := c.Discover(ctx); return err }},
}

// eachRead 走過兩種協定與兩種唯讀操作。
func eachRead(t *testing.T, run func(t *testing.T, p protocol, op func(context.Context, *model.Client) error)) {
	t.Helper()
	each(t, func(t *testing.T, p protocol) {
		for _, op := range readOps {
			t.Run(op.name, func(t *testing.T) {
				t.Parallel()
				run(t, p, op.run)
			})
		}
	})
}

// assertModelsOnly 確認只打 GET /models，沒有降級成推論。
func assertModelsOnly(t *testing.T, f *fake, want int) {
	t.Helper()
	records := f.requests()
	if len(records) != want {
		t.Errorf("實收 %d 次，預期 %d 次", len(records), want)
	}
	for _, r := range records {
		if r.method != http.MethodGet || r.path != "/deploy/v1/models" || len(r.body) != 0 {
			t.Errorf("唯讀操作送出 %s %s（本文 %d 位元組）", r.method, r.path, len(r.body))
		}
		if r.header.Get("Authorization") != "Bearer "+secretKey {
			t.Error("缺少執行期憑證")
		}
	}
}

func TestReadSuccess(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, modelList))
		client := newClient(t, newSource(f.endpoint(), p.protocol))
		if err := client.CheckConnection(t.Context()); err != nil {
			t.Fatal(err)
		}
		assertModelsOnly(t, f, 1)
		got, err := client.Discover(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := []model.Info{{ID: "synthetic-a", OwnedBy: "owner-a"}, {ID: "synthetic-b", OwnedBy: "owner-b"}}
		if !slices.Equal(got, want) {
			t.Errorf("Discover = %v", got)
		}
		assertModelsOnly(t, f, 2)
	})
}

// 清單裡沒有設定的模型，不代表連線檢查失敗時可以改用推論；空清單仍是有效回覆。
func TestDiscoverEmpty(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, []byte(`{"object":"list","data":[]}`)))
		got, err := newClient(t, newSource(f.endpoint(), p.protocol)).Discover(t.Context())
		if err != nil || len(got) != 0 {
			t.Errorf("Discover = %v, %v", got, err)
		}
		assertModelsOnly(t, f, 1)
	})
}

func TestReadRetryLimits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		limit *int
		want  int
	}{{"預設", nil, 3}, {"停用", new(0), 1}, {"一次", new(1), 2}}
	failures := []struct {
		name   string
		status int // 0 表示直接斷線。
		kind   rudy.ErrorKind
	}{
		{"429", 429, rudy.RateLimited},
		{"503", 503, rudy.Unavailable},
		{"408", 408, rudy.Timeout},
		{"斷線", 0, rudy.Unavailable},
	}
	eachRead(t, func(t *testing.T, p protocol, run func(context.Context, *model.Client) error) {
		for _, failure := range failures {
			for _, tc := range cases {
				t.Run(failure.name+"/"+tc.name, func(t *testing.T) {
					t.Parallel()
					h := reply(failure.status, errorBody("synthetic_code"))
					if failure.status == 0 {
						h = hijack(t, "")
					}
					f := newFake(t, h)
					source := newSource(f.endpoint(), p.protocol)
					source.MaxReadRetries = tc.limit
					err := run(t.Context(), newClient(t, source))
					assertKinds(t, err, failure.kind)
					assertNoLeak(t, err)
					assertModelsOnly(t, f, tc.want)
				})
			}
		}
	})
}

func TestReadRecovers(t *testing.T) {
	t.Parallel()
	eachRead(t, func(t *testing.T, p protocol, run func(context.Context, *model.Client) error) {
		f := newFake(t, func(w http.ResponseWriter, _ *http.Request, n int, _ []byte) {
			if n == 1 {
				writeJSON(w, 502, errorBody("synthetic_code"))
				return
			}
			writeJSON(w, 200, modelList)
		})
		if err := run(t.Context(), newClient(t, newSource(f.endpoint(), p.protocol))); err != nil {
			t.Fatal(err)
		}
		assertModelsOnly(t, f, 2)
	})
}

func TestReadRetryAfter(t *testing.T) {
	t.Parallel()
	limited := func(after string, succeed bool) handler {
		return func(w http.ResponseWriter, _ *http.Request, n int, _ []byte) {
			if n > 1 && succeed {
				writeJSON(w, 200, modelList)
				return
			}
			w.Header().Set("Retry-After", after)
			writeJSON(w, 429, errorBody("rate_limit_exceeded"))
		}
	}
	eachRead(t, func(t *testing.T, p protocol, run func(context.Context, *model.Client) error) {
		t.Run("遵守等待", func(t *testing.T) {
			t.Parallel()
			f := newFake(t, limited("1", true))
			if err := run(t.Context(), newClient(t, newSource(f.endpoint(), p.protocol))); err != nil {
				t.Fatal(err)
			}
			assertModelsOnly(t, f, 2)
			if r := f.requests(); len(r) == 2 && r[1].at.Sub(r[0].at) < time.Second {
				t.Errorf("早於 Retry-After 重試: %v", r[1].at.Sub(r[0].at))
			}
		})
		t.Run("超過期限即停止", func(t *testing.T) {
			t.Parallel()
			f := newFake(t, limited("3600", false))
			client := newClient(t, newSource(f.endpoint(), p.protocol))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			start := time.Now()
			err := run(ctx, client)
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Errorf("不應空等到期限: %v", elapsed)
			}
			assertKinds(t, err, rudy.RateLimited)
			if d := sourceError(t, err); d.RetryAfter == nil || *d.RetryAfter != time.Hour {
				t.Error("未保留 Retry-After")
			}
			assertModelsOnly(t, f, 1)
		})
	})
}

// 永久錯誤不重試。404、405、501 為缺少能力，不改用推論。
func TestReadPermanentErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status int
		kind   rudy.ErrorKind
	}{
		{404, rudy.UnsupportedCapability},
		{405, rudy.UnsupportedCapability},
		{501, rudy.UnsupportedCapability},
		{400, rudy.InvalidRequest},
		{401, rudy.AuthenticationFailed},
		{403, rudy.PermissionDenied},
	}
	eachRead(t, func(t *testing.T, p protocol, run func(context.Context, *model.Client) error) {
		for _, tc := range cases {
			t.Run(http.StatusText(tc.status), func(t *testing.T) {
				f := newFake(t, reply(tc.status, errorBody("synthetic_code")))
				err := run(t.Context(), newClient(t, newSource(f.endpoint(), p.protocol)))
				assertKinds(t, err, tc.kind)
				assertNoLeak(t, err)
				if d := sourceError(t, err); d.HTTPStatus != tc.status {
					t.Errorf("HTTPStatus = %d", d.HTTPStatus)
				}
				assertModelsOnly(t, f, 1)
			})
		}
	})
}

func TestReadInvalidBody(t *testing.T) {
	t.Parallel()
	bodies := map[string]string{"HTML": "<html>" + secretEcho + "</html>", "截斷": `{"object":"list","data":[`, "空本文": ""}
	eachRead(t, func(t *testing.T, p protocol, run func(context.Context, *model.Client) error) {
		for name, body := range bodies {
			t.Run(name, func(t *testing.T) {
				f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) { io.WriteString(w, body) })
				err := run(t.Context(), newClient(t, newSource(f.endpoint(), p.protocol)))
				assertKinds(t, err, rudy.InvalidResponse)
				assertNoLeak(t, err)
				assertModelsOnly(t, f, 1)
			})
		}
	})
}

func TestReadTimeoutAndCancel(t *testing.T) {
	t.Parallel()
	eachRead(t, func(t *testing.T, p protocol, run func(context.Context, *model.Client) error) {
		t.Run("逾時", func(t *testing.T) {
			t.Parallel()
			var f *fake
			f = newFake(t, func(_ http.ResponseWriter, r *http.Request, _ int, _ []byte) { f.hang(r) })
			source := newSource(f.endpoint(), p.protocol)
			source.Timeouts.Discover, source.Timeouts.Query = time.Second, time.Second
			client := newClient(t, source)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			assertKinds(t, run(ctx, client), rudy.Timeout)
			if ctx.Err() != nil {
				t.Error("未採用來源的唯讀期限")
			}
			assertModelsOnly(t, f, 1)
		})
		t.Run("取消", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var f *fake
			f = newFake(t, func(_ http.ResponseWriter, r *http.Request, _ int, _ []byte) {
				cancel()
				f.hang(r)
			})
			err := run(ctx, newClient(t, newSource(f.endpoint(), p.protocol)))
			if !errors.Is(err, context.Canceled) || errors.Is(err, rudy.UnknownOutcome) {
				t.Errorf("預期單純的 context.Canceled: %v", err)
			}
			assertModelsOnly(t, f, 1)
		})
	})
}
