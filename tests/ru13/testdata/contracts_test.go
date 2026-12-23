package source_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	corgi "github.com/whippet/corgi/sdks/go"
)

const agentPath = "/v1/projects/p/agents/notes"

func syntheticGateway(t *testing.T, handler http.HandlerFunc) (*corgi.Client, corgi.Agent) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := corgi.NewClient(server.URL, "synthetic")
	client.HTTPClient = server.Client()
	return client, corgi.Agent{Alias: "notes", CardURL: server.URL + agentPath + "/.well-known/agent-card.json"}
}

func TestUnsignedRecovery(t *testing.T) {
	var cards atomic.Int32
	client, agent := syntheticGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != agentPath+"/.well-known/agent-card.json" {
			t.Errorf("非預期請求 %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		cards.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"capabilities":{"extensions":[{
			"uri":"https://corgi.internal/ext/recovery/v1",
			"params":{"lookupByMessageId":true,"retention":"taskLifetime"}
		}]}}`)
	})
	ok, err := client.SupportsRecovery(t.Context(), agent)
	if cards.Load() != 1 || ok {
		t.Fatalf("同源未簽名名片不可授予 recovery，GET=%d recovery=%t err=%v", cards.Load(), ok, err)
	}
}

func TestSendRetryAfter(t *testing.T) {
	var posts atomic.Int32
	client, agent := syntheticGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != agentPath+"/http/v1/message:send" {
			t.Errorf("非預期請求 %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		posts.Add(1)
		w.Header().Set("Content-Type", "application/problem+json")
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"title":"Too Many Requests"}`)
	})
	_, err := client.SendMessage(t.Context(), agent, corgi.Object{"message": corgi.Object{"messageId": "m1"}})
	var problem *corgi.ProblemDetail
	if posts.Load() != 1 || !errors.As(err, &problem) || problem.Status != http.StatusTooManyRequests {
		t.Fatalf("預期只送一次並取得 429，POST=%d err=%v", posts.Load(), err)
	}
	// 舊版沒有此公開欄位，讓它在此明確失敗，仍可執行其他反例。
	field := reflect.ValueOf(problem).Elem().FieldByName("RetryAfter")
	if !field.IsValid() || !field.CanInterface() {
		t.Fatal("ProblemDetail 缺少公開的 RetryAfter")
	}
	if got := field.Interface(); got != 10*time.Second && got != "10" {
		t.Fatalf("Retry-After 應為 10 秒，取得 %v", got)
	}
}
