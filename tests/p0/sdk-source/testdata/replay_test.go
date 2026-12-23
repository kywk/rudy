package source_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	corgi "github.com/whippet/corgi/sdks/go"
)

// 固定舊版行為的反例。修正後的上游測試應改為只允許一次建案。
func TestLostResponse(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int32
	}{
		{"create", 2},
		{"send", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					_, _ = io.Copy(io.Discard, r.Body)
					if posts.Add(1) == 1 {
						// 伺服器收完本文後未回應就斷線。
						panic(http.ErrAbortHandler)
					}
				}
				_, _ = io.WriteString(w, "{}")
			}))
			defer server.Close()
			client := corgi.NewClient(server.URL, "synthetic")
			client.HTTPClient = server.Client()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			// 先讀一次，讓 POST 走已用過的 HTTP/1.1 連線。
			if _, err := client.GetSubproject(ctx, "parent", "child"); err != nil {
				t.Fatal(err)
			}
			var err error
			if tc.name == "create" {
				_, err = client.CreateSubproject(ctx, "parent", "external", "demo", "same-key")
			} else {
				agent := corgi.Agent{Alias: "demo", CardURL: server.URL + "/v1/projects/parent/agents/demo/.well-known/agent-card.json"}
				_, err = client.SendMessage(ctx, agent, corgi.Object{"message": corgi.Object{"messageId": "m1"}})
			}
			t.Logf("POST=%d error=%t", posts.Load(), err != nil)
			if posts.Load() != tc.want || (err != nil) != (tc.want == 1) {
				t.Errorf("與固定基準不同，請重新判定重送行為")
			}
		})
	}
}
