package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

const cardPath = "/.well-known/agent-card.json"

func connect(t *testing.T, server *httptest.Server, protocol rudy.Protocol) *Client {
	t.Helper()
	c, err := New(rudy.Source{ID: "s", Version: "1", Kind: rudy.SourceAgent, Endpoint: server.URL + "/a", Protocol: protocol,
		Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{server.URL + "/a", server.URL + cardPath}}, Timeouts: rudy.Timeouts{Send: 300 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var request = rudy.Request{RequestID: "r", MessageID: "m", Input: rudy.Input{Text: "hi"}}

// 送件結果以 HTTP 回應原文判斷，不受 SDK 只接受 200 及其錯誤訊息影響。
func TestSendOutcome(t *testing.T) {
	const secret = "source-secret"
	for name, test := range map[string]struct {
		handler http.HandlerFunc
		status  rudy.Status
		id      string
		want    []error
	}{
		"202 受理": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"task":{"id":"t","status":{"state":"TASK_STATE_WORKING"}}}`)
		}, rudy.StatusAccepted, "t", nil},
		"本文截斷": {func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "999")
			io.WriteString(w, `{"task":{"id":"t"`)
		}, rudy.StatusUnknown, "", []error{rudy.Unavailable, rudy.UnknownOutcome}},
		"本文無法解析": {func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, secret) },
			rudy.StatusUnknown, "", []error{rudy.InvalidResponse, rudy.UnknownOutcome}},
		"拒絕說明": {func(w http.ResponseWriter, r *http.Request) { http.Error(w, secret, http.StatusBadRequest) },
			rudy.StatusRejected, "", []error{rudy.InvalidRequest}},
		"逾時": {func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body); <-r.Context().Done() },
			rudy.StatusUnknown, "", []error{rudy.Timeout, context.DeadlineExceeded, rudy.UnknownOutcome}},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(test.handler)
			defer server.Close()
			got, err := connect(t, server, rudy.A2AHTTPJSON).Send(context.Background(), request)
			if got.Status != test.status || got.TaskID != test.id || got.Task == nil || got.Task.Status != got.Status || got.Task.TaskID != got.TaskID || got.Task.MessageID != "m" {
				t.Fatalf("%+v, %v", got, err)
			}
			if (err == nil) != (test.want == nil) || err != nil && strings.Contains(err.Error(), secret) {
				t.Fatal(err)
			}
			for _, want := range test.want {
				if !errors.Is(err, want) {
					t.Errorf("%v 不符合 %v", err, want)
				}
			}
			if test.status == rudy.StatusRejected && errors.Is(err, rudy.UnknownOutcome) {
				t.Error("已拒絕的送件不應標示結果不明")
			}
		})
	}
}

// 核對成功的名片供後續送件沿用，租戶納入路徑與任務紀錄。
func TestSendReusesCard(t *testing.T) {
	var server *httptest.Server
	var paths []string
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		if r.Header.Get("A2A-Version") != "1.0" {
			t.Error("缺少 A2A-Version")
		}
		if r.URL.Path == cardPath {
			io.WriteString(w, `{"supportedInterfaces":[{"url":"`+server.URL+`/a/","protocolBinding":"HTTP+JSON","protocolVersion":"1.0","tenant":"o/t"}]}`)
			return
		}
		io.WriteString(w, `{"task":{"id":"t","status":{"state":"TASK_STATE_COMPLETED"}}}`)
	}))
	defer server.Close()
	c := connect(t, server, "")
	for range 2 {
		got, err := c.Send(context.Background(), request)
		if err != nil || got.Task.Target != (rudy.Target{Kind: rudy.SourceAgent, Protocol: rudy.A2AHTTPJSON, Endpoint: server.URL + "/a", Tenant: "o/t"}) {
			t.Fatalf("%+v, %v", got.Task, err)
		}
	}
	if got := strings.Join(paths, " "); got != cardPath+" /a/o%2Ft/message:send /a/o%2Ft/message:send" {
		t.Fatal(got)
	}
}
