// 回應上限：五種協定經 Run，超過時停止讀取且不重送。
package candidate_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/runner"
)

const responseLimit = 64 << 10

func TestResponseLimit(t *testing.T) {
	flood := func(w http.ResponseWriter, compress bool) {
		w.Header().Set("Content-Type", "application/json")
		body := []byte(`{"padding":"` + strings.Repeat("x", responseLimit) + `"}`)
		if compress {
			var small bytes.Buffer
			z := gzip.NewWriter(&small)
			z.Write(body)
			z.Close()
			w.Header().Set("Content-Encoding", "gzip")
			body = small.Bytes()
		}
		w.Write(body)
	}
	for _, protocol := range protocols {
		for _, tc := range []struct {
			name     string
			compress bool
		}{{"原文", false}, {"壓縮後未超過", true}} {
			t.Run(protocol+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, protocol)
				e.source.Network.MaxResponseBytes = responseLimit
				if res, err := e.run(t); err != nil || res.Status != rudy.StatusCompleted {
					t.Fatalf("未超過上限：%+v, %v", res, err)
				}
				e.hook = func(w http.ResponseWriter, r *http.Request) bool {
					if isWork(r) {
						flood(w, tc.compress)
						return true
					}
					return false
				}
				before := e.works()
				res, err := e.run(t)
				if !errors.Is(err, rudy.InvalidResponse) || !errors.Is(err, rudy.UnknownOutcome) || res.Status != rudy.StatusUnknown {
					t.Errorf("%+v, %v", res, err)
				}
				if n := e.works() - before; n != 1 {
					t.Errorf("送件 %d 次", n)
				}
			})
		}
	}
	t.Run("查詢不重試", func(t *testing.T) {
		e := newEnv(t, "corgi")
		e.source.Network.MaxResponseBytes = responseLimit
		n := 0
		e.hook = func(w http.ResponseWriter, r *http.Request) bool { n++; flood(w, false); return true }
		if res, err := e.run(t); !errors.Is(err, rudy.InvalidResponse) || res.Status != rudy.StatusNotSent || n != 1 {
			t.Errorf("%+v, %v，請求 %d 次", res, err, n)
		}
	})
}

// 剛好等於上限仍是完整回應，少一個位元組即拒絕。
func TestResponseLimitBoundary(t *testing.T) {
	for _, kind := range []string{"一般", "串流"} {
		body, media := `{"id":"1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`, "application/json"
		opts := rudy.RunOptions{}
		if kind == "串流" {
			media, opts.OnEvent = "text/event-stream", func(context.Context, rudy.Event) error { return nil }
			body = `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", media)
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		for _, short := range []int{0, len(body) / 2} {
			source := rudy.Source{ID: "limit", Version: "1", Kind: rudy.SourceModel, Endpoint: srv.URL, Protocol: rudy.ChatCompletions, Model: "m",
				Capabilities: []rudy.Capability{rudy.CapabilityStreaming},
				Network:      rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{srv.URL}, MaxResponseBytes: int64(len(body) - short)}}
			res, err := runner.Runner{}.Run(t.Context(), source, rudy.Request{RequestID: "r", MessageID: "m", Input: rudy.Input{Text: "x"}}, opts)
			if short == 0 && (err != nil || res.Text != "ok") || short != 0 && !errors.Is(err, rudy.InvalidResponse) {
				t.Errorf("%s 上限少 %d：%+v, %v", kind, short, res, err)
			}
		}
	}
	source := rudy.Source{ID: "x", Version: "1", Kind: rudy.SourceModel, Endpoint: "https://model.example.com/v1", Protocol: rudy.ChatCompletions, Model: "m",
		Network: rudy.NetworkPolicy{MaxResponseBytes: -2}}
	if err := source.Validate(); !errors.Is(err, rudy.InvalidConfig) {
		t.Errorf("-1 以外的負數上限：%v", err)
	}
}
