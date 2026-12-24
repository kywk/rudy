// RU-15：受管任務黑箱驗收的共用資料與斷言。
package corgi_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

const (
	usageURI    = "https://corgi.internal/ext/usage/v1"
	stopURI     = "https://corgi.internal/ext/stop/v1"
	completed   = "TASK_STATE_COMPLETED"
	output      = `{"answer":42}`
	upstreamKey = "rudytest-credential"
)

type reply = rudytest.CorgiReply

func dataReply(data string) reply {
	return reply{TaskReply: rudytest.TaskReply{Data: []byte(data)}}
}

func stateReply(state string, working int) reply {
	return reply{TaskReply: rudytest.TaskReply{State: state, Working: working, Data: []byte(output)}}
}

func req(id string) rudy.Request {
	return rudy.Request{RequestID: "req-" + id, MessageID: "msg-" + id, Input: rudy.Input{JSON: []byte(`{"q":1}`)}}
}

// ---- 操作 ----

func (g *rig) client() *corgi.Client { return newClient(g.t, g.source) }

// send 送件並要求已受理。
func (g *rig) send(id string) rudy.TaskRecord {
	g.t.Helper()
	res, err := g.client().Send(g.t.Context(), req(id))
	if err != nil || res.Task == nil || res.Task.TaskID == "" {
		g.t.Fatalf("Send：%+v, %v", res, err)
	}
	return *res.Task
}

// get 送件後查件一次。
func (g *rig) get(id string) (rudy.Result, error) {
	g.t.Helper()
	record := g.send(id)
	return g.client().Get(g.t.Context(), record)
}

func (g *rig) mustGet(id string) rudy.Result {
	g.t.Helper()
	res, err := g.get(id)
	if err != nil {
		g.t.Fatalf("Get：%v", err)
	}
	return res
}

// cancelled 送件後取消，回傳取消後的紀錄。
func (g *rig) cancelled(id string) rudy.TaskRecord {
	g.t.Helper()
	res, err := g.client().Cancel(g.t.Context(), g.send(id))
	if err != nil || res.Task == nil {
		g.t.Fatalf("Cancel：%+v, %v", res, err)
	}
	return *res.Task
}

func flag(p *bool) string {
	if p == nil {
		return "nil"
	}
	return fmt.Sprint(*p)
}

func wantStop(t *testing.T, got rudy.StopEvidence, accepted, stopped, released string) {
	t.Helper()
	if flag(got.CancelAccepted) != accepted || flag(got.ProcessStopped) != stopped || flag(got.ResourcesReleased) != released {
		t.Errorf("停止證據 %s/%s/%s，應為 %s/%s/%s", flag(got.CancelAccepted), flag(got.ProcessStopped),
			flag(got.ResourcesReleased), accepted, stopped, released)
	}
}

func wantStatus(t *testing.T, res rudy.Result, status rudy.Status) {
	t.Helper()
	if res.Status != status {
		t.Errorf("Status = %q，應為 %q", res.Status, status)
	}
	if res.Task != nil && res.Task.Status != status {
		t.Errorf("紀錄狀態 = %q，應為 %q", res.Task.Status, status)
	}
}

func wantReceipt(t *testing.T, res rudy.Result, status rudy.VerificationStatus, reason string) {
	t.Helper()
	v := res.Verification
	check := rudy.CheckResult{Status: status, Reason: reason}
	if v.Status != status || v.Reason != reason || v.Receipt != check || v.Schema.Status != rudy.Unverified {
		t.Errorf("驗證 %+v，應為 %s %q", v, status, reason)
	}
}

// recordOps 是以任務紀錄呼叫的公開操作。
var recordOps = []struct {
	name string
	run  func(context.Context, *corgi.Client, rudy.TaskRecord) (rudy.Status, error)
}{
	{"get", func(ctx context.Context, c *corgi.Client, r rudy.TaskRecord) (rudy.Status, error) {
		res, err := c.Get(ctx, r)
		return res.Status, err
	}},
	{"check_status", func(ctx context.Context, c *corgi.Client, r rudy.TaskRecord) (rudy.Status, error) {
		out, err := c.CheckStatus(ctx, r)
		return out.Status, err
	}},
	{"wait", func(ctx context.Context, c *corgi.Client, r rudy.TaskRecord) (rudy.Status, error) {
		res, err := c.Wait(ctx, r)
		return res.Status, err
	}},
	{"cancel", func(ctx context.Context, c *corgi.Client, r rudy.TaskRecord) (rudy.Status, error) {
		res, err := c.Cancel(ctx, r)
		return res.Status, err
	}},
	{"confirm_stop", func(ctx context.Context, c *corgi.Client, r rudy.TaskRecord) (rudy.Status, error) {
		_, err := c.ConfirmStop(ctx, r)
		return r.Status, err
	}},
	{"subscribe", func(ctx context.Context, c *corgi.Client, r rudy.TaskRecord) (rudy.Status, error) {
		res, err := c.Subscribe(ctx, r, nil)
		return res.Status, err
	}},
	{"recover", func(ctx context.Context, c *corgi.Client, r rudy.TaskRecord) (rudy.Status, error) {
		res, err := c.Recover(ctx, r)
		return res.Status, err
	}},
}
