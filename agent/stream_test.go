package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

const working = `{"task":` + `{"id":"t","status":{"state":"TASK_STATE_WORKING"}}}`

// streaming 啟動宣告支援串流的來源，events 處理串流請求。
func streaming(t *testing.T, binding string, events func(w http.ResponseWriter, r *http.Request, call int32)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == cardPath {
			fmt.Fprintf(w, `{"capabilities":{"streaming":true},"supportedInterfaces":[{"url":"%s/a","protocolBinding":"%s","protocolVersion":"1.0"}]}`, server.URL, binding)
			return
		}
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		events(w, r, calls.Add(1))
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func send(w http.ResponseWriter, line string) {
	io.WriteString(w, line+"\n\n")
	w.(http.Flusher).Flush()
}

// 串流時間可超過送件期限，心跳延長閒置期限，靜默才逾時。
func TestStreamIdle(t *testing.T) {
	t.Parallel()
	server, calls := streaming(t, "HTTP+JSON", func(w http.ResponseWriter, r *http.Request, _ int32) {
		send(w, "data: "+working)
		for range 10 {
			time.Sleep(60 * time.Millisecond)
			send(w, ": ping")
		}
		send(w, `data: {"artifactUpdate":{"taskId":"t","artifact":{"artifactId":"a","parts":[{"text":"x"}]}}}`)
		<-r.Context().Done()
	})
	c := connect(t, server, "")
	c.policy.Timeouts.StreamIdle = 400 * time.Millisecond
	got, err := c.Stream(context.Background(), request, rudy.RunOptions{})
	if got.Status != rudy.StatusAccepted || got.Text != "x" || got.Task == nil || got.Task.TaskID != "t" || !errors.Is(err, rudy.Timeout) || errors.Is(err, rudy.UnknownOutcome) || calls.Load() != 1 {
		t.Fatalf("%+v, %v, %d", got, err, calls.Load())
	}
}

// 任務識別碼先於任何事件保存，錯誤事件也不例外。結束後不等來源關閉連線。
func TestStreamCallbacks(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	const done = `{"statusUpdate":{"taskId":"t","status":{"state":"TASK_STATE_COMPLETED"}}}`
	for name, test := range map[string]struct {
		events            []string
		onTask, onEvent   error
		log               string
		status            rudy.Status
		want              []error
		unknown, verbatim bool
	}{
		"完成":        {[]string{working, done}, nil, nil, "task:accepted task statusUpdate ", rudy.StatusCompleted, nil, false, false},
		"保存失敗":      {[]string{working, done}, boom, nil, "task:accepted ", rudy.StatusAccepted, []error{boom}, false, true},
		"事件失敗":      {[]string{working, done}, nil, boom, "task:accepted task ", rudy.StatusAccepted, []error{boom}, false, true},
		"首筆格式錯誤":    {[]string{`{"task":{"id":"t"}}`}, nil, nil, "task:accepted ", rudy.StatusAccepted, []error{rudy.InvalidResponse}, false, false},
		"任務前回呼失敗":   {[]string{`{"later":{}}`, done}, nil, boom, "later ", rudy.StatusUnknown, []error{boom}, true, false},
		"立即訊息的回呼失敗": {[]string{`{"message":{"parts":[{"text":"a"}]}}`}, nil, boom, "message ", rudy.StatusCompleted, []error{boom}, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server, _ := streaming(t, "HTTP+JSON", func(w http.ResponseWriter, r *http.Request, _ int32) {
				for _, event := range test.events {
					send(w, "data: "+event)
				}
				<-r.Context().Done()
			})
			log := ""
			got, err := connect(t, server, "").Stream(context.Background(), request, rudy.RunOptions{
				OnTask: func(_ context.Context, r rudy.TaskRecord) error {
					log += "task:" + string(r.Status) + " "
					return test.onTask
				},
				OnEvent: func(_ context.Context, e rudy.Event) error { log += e.ProtocolEvent + " "; return test.onEvent },
			})
			if log != test.log || got.Status != test.status || (got.Task == nil) != (test.events[0][2:9] == "message") {
				t.Fatalf("%q %+v", log, got)
			}
			if (err == nil) != (test.want == nil) || errors.Is(err, rudy.UnknownOutcome) != test.unknown || test.verbatim && err != boom {
				t.Fatal(err)
			}
			for _, want := range test.want {
				if !errors.Is(err, want) {
					t.Errorf("%v 不符合 %v", err, want)
				}
			}
		})
	}
}

// 串流中的錯誤只在尚未取得任務時決定受理情況。
func TestStreamSourceError(t *testing.T) {
	t.Parallel()
	const fault = `{"jsonrpc":"2.0","id":"1","error":{"code":-32004,"message":"secret"}}`
	for name, test := range map[string]struct {
		events []string
		status rudy.Status
	}{
		"任務前": {[]string{fault}, rudy.StatusRejected},
		"任務後": {[]string{`{"jsonrpc":"2.0","id":"1","result":` + working + `}`, fault}, rudy.StatusAccepted},
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := streaming(t, "JSONRPC", func(w http.ResponseWriter, r *http.Request, _ int32) {
				for _, event := range test.events {
					send(w, "data: "+event)
				}
			})
			got, err := connect(t, server, "").Stream(context.Background(), request, rudy.RunOptions{})
			if got.Status != test.status || got.Task.Status != test.status || !errors.Is(err, rudy.UnsupportedCapability) || errors.Is(err, rudy.UnknownOutcome) {
				t.Fatalf("%+v, %v", got, err)
			}
		})
	}
}

// 開啟失敗可重試，收到成功標頭後即使立刻中斷也不重試。
func TestSubscribeOpensOnce(t *testing.T) {
	t.Parallel()
	server, calls := streaming(t, "HTTP+JSON", func(w http.ResponseWriter, r *http.Request, call int32) {
		if r.URL.Path != "/a/o/tasks/t:subscribe" {
			t.Error(r.URL)
		}
		if call == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		send(w, ": ping")
	})
	got, err := connect(t, server, "").Subscribe(context.Background(), accepted(server), nil)
	if got.Status != rudy.StatusAccepted || got.TaskID != "t" || got.Task.SourceVersion != "0" || !errors.Is(err, rudy.Unavailable) || errors.Is(err, rudy.UnknownOutcome) || calls.Load() != 2 {
		t.Fatalf("%+v, %v, %d", got, err, calls.Load())
	}
}

// 期限與取消在標頭前後都能中斷，且不送出其他請求。
func TestStreamInterrupted(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		headers, cancel bool
		wait            time.Duration
		status          rudy.Status
		want            error
		unknown         bool
	}{
		"標頭前逾時": {false, false, 0, rudy.StatusUnknown, rudy.Timeout, true},
		"整體期限":  {true, false, 200 * time.Millisecond, rudy.StatusAccepted, rudy.Timeout, false},
		"呼叫端取消": {true, true, 0, rudy.StatusAccepted, context.Canceled, false},
		"標頭前取消": {false, true, 0, rudy.StatusUnknown, context.Canceled, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server, calls := streaming(t, "HTTP+JSON", func(w http.ResponseWriter, r *http.Request, _ int32) {
				if test.headers {
					send(w, "data: "+working)
				}
				<-r.Context().Done()
			})
			c := connect(t, server, "")
			c.policy.Timeouts.Wait = test.wait
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.cancel {
				time.AfterFunc(150*time.Millisecond, cancel)
			}
			got, err := c.Stream(ctx, request, rudy.RunOptions{})
			if got.Status != test.status || !errors.Is(err, test.want) || errors.Is(err, rudy.UnknownOutcome) != test.unknown || calls.Load() != 1 {
				t.Fatalf("%+v, %v, %d", got, err, calls.Load())
			}
		})
	}
}
