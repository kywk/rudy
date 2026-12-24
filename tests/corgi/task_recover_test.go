// RU-15：遺失回應後依訊息識別碼查回（A10）。
package corgi_test

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

// lost 送件後遺失回應，回傳沒有任務識別碼的紀錄。
func (g *rig) lost(id string) rudy.TaskRecord {
	g.t.Helper()
	g.Fail(rudytest.Send, rudytest.LoseResponse())
	res, err := g.client().Send(g.t.Context(), req(id))
	if !unknown(err) || res.Task == nil || res.Task.TaskID != "" || res.Status != rudy.StatusUnknown {
		g.t.Fatalf("Send：%+v, %v", res, err)
	}
	return *res.Task
}

func TestRecover(t *testing.T) {
	t.Parallel()
	g := newRig(t, dataReply(output))
	record := g.lost("訊息")
	g.Pause()
	before := len(g.Requests())
	res, err := g.client().Recover(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, res, rudy.StatusCompleted)
	wantReceipt(t, res, rudy.Verified, "")
	if res.TaskID != "task-1" || res.Task.TaskID != "task-1" || string(res.Data) != output || res.Task.MessageID != "msg-訊息" {
		t.Errorf("%+v", res)
	}
	var ops []rudytest.Operation
	for _, r := range g.Requests()[before:] {
		ops = append(ops, r.Operation)
	}
	if len(ops) != 3 || ops[0] != rudytest.Lookup || ops[1] != rudytest.Get || ops[2] != rudytest.Keys {
		t.Errorf("請求 %v", ops)
	}
	if got := g.Requests(rudytest.Lookup)[0].Header.Get("Corgi-Message-Id"); got != base64.RawURLEncoding.EncodeToString([]byte("msg-訊息")) {
		t.Errorf("訊息識別碼 %q", got)
	}
	// 有任務識別碼時同 Get，不查回。
	if _, err := g.client().Recover(t.Context(), *res.Task); err != nil || g.Count(rudytest.Lookup) != 1 {
		t.Errorf("%v", err)
	}
}

// 查回只採用識別碼，其他欄位重複時仍以查件取得結果。
func TestRecoverIgnoresOtherFields(t *testing.T) {
	t.Parallel()
	g := newRig(t, dataReply(output))
	record := g.lost("x")
	g.set(rudytest.Lookup, func(c *call) {
		c.w.Header().Set("A2A-Extensions", recoveryURI)
		c.w.Header().Set("Corgi-Lookup", "found")
		c.send(200, "application/a2a+json", `{"tasks":[{"id":"task-1","status":{"state":"TASK_STATE_WORKING","State":"TASK_STATE_FAILED"},"history":[{"parts":[],"PARTS":[]}]}]}`)
	})
	res, err := g.client().Recover(t.Context(), record)
	if err != nil || res.TaskID != "task-1" {
		t.Fatalf("%+v, %v", res, err)
	}
	wantStatus(t, res, rudy.StatusCompleted)
}

func TestRecoverNotFound(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.Fail(rudytest.Send, rudytest.Disconnect())
	sent, _ := g.client().Send(t.Context(), req("x"))
	res, err := g.client().Recover(t.Context(), *sent.Task)
	if !unknown(err) || details(t, err).SourceCode != "message_not_found" {
		t.Errorf("%v", err)
	}
	wantStatus(t, res, rudy.StatusUnknown)
	if res.TaskID != "" || res.Task == nil || g.Count(rudytest.Send) != 1 || g.Count(rudytest.Lookup) != 1 ||
		g.Count(rudytest.Get) != 0 || len(g.TaskIDs()) != 0 {
		t.Errorf("%+v", res)
	}
}

func TestRecoverLookupFails(t *testing.T) {
	t.Parallel()
	echo := func(lookup, body string, extension bool) func(*call) {
		return func(c *call) {
			if extension {
				c.w.Header().Set("A2A-Extensions", recoveryURI)
			}
			if lookup != "" {
				c.w.Header().Set("Corgi-Lookup", lookup)
			}
			c.send(200, "application/a2a+json", body)
		}
	}
	const none, one = `{"tasks":[]}`, `{"tasks":[{"id":"task-1","status":{"state":"TASK_STATE_WORKING"}}]}`
	for _, tc := range []struct {
		name  string
		reply func(*call)
		kind  rudy.ErrorKind
	}{
		{"缺少回顯", echo("unknown", none, false), rudy.InvalidResponse},
		{"缺少查詢結果", echo("", none, true), rudy.InvalidResponse},
		{"查到卻沒有任務", echo("found", none, true), rudy.InvalidResponse},
		{"查無卻有任務", echo("unknown", one, true), rudy.InvalidResponse},
		{"缺少清單", echo("unknown", `{}`, true), rudy.InvalidResponse},
		{"多個任務", echo("found", `{"tasks":[{"id":"a"},{"id":"b"}]}`, true), rudy.InvalidResponse},
		{"識別碼重複", echo("found", `{"tasks":[{"id":"task-2","id":"task-1"}]}`, true), rudy.InvalidResponse},
		{"外層清單重複", echo("found", `{"Tasks":[{"id":"task-2"}],"tasks":[{"id":"task-1"}]}`, true), rudy.InvalidResponse},
		{"缺少識別碼", echo("found", `{"tasks":[{}]}`, true), rudy.InvalidResponse},
		{"權限撤銷", func(c *call) { c.send(403, "application/problem+json", `{}`) }, rudy.PermissionDenied},
		{"服務不可用", func(c *call) { c.send(503, "application/problem+json", `{}`) }, rudy.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			record := g.lost("x")
			g.set(rudytest.Lookup, tc.reply)
			res, err := newClient(t, noRetry(g.source)).Recover(t.Context(), record)
			want(t, err, tc.kind)
			if !unknown(err) || details(t, err).SourceCode == "message_not_found" {
				t.Errorf("%v", err)
			}
			wantStatus(t, res, rudy.StatusUnknown)
			if res.TaskID != "" || g.Count(rudytest.Get) != 0 || g.Count(rudytest.Send) != 1 {
				t.Errorf("%+v", res)
			}
		})
	}
}

func TestRecoverRetriesLookup(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.lost("x")
	g.Fail(rudytest.Lookup, rudytest.Unavailable(), rudytest.Disconnect())
	res, err := g.client().Recover(t.Context(), record)
	if err != nil || res.TaskID != "task-1" || g.Count(rudytest.Lookup) != 3 {
		t.Errorf("%+v, %v", res, err)
	}
}

// 查到任務但查件失敗時，受理已確認。
func TestRecoverQueryFails(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.lost("x")
	g.Fail(rudytest.Get, rudytest.Forbidden())
	res, err := g.client().Recover(t.Context(), record)
	want(t, err, rudy.PermissionDenied)
	if unknown(err) {
		t.Errorf("%v", err)
	}
	wantStatus(t, res, rudy.StatusAccepted)
	if res.TaskID != "task-1" || res.Task == nil || res.Task.TaskID != "task-1" {
		t.Errorf("%+v", res)
	}
}

func TestRecoverCredentialFails(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.lost("x")
	source := g.source
	source.Runtime.Credentials = &counter{err: context.DeadlineExceeded}
	before := len(g.Requests())
	res, err := newClient(t, source).Recover(t.Context(), record)
	want(t, err, rudy.AuthenticationFailed)
	if !unknown(err) || len(g.Requests()) != before {
		t.Errorf("%v", err)
	}
	wantStatus(t, res, rudy.StatusUnknown)
}
