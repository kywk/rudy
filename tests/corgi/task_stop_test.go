// RU-15：取消與停止證據（A11）。
package corgi_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

// evidence 組出 stop/v1。時間為零的欄位不送出。
func evidence(taskID, attempt, agent string, canceled, stopped, released int64) string {
	out := fmt.Sprintf(`{"taskId":%q,"attemptId":%q,"agentId":%q`, taskID, attempt, agent)
	for _, f := range []struct {
		name string
		at   int64
	}{{"canceledAtMs", canceled}, {"stoppedAtMs", stopped}, {"releasedAtMs", released}} {
		if f.at != 0 {
			out += fmt.Sprintf(`,%q:%d`, f.name, f.at)
		}
	}
	return out + "}"
}

func (g *rig) withEvidence(value string) {
	g.editTask(rudytest.Get, func(task fields) { setMetadata(g.t, task, stopURI, value) })
}

func TestCancel(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 5))
	record := g.send("c")
	// 取消回覆即使帶有停止證據也不採用。
	now := time.Now().UnixMilli()
	g.editTask(rudytest.Cancel, func(task fields) {
		setMetadata(t, task, stopURI, evidence("task-1", "a", "agent-1", now-2, now-1, now))
	})
	res, err := g.client().Cancel(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, res, rudy.StatusCancelled)
	wantStop(t, res.Task.Stop, "true", "nil", "nil")
	wantReceipt(t, res, rudy.Unverified, "")
	if res.Task.Target.AgentID != "" || g.Count(rudytest.Get) != 0 {
		t.Errorf("%+v", res.Task)
	}
}

// Cancel 至多送一次，結果分類同 P3。
func TestCancelOutcome(t *testing.T) {
	t.Parallel()
	problem := func(status int) func(*call) {
		return func(c *call) { c.send(status, "application/problem+json", `{}`) }
	}
	for _, tc := range []struct {
		name     string
		reply    func(*call)
		prior    *bool
		kind     rudy.ErrorKind
		accepted string
		unknown  bool
	}{
		{"拒絕", problem(403), nil, rudy.PermissionDenied, "false", false},
		{"拒絕不改寫先前受理", problem(403), ptr(true), rudy.PermissionDenied, "true", false},
		{"503", problem(503), nil, rudy.Unavailable, "nil", true},
		{"中斷", func(*call) { abortCall() }, nil, rudy.Unavailable, "nil", true},
		{"回覆遺失", func(c *call) { c.forward(); abortCall() }, nil, rudy.Unavailable, "nil", true},
		{"重新導向", func(c *call) { http.Redirect(c.w, c.r, "/x", http.StatusFound) }, nil, rudy.EndpointDenied, "nil", true},
		{"逾時", func(c *call) { c.hang() }, nil, rudy.Timeout, "nil", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t, stateReply(completed, 5))
			record := g.send("c")
			record.Stop.CancelAccepted = tc.prior
			g.set(rudytest.Cancel, tc.reply)
			source := g.source
			source.Timeouts.Send = 300 * time.Millisecond
			res, err := newClient(t, source).Cancel(t.Context(), record)
			want(t, err, tc.kind)
			if unknown(err) != tc.unknown {
				t.Errorf("UnknownOutcome：%v", err)
			}
			wantStatus(t, res, rudy.StatusAccepted)
			wantStop(t, res.Task.Stop, tc.accepted, "nil", "nil")
			if n := len(g.sentTokens(rudytest.Cancel)); n != 1 {
				t.Errorf("取消 %d 次", n)
			}
		})
	}
}

func TestCancelFinishedAndCompletedReply(t *testing.T) {
	t.Parallel()
	g := newRig(t, dataReply(output))
	res := g.mustGet("c")
	out, err := g.client().Cancel(t.Context(), *res.Task)
	wantCode(t, err, rudy.InvalidRequest, "TASK_NOT_CANCELABLE")
	wantStatus(t, out, rudy.StatusCompleted)
	wantStop(t, out.Task.Stop, "false", "nil", "nil")

	// 取消的回覆顯示已完成時，以另一次查件作為成果。
	g.set(rudytest.Cancel, func(c *call) {
		c.send(200, "application/a2a+json", `{"id":"task-1","status":{"state":"`+completed+`"},"artifacts":[{"artifactId":"x","parts":[{"data":1}]}]}`)
	})
	before := g.Count(rudytest.Get)
	out, err = g.client().Cancel(t.Context(), *res.Task)
	if err != nil || string(out.Data) != output || g.Count(rudytest.Get) != before+1 {
		t.Errorf("%+v, %v", out, err)
	}
	wantReceipt(t, out, rudy.Verified, "")
}

func TestStopEvidenceFromGateway(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 5))
	record := g.cancelled("s")
	c := g.client()
	for _, step := range []struct {
		setup             func()
		stopped, released string
		agent             string
	}{
		{func() {}, "nil", "nil", "agent-1"},
		{func() { g.ConfirmStop(record.TaskID, false) }, "true", "nil", "agent-1"},
		{func() { g.ConfirmStop(record.TaskID, true) }, "true", "true", "agent-1"},
	} {
		step.setup()
		stop, err := c.ConfirmStop(t.Context(), record)
		if err != nil {
			t.Fatal(err)
		}
		wantStop(t, stop, "true", step.stopped, step.released)
		res, err := c.Get(t.Context(), record)
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, res, rudy.StatusCancelled)
		wantStop(t, res.Task.Stop, "true", step.stopped, step.released)
		if res.Task.Target.AgentID != step.agent {
			t.Errorf("AgentID %q", res.Task.Target.AgentID)
		}
	}
}

// 任何一項不符即整份不採用，不附錯誤。
func TestStopEvidenceChecks(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 5))
	record := g.cancelled("s")
	now := time.Now().UnixMilli()
	future := now + time.Hour.Milliseconds()
	ev := func(c, s, r int64) string { return evidence("task-1", "a", "agent-1", c, s, r) }
	for _, tc := range []struct {
		name              string
		value             string
		agent             string // 紀錄已有的 AgentID。
		stopped, released string
	}{
		{"完整", ev(now-2, now-1, now), "", "true", "true"},
		{"時間相同", ev(now, now, now), "agent-1", "true", "true"},
		{"尚未釋放", ev(now-2, now-1, 0), "", "true", "nil"},
		{"僅取消時間", ev(now, 0, 0), "", "nil", "nil"},
		{"任務不符", evidence("task-2", "a", "agent-1", now-2, now-1, now), "", "nil", "nil"},
		{"缺 attemptId", evidence("task-1", "", "agent-1", now-2, now-1, now), "", "nil", "nil"},
		{"缺 agentId", evidence("task-1", "a", "", now-2, now-1, now), "", "nil", "nil"},
		{"Agent 與紀錄不同", ev(now-2, now-1, now), "agent-2", "nil", "nil"},
		{"缺取消時間", ev(0, now-1, now), "", "nil", "nil"},
		{"負的時間", ev(-5, now-1, now), "", "nil", "nil"},
		{"非整數", `{"taskId":"task-1","attemptId":"a","agentId":"agent-1","canceledAtMs":1.5,"stoppedAtMs":2}`, "", "nil", "nil"},
		{"停止早於取消", ev(now-1, now-2, now), "", "nil", "nil"},
		{"釋放早於停止", ev(now-3, now-1, now-2), "", "nil", "nil"},
		{"未來的停止", ev(now, future, 0), "", "nil", "nil"},
		{"未來的釋放", ev(now-2, now-1, future), "", "nil", "nil"},
		{"有釋放沒有停止", ev(now-2, 0, now), "", "nil", "nil"},
	} {
		g.withEvidence(tc.value)
		r := record
		r.Target.AgentID = tc.agent
		res, err := g.client().Get(t.Context(), r)
		if err != nil {
			t.Errorf("%s：%v", tc.name, err)
			continue
		}
		if flag(res.Task.Stop.ProcessStopped) != tc.stopped || flag(res.Task.Stop.ResourcesReleased) != tc.released {
			t.Errorf("%s：%s/%s", tc.name, flag(res.Task.Stop.ProcessStopped), flag(res.Task.Stop.ResourcesReleased))
		}
		// 僅取消時間的證據是否算採用沒有約定，不核對 AgentID。
		agent := tc.agent
		if tc.stopped == "true" {
			agent = "agent-1"
		}
		if tc.name != "僅取消時間" && res.Task.Target.AgentID != agent {
			t.Errorf("%s：AgentID %q", tc.name, res.Task.Target.AgentID)
		}
	}
}

// 非取消狀態的 stop/v1 不採用。已確認的欄位不退回，也不改變 CancelAccepted。
func TestStopEvidenceMonotonic(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 5))
	record := g.send("s")
	now := time.Now().UnixMilli()
	full := evidence("task-1", "a", "agent-1", now-2, now-1, now)
	g.editTask(rudytest.Get, func(task fields) {
		task["status"] = state("TASK_STATE_WORKING")
		setMetadata(t, task, stopURI, full)
	})
	stop, err := g.client().ConfirmStop(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	wantStop(t, stop, "nil", "nil", "nil")
	// 他人取消的任務：有停止證據，但本紀錄沒有要求過取消。
	g.editTask(rudytest.Get, func(task fields) {
		task["status"] = state("TASK_STATE_CANCELED")
		setMetadata(t, task, stopURI, full)
	})
	res, err := g.client().Get(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	wantStop(t, res.Task.Stop, "nil", "true", "true")
	for _, weaker := range []string{evidence("task-1", "a", "agent-1", now-2, 0, 0), evidence("task-2", "a", "agent-1", now-2, now-1, now)} {
		g.editTask(rudytest.Get, func(task fields) {
			task["status"] = state("TASK_STATE_CANCELED")
			setMetadata(t, task, stopURI, weaker)
		})
		stop, err = g.client().ConfirmStop(t.Context(), *res.Task)
		if err != nil {
			t.Fatal(err)
		}
		wantStop(t, stop, "nil", "true", "true")
	}
}

// CheckStatus、Wait 與 Recover 也更新停止證據與 AgentID。
func TestStopEvidenceEveryQuery(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 5))
	record := g.cancelled("s")
	g.ConfirmStop(record.TaskID, true)
	out, err := g.client().CheckStatus(t.Context(), record)
	if err != nil || out.Target.AgentID != "agent-1" {
		t.Fatalf("%+v, %v", out, err)
	}
	wantStop(t, out.Stop, "true", "true", "true")
	waited, err := g.client().Wait(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	wantStop(t, waited.Task.Stop, "true", "true", "true")
	lost := record
	lost.TaskID, lost.Status = "", rudy.StatusUnknown
	found, err := g.client().Recover(t.Context(), lost)
	if err != nil {
		t.Fatal(err)
	}
	wantStop(t, found.Task.Stop, "true", "true", "true")
}

func TestConfirmStopQueryFails(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 5))
	record := g.cancelled("s")
	record.Stop.ProcessStopped = ptr(true)
	g.Fail(rudytest.Get, rudytest.Forbidden())
	stop, err := g.client().ConfirmStop(t.Context(), record)
	want(t, err, rudy.PermissionDenied)
	wantStop(t, stop, "true", "true", "nil")
	before := g.Count(rudytest.Get)
	if _, err := g.client().ConfirmStop(t.Context(), record); err != nil || g.Count(rudytest.Get) != before+1 {
		t.Errorf("查件一次：%v", err)
	}
}
