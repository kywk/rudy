package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kywk/rudy"
)

// 首筆事件格式錯誤仍先保存任務。取得任務前回呼失敗，除原錯誤外也標示結果不明。
func TestStreamFirstEvent(t *testing.T) {
	boom := errors.New("boom")
	for name, test := range map[string]struct {
		event, log string
		status     rudy.Status
		want       error
		unknown    bool
	}{
		"格式錯誤": {`{"task":{"id":"t"}}`, "task:accepted ", rudy.StatusAccepted, rudy.InvalidResponse, false},
		"回呼失敗": {`{"later":{}}`, "later ", rudy.StatusUnknown, boom, true},
	} {
		t.Run(name, func(t *testing.T) {
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == cardPath {
					fmt.Fprintf(w, `{"capabilities":{"streaming":true},"supportedInterfaces":[{"url":"%s/a","protocolBinding":"HTTP+JSON","protocolVersion":"1.0"}]}`, server.URL)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "data: "+test.event+"\n\n")
			}))
			defer server.Close()
			log := ""
			got, err := connect(t, server, "").Stream(context.Background(), request, rudy.RunOptions{
				OnTask:  func(_ context.Context, r rudy.TaskRecord) error { log += "task:" + string(r.Status) + " "; return nil },
				OnEvent: func(_ context.Context, e rudy.Event) error { log += e.ProtocolEvent + " "; return boom },
			})
			if log != test.log || got.Status != test.status || !errors.Is(err, test.want) || errors.Is(err, rudy.UnknownOutcome) != test.unknown {
				t.Fatalf("%q %+v, %v", log, got, err)
			}
		})
	}
}
