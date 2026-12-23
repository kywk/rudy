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

// 收到該任務的回覆才更新紀錄與取消證據，其他情況保留原值。
func TestTaskReplies(t *testing.T) {
	yes, no := new(true), new(false)
	for name, test := range map[string]struct {
		code           int
		body           string
		status         rudy.Status
		cancelAccepted *bool
		get, cancel    error
		unknown        bool // 取消結果不明。
	}{
		"成果格式錯誤": {200, reply("TASK_STATE_CANCELED", `,"artifacts":{}`), rudy.StatusCancelled, yes, rudy.InvalidResponse, rudy.InvalidResponse, false},
		"狀態不明":   {200, reply("NEW", ""), rudy.StatusCompleted, yes, rudy.InvalidResponse, rudy.InvalidResponse, false},
		"其他任務":   {200, `{"id":"x","status":{"state":"TASK_STATE_CANCELED"}}`, rudy.StatusCompleted, nil, rudy.InvalidResponse, rudy.InvalidResponse, true},
		"來源拒絕":   {404, "", rudy.StatusCompleted, no, rudy.InvalidRequest, rudy.InvalidRequest, false},
		"來源故障":   {500, "", rudy.StatusCompleted, nil, rudy.Unavailable, rudy.Unavailable, true},
	} {
		t.Run(name, func(t *testing.T) {
			var cancels atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					cancels.Add(1)
				}
				w.WriteHeader(test.code)
				io.WriteString(w, test.body)
			}))
			defer server.Close()
			c := connect(t, server, "")
			c.policy.MaxReadRetries = new(int)
			record := accepted(server)
			record.Status = rudy.StatusCompleted
			got, err := c.Get(context.Background(), record)
			if got.Status != test.status || got.Task.Status != test.status || got.TaskID != "t" || got.Task.Stop != record.Stop || !errors.Is(err, test.get) || errors.Is(err, rudy.UnknownOutcome) {
				t.Errorf("Get %+v, %v", got, err)
			}
			got, err = c.Cancel(context.Background(), record)
			stop := got.Task.Stop
			if got.Status != test.status || got.TaskID != "t" || !errors.Is(err, test.cancel) || errors.Is(err, rudy.UnknownOutcome) != test.unknown || cancels.Load() != 1 {
				t.Errorf("Cancel %+v, %v", got, err)
			}
			if (stop.CancelAccepted == nil) != (test.cancelAccepted == nil) || stop.CancelAccepted != nil && *stop.CancelAccepted != *test.cancelAccepted || stop.ProcessStopped != nil || stop.ResourcesReleased != nil {
				t.Errorf("%+v", stop)
			}
			if record.Stop.CancelAccepted != nil {
				t.Error("不可改寫呼叫端的紀錄")
			}
		})
	}
}

// 先前已受理取消是確認過的事實，再次取消失敗仍回報錯誤，但不改寫證據。
func TestCancelKeepsAcceptance(t *testing.T) {
	for name, test := range map[string]struct {
		code    int
		want    error
		unknown bool
	}{
		"被拒":   {http.StatusBadRequest, rudy.InvalidRequest, false},
		"結果不明": {http.StatusInternalServerError, rudy.Unavailable, true},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(test.code) }))
			defer server.Close()
			record := accepted(server)
			record.Stop.CancelAccepted = new(true)
			got, err := connect(t, server, "").Cancel(context.Background(), record)
			if accepted := got.Task.Stop.CancelAccepted; accepted == nil || !*accepted {
				t.Errorf("%+v", got.Task.Stop)
			}
			if got.Status != rudy.StatusAccepted || !errors.Is(err, test.want) || errors.Is(err, rudy.UnknownOutcome) != test.unknown {
				t.Errorf("%+v, %v", got, err)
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
