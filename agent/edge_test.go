package agent

import (
	"context"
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

// SDK 只接受 200，202 同樣代表來源已受理。
func TestSendAccepted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, `{"task":{"id":"t","status":{"state":"TASK_STATE_WORKING"}}}`)
	}))
	defer server.Close()
	got, err := connect(t, server, rudy.A2AHTTPJSON).Send(context.Background(), request)
	if err != nil || got.Status != rudy.StatusAccepted || got.Task == nil || got.Task.TaskID != "t" {
		t.Fatalf("%+v, %v", got, err)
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
