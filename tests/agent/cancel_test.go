// RU-11：取消至多一次，受理、拒絕與不明的證據欄位（A05、A11）。
package agent_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// assertCancelEvidence 核對 CancelAccepted 三態，程序停止與資源回收一律未知。
func assertCancelEvidence(t *testing.T, res rudy.Result, want *bool) {
	t.Helper()
	if res.Task == nil {
		t.Error("缺少任務紀錄")
		return
	}
	stop := res.Task.Stop
	if string(marshal(stop.CancelAccepted)) != string(marshal(want)) {
		t.Errorf("CancelAccepted = %s，預期 %s", marshal(stop.CancelAccepted), marshal(want))
	}
	if stop.ProcessStopped != nil || stop.ResourcesReleased != nil {
		t.Errorf("不得宣告停止或回收：%s", marshal(stop))
	}
}

func TestCancelAccepted(t *testing.T) {
	t.Parallel()
	for _, s := range states {
		t.Run(s.state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				f.on(func(c *call) { c.ok(fullTask(s.state, "", "", "")) })
				source := f.source()
				record := savedRecord(source, rudy.StatusAccepted)
				res, err := newClient(t, source).Cancel(testContext(t), record)
				if err != nil {
					t.Fatalf("Cancel: %v", err)
				}
				record.Status, record.Stop.CancelAccepted = s.status, new(true)
				assertRecord(t, res, record)
				assertCancelEvidence(t, res, new(true))
				assertMetadata(t, res, "a2a.state", `"`+s.state+`"`)
				f.assertCounts(t, 0, 0, 0, 1)
			})
		})
	}
}

// 重啟後依紀錄取消，沿用紀錄的繫結與租戶，不取名片。
func TestCancelRequest(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, tenant := range []string{"", "synthetic-tenant"} {
			f := newFake(t, b)
			f.onCard(func(c *call) { c.plain(500) })
			record := savedRecord(f.source(), rudy.StatusAccepted)
			record.Target.Tenant = tenant
			res, err := newClient(t, needCard(f.source())).Cancel(testContext(t), persist(t, record))
			if err != nil {
				t.Fatalf("Cancel: %v", err)
			}
			record.Status, record.Stop.CancelAccepted = rudy.StatusCancelled, new(true)
			assertRecord(t, res, record)
			f.assertCounts(t, 0, 0, 0, 1)
			c := f.last(t, opCancel)
			checkHeaders(t, c)
			if c.taskID != taskID || c.tenant != tenant || c.rpc != (b.protocol == rudy.A2AJSONRPC) {
				t.Errorf("取消 id=%q tenant=%q rpc=%v", c.taskID, c.tenant, c.rpc)
			}
			if !c.rpc {
				want := basePath + "/tasks/" + taskID + ":cancel"
				if tenant != "" {
					want = basePath + "/" + tenant + "/tasks/" + taskID + ":cancel"
				}
				if c.method != http.MethodPost || c.path != want || c.query != "" {
					t.Errorf("請求 %s %s?%s", c.method, c.path, c.query)
				}
			}
		}
	})
}

type cancelFailure struct {
	name  string
	h     handler
	edit  func(*rudy.Source)
	kinds []rudy.ErrorKind
}

// runCancel 以 h 回覆取消，核對至多一次、證據欄位與狀態保留。
func runCancel(t *testing.T, b binding, c cancelFailure, evidence *bool) error {
	t.Helper()
	f := newFake(t, b)
	f.on(c.h)
	source := f.source()
	if c.edit != nil {
		c.edit(&source)
	}
	record := savedRecord(source, rudy.StatusAccepted)
	res, err := newClient(t, source).Cancel(testContext(t), record)
	assertKinds(t, err, c.kinds...)
	assertNoLeak(t, err)
	record.Stop.CancelAccepted = evidence
	assertKept(t, res, record)
	assertCancelEvidence(t, res, evidence)
	f.assertCounts(t, 0, 0, 0, 1)
	return err
}

// 來源明確拒絕：CancelAccepted 為 false，狀態保留原值。
func TestCancelRejected(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for code, kind := range map[int]rudy.ErrorKind{
			400: rudy.InvalidRequest, 401: rudy.AuthenticationFailed, 403: rudy.PermissionDenied,
			409: rudy.InvalidRequest, 429: rudy.RateLimited, 501: rudy.UnsupportedCapability,
		} {
			err := runCancel(t, b, cancelFailure{h: status(code), kinds: []rudy.ErrorKind{kind}}, new(false))
			if got := sourceError(t, err).HTTPStatus; got != code {
				t.Errorf("HTTPStatus = %d，預期 %d", got, code)
			}
		}
		for _, e := range namedErrors {
			err := runCancel(t, b, cancelFailure{h: func(c *call) { c.named(e) }, kinds: []rudy.ErrorKind{e.kind}}, new(false))
			if got := sourceError(t, err).SourceCode; got != e.reason {
				t.Errorf("SourceCode = %q，預期 %q", got, e.reason)
			}
		}
	})
}

// 結果不明：CancelAccepted 維持 nil，錯誤含 UnknownOutcome，不重送。
func TestCancelUnknown(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		short := func(s *rudy.Source) { s.Timeouts.Send, s.Timeouts.Query = 400*time.Millisecond, 400*time.Millisecond }
		unknown := func(k rudy.ErrorKind) []rudy.ErrorKind { return []rudy.ErrorKind{k, rudy.UnknownOutcome} }
		cases := []cancelFailure{
			{name: "408", h: status(408), kinds: unknown(rudy.Timeout)},
			{name: "500", h: status(500), kinds: unknown(rudy.Unavailable)},
			{name: "502", h: status(502), kinds: unknown(rudy.Unavailable)},
			{name: "503", h: status(503), kinds: unknown(rudy.Unavailable)},
			{name: "504", h: status(504), kinds: unknown(rudy.Timeout)},
			{name: "斷線", h: func(c *call) { c.drop() }, kinds: unknown(rudy.Unavailable)},
			{name: "逾時", h: func(c *call) { c.hang() }, edit: short, kinds: unknown(rudy.Timeout)},
			{name: "無法解析", h: func(c *call) { writeJSON(c.w, 200, []byte("<html>"+secretEcho)) }, kinds: unknown(rudy.InvalidResponse)},
			{name: "空物件", h: func(c *call) { c.ok(`{}`) }, kinds: unknown(rudy.InvalidResponse)},
		}
		if b.protocol == rudy.A2AJSONRPC {
			rpc := func(code int, reason string) handler { return func(c *call) { c.rpcError(200, code, reason) } }
			cases = append(cases,
				cancelFailure{name: "-32603", h: rpc(-32603, "INTERNAL_ERROR"), kinds: unknown(rudy.Unavailable)},
				cancelFailure{name: "-32000", h: rpc(-32000, "SERVER_ERROR"), kinds: unknown(rudy.Unavailable)},
				cancelFailure{name: "-32006", h: rpc(-32006, "INVALID_AGENT_RESPONSE"), kinds: unknown(rudy.InvalidResponse)},
				cancelFailure{name: "-32099", h: rpc(-32099, ""), kinds: unknown(rudy.Unavailable)},
			)
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				runCancel(t, b, c, nil)
			})
		}
	})
}

func TestCancelCallerCancel(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		ctx, cancel := context.WithCancel(testContext(t))
		defer cancel()
		f.on(func(c *call) { cancel(); c.hang() })
		source := f.source()
		record := savedRecord(source, rudy.StatusAccepted)
		res, err := newClient(t, source).Cancel(ctx, record)
		assertKinds(t, err, rudy.UnknownOutcome)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
		assertKept(t, res, record)
		assertCancelEvidence(t, res, nil)
		f.assertCounts(t, 0, 0, 0, 1)
	})
}

// 回覆其他任務時不採用內容，也不得當成已受理。
func TestCancelMismatchedReply(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) { c.ok(taskJSON("task-other", "TASK_STATE_CANCELED")) })
		source := f.source()
		record := savedRecord(source, rudy.StatusAccepted)
		res, err := newClient(t, source).Cancel(testContext(t), record)
		if !errors.Is(err, rudy.InvalidResponse) {
			t.Errorf("err = %v", err)
		}
		assertStatus(t, res.Status, rudy.StatusAccepted)
		if res.TaskID != taskID || res.Task == nil || res.Task.Stop.CancelAccepted != nil && *res.Task.Stop.CancelAccepted {
			t.Errorf("不得採用其他任務的回覆：%s", marshal(res.Task))
		}
		f.assertCounts(t, 0, 0, 0, 1)
	})
}

// 連線前失敗不是結果不明，也不是來源拒絕。
func TestCancelNotSent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		source := refusedSource(t, newFake(t, b))
		record := savedRecord(source, rudy.StatusAccepted)
		res, err := newClient(t, source).Cancel(testContext(t), record)
		assertKinds(t, err, rudy.Unavailable)
		assertKept(t, res, record)
		assertCancelEvidence(t, res, nil)

		f := newFake(t, b)
		source = f.source()
		creds(source).revoke(credRef)
		record = savedRecord(source, rudy.StatusAccepted)
		res, err = newClient(t, source).Cancel(testContext(t), record)
		assertKinds(t, err, rudy.AuthenticationFailed)
		assertNoLeak(t, err)
		assertKept(t, res, record)
		assertCancelEvidence(t, res, nil)

		source = f.source()
		record = savedRecord(source, rudy.StatusAccepted)
		ctx, cancel := context.WithCancel(testContext(t))
		cancel()
		res, err = newClient(t, source).Cancel(ctx, record)
		if !errors.Is(err, context.Canceled) || errors.Is(err, rudy.UnknownOutcome) {
			t.Errorf("err = %v", err)
		}
		assertKept(t, res, record)
		assertCancelEvidence(t, res, nil)
		f.assertNoConnections(t)
	})
}

// 3xx 不跟隨，來源可能已處理，屬結果不明。
func TestCancelRedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	for _, code := range []int{301, 302, 303, 307, 308} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				trap, f := newFake(t, b), newFake(t, b)
				f.on(func(c *call) { http.Redirect(c.w, c.r, trap.endpoint()+"/tasks/x:cancel", code) })
				source := f.source()
				source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.endpoint())
				record := savedRecord(source, rudy.StatusAccepted)
				res, err := newClient(t, source).Cancel(testContext(t), record)
				assertKinds(t, err, rudy.EndpointDenied, rudy.UnknownOutcome)
				assertKept(t, res, record)
				assertCancelEvidence(t, res, nil)
				f.assertCounts(t, 0, 0, 0, 1)
				trap.assertNoConnections(t)
			})
		})
	}
}

// 先前已確認受理取消，之後被拒、結果不明或未送出都保留 true。
func TestCancelKeepsEarlierAcceptance(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for name, h := range map[string]handler{
			"拒絕":   func(c *call) { c.named(namedErrors[5]) },
			"撤權":   status(403),
			"不明":   status(503),
			"斷線":   func(c *call) { c.drop() },
			"無法解析": func(c *call) { c.ok(`{}`) },
			"轉址":   func(c *call) { http.Redirect(c.w, c.r, "/elsewhere", http.StatusTemporaryRedirect) },
		} {
			f := newFake(t, b)
			f.on(h)
			source := f.source()
			record := savedRecord(source, rudy.StatusAccepted)
			record.Stop.CancelAccepted = new(true)
			res, err := newClient(t, source).Cancel(testContext(t), record)
			if err == nil {
				t.Errorf("%s：預期錯誤", name)
			}
			assertKept(t, res, record)
			assertCancelEvidence(t, res, new(true))
			f.assertCounts(t, 0, 0, 0, 1)
		}
		source := refusedSource(t, newFake(t, b))
		record := savedRecord(source, rudy.StatusAccepted)
		record.Stop.CancelAccepted = new(true)
		res, err := newClient(t, source).Cancel(testContext(t), record)
		assertKinds(t, err, rudy.Unavailable)
		assertKept(t, res, record)
	})
}
