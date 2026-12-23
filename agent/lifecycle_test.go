package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kywk/rudy"
)

func accepted(server *httptest.Server) rudy.TaskRecord {
	return rudy.TaskRecord{RequestID: "r", SourceID: "s", SourceVersion: "0", MessageID: "m", TaskID: "t", Status: rudy.StatusAccepted,
		Target: rudy.Target{Kind: rudy.SourceAgent, Protocol: rudy.A2AHTTPJSON, Endpoint: server.URL + "/a", Tenant: "o"}}
}

func reply(state, extra string) string {
	return `{"id":"t","status":{"state":"` + state + `"}` + extra + `}`
}

// 查件間隔倍增至上限，期限到時保留最後確認的狀態，不送取消。
func TestWaitPolling(t *testing.T) {
	for name, test := range map[string]struct {
		limit, elapsed time.Duration
		calls          int32
		status         rudy.Status
		want           error
	}{
		"完成":  {0, 35750 * time.Millisecond, 9, rudy.StatusCompleted, nil},
		"期限到": {time.Second, time.Second, 3, rudy.StatusAccepted, rudy.Timeout},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/a/o/tasks/t?historyLength=0" {
					t.Error(r.Method, r.URL)
				}
				state := "TASK_STATE_WORKING"
				if calls.Add(1) == 9 {
					state = "TASK_STATE_COMPLETED"
				}
				io.WriteString(w, reply(state, ""))
			}))
			defer server.Close()
			synctest.Test(t, func(t *testing.T) {
				c := connect(t, server, "")
				c.policy.Timeouts.Wait = test.limit
				record := accepted(server)
				record.Status = rudy.StatusUnknown
				start := time.Now()
				got, err := c.Wait(context.Background(), record)
				if got.Status != test.status || got.Task.Status != test.status || !errors.Is(err, test.want) || got.Task.SourceVersion != "0" {
					t.Fatalf("%+v, %v", got, err)
				}
				if elapsed := time.Since(start); elapsed != test.elapsed || calls.Load() != test.calls {
					t.Fatal(elapsed, calls.Load())
				}
			})
		})
	}
}

// 回覆屬於該任務但內容不完整時，採用可辨識的部分，取消仍算受理。
func TestIncompleteTaskReplies(t *testing.T) {
	for name, test := range map[string]struct {
		body   string
		status rudy.Status
	}{
		"成果格式錯誤": {reply("TASK_STATE_CANCELED", `,"artifacts":{}`), rudy.StatusCancelled},
		"狀態不明":   {reply("NEW", ""), rudy.StatusCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, test.body) }))
			defer server.Close()
			c := connect(t, server, "")
			record := accepted(server)
			record.Status = rudy.StatusCompleted
			got, err := c.Get(context.Background(), record)
			if got.Status != test.status || got.Task.Status != test.status || !errors.Is(err, rudy.InvalidResponse) {
				t.Errorf("Get %+v, %v", got, err)
			}
			got, err = c.Cancel(context.Background(), record)
			if got.Status != test.status || !errors.Is(err, rudy.InvalidResponse) || errors.Is(err, rudy.UnknownOutcome) || got.Task.Stop.CancelAccepted == nil || !*got.Task.Stop.CancelAccepted {
				t.Errorf("Cancel %+v, %v", got, err)
			}
		})
	}
}

// 識別碼不得讓請求離開核准的端點，任何紀錄問題都在連線前擋下。
func TestRecordStaysOnEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("不應連線") }))
	defer server.Close()
	for name, test := range map[string]struct {
		change func(*rudy.TaskRecord)
		want   error
	}{
		"任務離開路徑": {func(r *rudy.TaskRecord) { r.TaskID = ".." }, rudy.EndpointDenied},
		"租戶離開路徑": {func(r *rudy.TaskRecord) { r.Target.Tenant = "o/.." }, rudy.EndpointDenied},
		"缺少繫結":   {func(r *rudy.TaskRecord) { r.Target.Protocol = "" }, rudy.EndpointDenied},
		"其他來源":   {func(r *rudy.TaskRecord) { r.SourceID = "x"; r.Target.Endpoint = "https://x.example" }, rudy.InvalidRequest},
	} {
		t.Run(name, func(t *testing.T) {
			c := connect(t, server, "")
			record := accepted(server)
			test.change(&record)
			for op, call := range map[string]func(context.Context, rudy.TaskRecord) (rudy.Result, error){"Get": c.Get, "Wait": c.Wait, "Cancel": c.Cancel, "Recover": c.Recover} {
				if got, err := call(context.Background(), record); !errors.Is(err, test.want) || got.Status != rudy.StatusAccepted || got.Task.Stop != record.Stop {
					t.Errorf("%s %+v, %v", op, got, err)
				}
			}
		})
	}
}
