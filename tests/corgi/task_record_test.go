// RU-15：任務紀錄核對、查件、等待與憑證（A10、A11）。
package corgi_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

func TestRecordCheck(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("r")
	requests := len(g.Requests())
	gateway := record.Target.Gateway
	for _, tc := range []struct {
		name string
		edit func(*rudy.TaskRecord)
		kind rudy.ErrorKind
	}{
		{"另一來源", func(r *rudy.TaskRecord) { r.SourceID = "other" }, rudy.InvalidRequest},
		{"沒有任務識別碼", func(r *rudy.TaskRecord) { r.TaskID, r.MessageID = "", "" }, rudy.InvalidRequest},
		{"種類", func(r *rudy.TaskRecord) { r.Target.Kind = rudy.SourceAgent }, rudy.EndpointDenied},
		{"協定", func(r *rudy.TaskRecord) { r.Target.Protocol = rudy.A2AJSONRPC }, rudy.EndpointDenied},
		{"改綁 Gateway", func(r *rudy.TaskRecord) {
			r.Target.Gateway = "https://other.example"
			r.Target.Endpoint = "https://other.example" + strings.TrimPrefix(r.Target.Endpoint, gateway)
		}, rudy.EndpointDenied},
		{"僅 Gateway 不同", func(r *rudy.TaskRecord) { r.Target.Gateway += "/x" }, rudy.EndpointDenied},
		{"僅網址不同", func(r *rudy.TaskRecord) { r.Target.Endpoint += "/x" }, rudy.EndpointDenied},
		{"網址指向別處", func(r *rudy.TaskRecord) { r.Target.Endpoint = "https://other.example/http/v1" }, rudy.EndpointDenied},
		{"專案與網址不符", func(r *rudy.TaskRecord) { r.Target.ProjectID = "project-9" }, rudy.EndpointDenied},
		{"別名與網址不符", func(r *rudy.TaskRecord) { r.Target.Alias = "other" }, rudy.EndpointDenied},
		{"專案不能放入路徑", func(r *rudy.TaskRecord) {
			r.Target.ProjectID = ".."
			r.Target.Endpoint = gateway + "/v1/projects/../agents/summary/http/v1"
		}, rudy.EndpointDenied},
		{"別名不能放入路徑", func(r *rudy.TaskRecord) {
			r.Target.Alias = "a/b"
			r.Target.Endpoint = gateway + "/v1/projects/project-1/agents/a/b/http/v1"
		}, rudy.EndpointDenied},
	} {
		bad := record
		tc.edit(&bad)
		for _, o := range recordOps {
			creds := &counter{}
			source := g.source
			source.Runtime.Credentials = creds
			status, err := o.run(t.Context(), newClient(t, source), bad)
			if !errors.Is(err, tc.kind) || unknown(err) || status != bad.Status {
				t.Errorf("%s/%s：%q, %v", tc.name, o.name, status, err)
			}
			if creds.count() != 0 {
				t.Errorf("%s/%s：取了憑證", tc.name, o.name)
			}
		}
	}
	// Recover 以外缺少 TaskID 一律無效。
	noID := record
	noID.TaskID = ""
	for _, o := range recordOps[:len(recordOps)-1] {
		creds := &counter{}
		source := g.source
		source.Runtime.Credentials = creds
		if _, err := o.run(t.Context(), newClient(t, source), noID); !errors.Is(err, rudy.InvalidRequest) || creds.count() != 0 {
			t.Errorf("%s 缺 TaskID：%v（憑證 %d 次）", o.name, err, creds.count())
		}
	}
	if n := len(g.Requests()); n != requests {
		t.Errorf("核對失敗仍有 %d 次請求", n-requests)
	}
}

// 紀錄以原專案與別名為準，來源設定改變、別名暫停與 Gateway 尾斜線都不影響。
func TestRecordOutlivesSourceConfig(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("r")
	g.Pause()
	source := g.source
	source.Version = "9"
	source.Endpoint += "/"
	source.Corgi = &rudy.CorgiConfig{ParentProjectID: "project-7", ExternalProjectID: external, Alias: "renamed"}
	before := len(g.Requests())
	res, err := newClient(t, source).Get(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, res, rudy.StatusCompleted)
	if res.Task.SourceVersion != "1" || res.Task.Target.Alias != alias || res.Task.RequestID != "req-r" || res.Task.MessageID != "msg-r" {
		t.Errorf("紀錄：%+v", res.Task)
	}
	for _, r := range g.Requests()[before:] {
		if r.Operation != rudytest.Get && r.Operation != rudytest.Keys {
			t.Errorf("多餘的請求：%s %s", r.Operation, r.Path)
		}
	}
}

func TestGetFailureKeepsRecord(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("r")
	record.Stop.CancelAccepted = ptr(true)
	other := record
	other.TaskID = "task-99"
	for _, tc := range []struct {
		name   string
		record rudy.TaskRecord
		setup  func()
		kind   rudy.ErrorKind
		code   string
	}{
		{"不存在", other, func() {}, rudy.InvalidRequest, "TASK_NOT_FOUND"},
		{"撤權", record, g.Revoke, rudy.AuthenticationFailed, ""},
		{"拒絕", record, func() { g.Restore(); g.Fail(rudytest.Get, rudytest.Forbidden()) }, rudy.PermissionDenied, ""},
		{"限流", record, func() {
			g.set(rudytest.Get, func(c *call) {
				c.w.Header().Set("Retry-After", "7")
				c.send(429, "application/problem+json", `{"type":"https://corgi.internal/errors/rate-limited","detail":"`+secretEcho+`"}`)
			})
		}, rudy.RateLimited, "rate-limited"},
		{"回覆其他任務", record, func() {
			g.editTask(rudytest.Get, func(task fields) { task["id"] = json.RawMessage(`"task-2"`) })
		}, rudy.InvalidResponse, ""},
	} {
		tc.setup()
		source := noRetry(g.source)
		res, err := newClient(t, source).Get(t.Context(), tc.record)
		want(t, err, tc.kind)
		if tc.code != "" {
			wantCode(t, err, tc.kind, tc.code)
		}
		if tc.name == "限流" && (details(t, err).RetryAfter == nil || *details(t, err).RetryAfter != 7*time.Second) {
			t.Errorf("RetryAfter：%+v", details(t, err))
		}
		if unknown(err) || res.Status != rudy.StatusAccepted || res.TaskID != tc.record.TaskID || res.Task == nil || *res.Task != tc.record ||
			res.Data != nil || res.RawOutput != nil || res.Receipt != nil {
			t.Errorf("%s：%+v, %v", tc.name, res, err)
		}
	}
}

func TestReadOperationsRetry(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("r")
	for _, o := range []int{0, 1, 2} { // get、check_status、wait
		before := g.Count(rudytest.Get)
		g.Fail(rudytest.Get, rudytest.Unavailable(), rudytest.Disconnect())
		if _, err := recordOps[o].run(t.Context(), g.client(), record); err != nil || g.Count(rudytest.Get)-before != 3 {
			t.Errorf("%s：%d 次，%v", recordOps[o].name, g.Count(rudytest.Get)-before, err)
		}
	}
}

func TestCheckStatus(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("c")
	keys := g.Count(rudytest.Keys)
	out, err := g.client().CheckStatus(t.Context(), record)
	record.Status = rudy.StatusCompleted
	if err != nil || out != record || g.Count(rudytest.Keys) != keys || g.Count(rudytest.Get) != 1 {
		t.Errorf("%+v, %v", out, err)
	}
}

func TestWait(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 2))
	record := g.send("w")
	creds := &counter{}
	source := g.source
	source.Runtime.Credentials = creds
	start := time.Now()
	res, err := newClient(t, source).Wait(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, res, rudy.StatusCompleted)
	wantReceipt(t, res, rudy.Verified, "")
	// 250 與 500 毫秒。
	if d := time.Since(start); d < 700*time.Millisecond || d > 3*time.Second {
		t.Errorf("等待 %v", d)
	}
	tokens := g.sentTokens(rudytest.Get)
	if len(tokens) != 3 || tokens[0] == tokens[1] || tokens[1] == tokens[2] || creds.count() < 3 {
		t.Errorf("每次查件重新取得憑證：%v", tokens)
	}
	if g.Count(rudytest.Keys) != 2 { // 送件前與結束後各一次。
		t.Errorf("公鑰 %d 次", g.Count(rudytest.Keys))
	}
}

func TestWaitStops(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply reply
		wait  time.Duration
		setup func(*rig, context.CancelFunc)
		check func(*testing.T, rudy.Result, error)
	}{
		{"需要輸入", stateReply("TASK_STATE_INPUT_REQUIRED", 0), 0, nil, func(t *testing.T, res rudy.Result, err error) {
			wantCode(t, err, rudy.UnsupportedCapability, "TASK_STATE_INPUT_REQUIRED")
		}},
		{"需要授權", stateReply("TASK_STATE_AUTH_REQUIRED", 0), 0, nil, func(t *testing.T, res rudy.Result, err error) {
			wantCode(t, err, rudy.UnsupportedCapability, "TASK_STATE_AUTH_REQUIRED")
		}},
		{"等待期限", stateReply(completed, 1000), 400 * time.Millisecond, nil, func(t *testing.T, res rudy.Result, err error) {
			want(t, err, rudy.Timeout)
		}},
		{"取消等待", stateReply(completed, 1000), 0, func(g *rig, cancel context.CancelFunc) {
			g.set(rudytest.Get, func(c *call) { c.pass(); time.AfterFunc(50*time.Millisecond, cancel) })
		}, func(t *testing.T, res rudy.Result, err error) {
			if !errors.Is(err, context.Canceled) {
				t.Errorf("%v", err)
			}
		}},
		{"查件失敗", stateReply(completed, 1000), 0, func(g *rig, _ context.CancelFunc) {
			g.Fail(rudytest.Get, rudytest.Forbidden())
		}, func(t *testing.T, res rudy.Result, err error) { want(t, err, rudy.PermissionDenied) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t, tc.reply)
			record := g.send("w")
			// 保險期限：停止條件有缺陷時不讓整包卡住。
			limited, release := context.WithTimeout(t.Context(), 10*time.Second)
			defer release()
			ctx, cancel := context.WithCancel(limited)
			defer cancel()
			if tc.setup != nil {
				tc.setup(g, cancel)
			}
			source := g.source
			source.Timeouts.Wait = tc.wait
			res, err := newClient(t, source).Wait(ctx, record)
			tc.check(t, res, err)
			wantStatus(t, res, rudy.StatusAccepted)
			if unknown(err) || g.Count(rudytest.Cancel) != 0 {
				t.Errorf("%v", err)
			}
		})
	}
}

func TestRecordHasNoCredential(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("c")
	raw, _ := json.Marshal(record)
	if strings.Contains(string(raw), upstreamKey) {
		t.Errorf("%s", raw)
	}
}
