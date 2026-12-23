package transport_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/transport"
)

func TestSourceHTTPRetries(t *testing.T) {
	var reads, writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("missing runtime credential")
		}
		switch r.Method {
		case http.MethodGet:
			if reads.Add(1) == 2 {
				w.WriteHeader(http.StatusOK)
				return
			}
		case http.MethodPost:
			writes.Add(1)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	config := fmt.Sprintf(`{
		"ID":"test", "Version":"1", "Kind":"agent", "Endpoint":%[1]q,
		"CredentialRef":"test-key", "MaxReadRetries":1,
		"Network":{"PrivateHTTPEndpoints":[%[1]q]}
	}`, server.URL)
	var source rudy.Source
	if err := json.Unmarshal([]byte(config), &source); err != nil {
		t.Fatal(err)
	}
	source.Runtime.Credentials = rudy.MemoryResolver{"test-key": "synthetic"}
	client, err := transport.New(source)
	if err != nil {
		t.Fatal(err)
	}
	policy := retry.Policy{Timeouts: source.Timeouts, MaxReadRetries: source.MaxReadRetries}
	do := func(op retry.Operation, method string) error {
		return policy.Do(t.Context(), op, func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, method, source.Endpoint, nil)
			if err != nil {
				return err
			}
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return retry.HTTP(resp.StatusCode, "", "", resp.Header.Get("Retry-After"))
			}
			return nil
		})
	}

	if err := do(retry.Query, http.MethodGet); err != nil || reads.Load() != 2 {
		t.Errorf("query: got %d requests, err %v, want 2 requests and success", reads.Load(), err)
	}
	err = do(retry.Send, http.MethodPost)
	var detail *rudy.Error
	if writes.Load() != 1 || !errors.As(err, &detail) || detail.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("send: got %d requests, err %v, want 1 request and HTTP 503", writes.Load(), err)
	}
}
