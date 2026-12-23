// RU-11：依紀錄查件、紀錄核對、查件重試、恢復與停止證據（A05、A10、A11）。
package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
)

// ---- 紀錄 ----

// persist 模擬消費端保存紀錄後由另一個程序讀回。
func persist(t *testing.T, record rudy.TaskRecord) rudy.TaskRecord {
	t.Helper()
	var out rudy.TaskRecord
	unmarshal(t, marshal(record), &out)
	return out
}

// savedRecord 是已受理任務保存下來的紀錄。
func savedRecord(source rudy.Source, status rudy.Status) rudy.TaskRecord {
	return wantRecord(source, newRequest(), taskID, "", source.Protocol, status)
}

// assertKept 失敗時結果須保留紀錄的狀態與識別碼，且不帶成果。
func assertKept(t *testing.T, res rudy.Result, record rudy.TaskRecord) {
	t.Helper()
	assertRecord(t, res, record)
	assertOutput(t, res, "", "", "")
}

func assertSameRecord(t *testing.T, got, want rudy.TaskRecord) {
	t.Helper()
	if string(marshal(got)) != string(marshal(want)) {
		t.Errorf("紀錄\n得到 %s\n預期 %s", marshal(got), marshal(want))
	}
}

// assertNoHistory 查件不得要求歷史訊息。
func assertNoHistory(t *testing.T, c *call) {
	t.Helper()
	if c.rpc {
		var params struct {
			HistoryLength *int `json:"historyLength"`
		}
		unmarshal(t, c.params, &params)
		if params.HistoryLength != nil && *params.HistoryLength != 0 {
			t.Errorf("historyLength = %d", *params.HistoryLength)
		}
		return
	}
	query, err := url.ParseQuery(c.query)
	if err != nil {
		t.Errorf("查詢字串 %q", c.query)
	}
	for key, values := range query {
		if key != "historyLength" || len(values) != 1 || values[0] != "0" {
			t.Errorf("查詢字串 %q", c.query)
		}
	}
}

// ---- 重啟後查件 ----

// 送件後重建 Client，依保存的紀錄查原任務，不取名片、不重送。
func TestGetAfterRestart(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, tenant := range []string{"", "synthetic-tenant"} {
			f := newFake(t, b)
			f.editCard(func(doc map[string]any) {
				doc["supportedInterfaces"] = []any{tenantIface(f.endpoint(), b.card, tenant)}
			})
			res, err := newClient(t, needCard(f.source())).Send(testContext(t), newRequest())
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			record := persist(t, *res.Task)

			// 重啟後的設定不指定繫結，名片信任設定已無法通過也不影響查件。
			source := needCard(f.source())
			source.CardTrust = rudy.CardTrust{Digest: digestOf([]byte("stale")), SigningKeyRef: cardKeyRef}
			f.onCard(func(c *call) { c.plain(500) })
			client := newClient(t, source)
			got, err := client.Get(testContext(t), record)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			want := record
			want.Status = rudy.StatusCompleted
			assertRecord(t, got, want)
			assertUnverified(t, got)
			assertNoStop(t, got.Task.Stop)
			updated, err := client.CheckStatus(testContext(t), record)
			if err != nil {
				t.Fatalf("CheckStatus: %v", err)
			}
			assertSameRecord(t, updated, want)
			f.assertCounts(t, 1, 1, 2, 0)
			if n := creds(source).calls[cardKeyRef]; n != 0 {
				t.Errorf("查件取了名片金鑰 %d 次", n)
			}

			for _, c := range f.ops(opGet) {
				checkHeaders(t, c)
				assertNoHistory(t, c)
				if c.taskID != taskID || c.tenant != tenant || c.rpc != (b.protocol == rudy.A2AJSONRPC) {
					t.Errorf("查件 id=%q tenant=%q rpc=%v path=%s", c.taskID, c.tenant, c.rpc, c.path)
				}
				if !c.rpc {
					want := basePath + "/tasks/" + taskID
					if tenant != "" {
						want = basePath + "/" + tenant + "/tasks/" + taskID
					}
					if c.method != http.MethodGet || c.escaped != want || len(c.body) != 0 {
						t.Errorf("請求 %s %s 本文 %d 位元組", c.method, c.escaped, len(c.body))
					}
				}
			}
		}
	})
}

func TestGetStates(t *testing.T) {
	t.Parallel()
	for _, s := range states {
		t.Run(s.state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				f.on(func(c *call) { c.ok(fullTask(s.state, "", "", `{"vendor.number":1.00}`)) })
				source := f.source()
				client := newClient(t, source)
				record := savedRecord(source, rudy.StatusAccepted)
				record.Stop.CancelAccepted = new(true) // 既有證據須保留，不得補上其他欄位。
				want := record
				want.Status = s.status

				res, err := client.Get(testContext(t), record)
				if err != nil {
					t.Fatalf("Get: %v", err)
				}
				assertRecord(t, res, want)
				assertMetadata(t, res, "a2a.state", `"`+s.state+`"`)
				assertMetadata(t, res, "vendor.number", `1.00`)
				assertUnverified(t, res)

				updated, err := client.CheckStatus(testContext(t), record)
				if err != nil {
					t.Fatalf("CheckStatus: %v", err)
				}
				assertSameRecord(t, updated, want)
				f.assertCounts(t, 0, 0, 2, 0)
			})
		})
	}
}

func TestGetOutput(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) { c.ok(fullTask("TASK_STATE_COMPLETED", "狀態訊息", rawArtifacts, "")) })
		source := f.source()
		res, err := newClient(t, source).Get(testContext(t), savedRecord(source, rudy.StatusAccepted))
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		assertOutput(t, res, "甲乙\n丙", rawData, rawArtifacts)
	})
}

// 版本不同仍可查舊任務，結果保留原版本。
func TestGetWithNewerSourceVersion(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		record := savedRecord(source, rudy.StatusAccepted)
		source.Version = "99"
		res, err := newClient(t, source).Get(testContext(t), record)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		record.Status = rudy.StatusCompleted
		assertRecord(t, res, record)
	})
}

// 任務識別碼可能含保留字元，須原樣送達且不得改變路徑結構。
func TestGetTaskIDEscaping(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, id := range []string{"urn:synthetic:task-1", "task 甲+?#&=;@", "a.b~c_d-e"} {
			f := newFake(t, b)
			source := f.source()
			record := savedRecord(source, rudy.StatusAccepted)
			record.TaskID = id
			res, err := newClient(t, source).Get(testContext(t), record)
			if err != nil {
				t.Errorf("%q: %v", id, err)
				continue
			}
			f.assertCounts(t, 0, 0, 1, 0)
			if got := f.last(t, opGet); got.taskID != id || res.TaskID != id {
				t.Errorf("%q 送達 %q（%s）", id, got.taskID, got.escaped)
			}
		}
	})
}

// 含路徑字元的識別碼只能當成單一段落，或在送出前拒絕。
func TestTaskIDCannotChangeOperation(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, id := range []string{"../message:send", "x/../../../other", "a/b", "x:cancel"} {
			f := newFake(t, b)
			source := f.source()
			record := savedRecord(source, rudy.StatusAccepted)
			record.TaskID = id
			_, err := newClient(t, source).Get(testContext(t), record)
			for _, c := range f.ops() {
				if c.op != opGet || c.taskID != id {
					t.Errorf("%q 造成 %s 請求 %s %s（err=%v）", id, c.op, c.method, c.escaped, err)
				}
			}
		}
	})
}

// ---- 紀錄核對 ----

var recordOps = map[string]func(*agent.Client, context.Context, rudy.TaskRecord) (rudy.Result, error){
	"Get":     (*agent.Client).Get,
	"Wait":    (*agent.Client).Wait,
	"Cancel":  (*agent.Client).Cancel,
	"Recover": (*agent.Client).Recover,
	"CheckStatus": func(c *agent.Client, ctx context.Context, r rudy.TaskRecord) (rudy.Result, error) {
		out, err := c.CheckStatus(ctx, r)
		return rudy.Result{Status: out.Status, TaskID: out.TaskID, Task: &out}, err
	},
}

// 紀錄與目前來源不符時零連線、不取憑證，保留原狀態。
func TestRecordMismatch(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f, trap := newFake(t, b), newFake(t, b)
		other := rudy.A2AHTTPJSON
		if b.protocol == rudy.A2AHTTPJSON {
			other = rudy.A2AJSONRPC
		}
		cases := []struct {
			name string
			edit func(r *rudy.TaskRecord)
			want rudy.ErrorKind
		}{
			{"來源 ID", func(r *rudy.TaskRecord) { r.SourceID = "another-source" }, rudy.InvalidRequest},
			{"來源 ID 空白", func(r *rudy.TaskRecord) { r.SourceID = "" }, rudy.InvalidRequest},
			{"缺 TaskID", func(r *rudy.TaskRecord) { r.TaskID = "" }, rudy.InvalidRequest},
			{"來源種類", func(r *rudy.TaskRecord) { r.Target.Kind = rudy.SourceCorgi }, rudy.EndpointDenied},
			{"改綁其他主機", func(r *rudy.TaskRecord) { r.Target.Endpoint = trap.endpoint() }, rudy.EndpointDenied},
			{"改綁其他路徑", func(r *rudy.TaskRecord) { r.Target.Endpoint = f.server.URL + "/deploy/other" }, rudy.EndpointDenied},
			{"繫結", func(r *rudy.TaskRecord) { r.Target.Protocol = other }, rudy.EndpointDenied},
		}
		source := f.source()
		source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.endpoint())
		client := newClient(t, source)
		for _, c := range cases {
			for name, op := range recordOps {
				if c.name == "缺 TaskID" && name == "Recover" {
					continue
				}
				record := savedRecord(source, rudy.StatusCompleted)
				c.edit(&record)
				res, err := op(client, testContext(t), record)
				if !errors.Is(err, c.want) || errors.Is(err, rudy.UnknownOutcome) {
					t.Errorf("%s／%s：err = %v，預期 %v", c.name, name, err, c.want)
				}
				if res.Status != record.Status {
					t.Errorf("%s／%s：Status = %q", c.name, name, res.Status)
				}
				if res.Task != nil && string(marshal(*res.Task)) != string(marshal(record)) {
					t.Errorf("%s／%s：紀錄被改動 %s", c.name, name, marshal(res.Task))
				}
				if name == "CheckStatus" && res.TaskID != record.TaskID {
					t.Errorf("%s／CheckStatus：TaskID = %q", c.name, res.TaskID)
				}
			}
		}
		if n := creds(source).total(); n != 0 {
			t.Errorf("核對失敗仍取憑證 %d 次", n)
		}
		f.assertNoConnections(t)
		trap.assertNoConnections(t)
	})
}

// 來源改綁新端點後，舊紀錄不得向新舊任何一端查詢。
func TestReboundSource(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		old, moved := newFake(t, b), newFake(t, b)
		record := savedRecord(old.source(), rudy.StatusAccepted)
		source := moved.source()
		for name, op := range recordOps {
			res, err := op(newClient(t, source), testContext(t), record)
			if !errors.Is(err, rudy.EndpointDenied) || res.Status != rudy.StatusAccepted {
				t.Errorf("%s：Status=%q err=%v", name, res.Status, err)
			}
		}
		old.assertNoConnections(t)
		moved.assertNoConnections(t)
	})
}

// ---- 查件失敗 ----

type queryFailure struct {
	name     string
	h        handler
	edit     func(*rudy.Source)
	attempts int
	kind     rudy.ErrorKind
	code     string // 非空時核對 SourceCode。
}

func queryFailures(b binding) []queryFailure {
	body := func(s string) handler { return func(c *call) { c.ok(s) } }
	cases := []queryFailure{
		{name: "400", h: status(400), attempts: 1, kind: rudy.InvalidRequest},
		{name: "401", h: status(401), attempts: 1, kind: rudy.AuthenticationFailed},
		{name: "撤權 403", h: status(403), attempts: 1, kind: rudy.PermissionDenied},
		{name: "429", h: status(429), attempts: 3, kind: rudy.RateLimited},
		{name: "408", h: status(408), attempts: 3, kind: rudy.Timeout},
		{name: "500", h: status(500), attempts: 3, kind: rudy.Unavailable},
		{name: "502", h: status(502), attempts: 3, kind: rudy.Unavailable},
		{name: "503", h: status(503), attempts: 3, kind: rudy.Unavailable},
		{name: "504", h: status(504), attempts: 3, kind: rudy.Timeout},
		{name: "斷線", h: func(c *call) { c.drop() }, attempts: 3, kind: rudy.Unavailable},
		{name: "503 停用重試", h: status(503), edit: func(s *rudy.Source) { s.MaxReadRetries = new(0) }, attempts: 1, kind: rudy.Unavailable},
		{name: "503 重試一次", h: status(503), edit: func(s *rudy.Source) { s.MaxReadRetries = new(1) }, attempts: 2, kind: rudy.Unavailable},
		{name: "無法解析", h: func(c *call) { writeJSON(c.w, 200, []byte("<html>"+secretEcho)) }, attempts: 1, kind: rudy.InvalidResponse},
		{name: "空物件", h: body(`{}`), attempts: 1, kind: rudy.InvalidResponse},
		{name: "識別碼不符", h: body(`{"id":"task-other","contextId":"c","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":` + rawArtifacts + `}`), attempts: 1, kind: rudy.InvalidResponse},
		{name: "識別碼大小寫不符", h: body(taskJSON(strings.ToUpper(taskID), "TASK_STATE_COMPLETED")), attempts: 1, kind: rudy.InvalidResponse},
		{name: "缺識別碼", h: body(`{"status":{"state":"TASK_STATE_COMPLETED"},"artifacts":` + rawArtifacts + `}`), attempts: 1, kind: rudy.InvalidResponse},
	}
	for _, e := range namedErrors {
		cases = append(cases, queryFailure{name: e.reason, h: func(c *call) { c.named(e) }, attempts: 1, kind: e.kind, code: e.reason})
	}
	if b.protocol == rudy.A2AJSONRPC {
		rpc := func(code int, reason string) handler { return func(c *call) { c.rpcError(200, code, reason) } }
		cases = append(cases,
			queryFailure{name: "-32603", h: rpc(-32603, "INTERNAL_ERROR"), attempts: 3, kind: rudy.Unavailable, code: "INTERNAL_ERROR"},
			queryFailure{name: "-32000", h: rpc(-32000, "SERVER_ERROR"), attempts: 3, kind: rudy.Unavailable, code: "SERVER_ERROR"},
			queryFailure{name: "-32006", h: rpc(-32006, "INVALID_AGENT_RESPONSE"), attempts: 1, kind: rudy.InvalidResponse, code: "INVALID_AGENT_RESPONSE"},
		)
	}
	return cases
}

func TestGetFailures(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, c := range queryFailures(b) {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				for name, op := range map[string]func(*agent.Client, context.Context, rudy.TaskRecord) (rudy.Result, error){
					"Get": recordOps["Get"], "CheckStatus": recordOps["CheckStatus"],
				} {
					f := newFake(t, b)
					f.on(c.h)
					source := f.source()
					if c.edit != nil {
						c.edit(&source)
					}
					record := savedRecord(source, rudy.StatusAccepted)
					res, err := op(newClient(t, source), testContext(t), record)
					assertKinds(t, err, c.kind)
					assertNoLeak(t, err)
					if name == "Get" {
						assertKept(t, res, record)
					} else {
						assertSameRecord(t, *res.Task, record)
					}
					f.assertCounts(t, 0, 0, c.attempts, 0)
					if c.code != "" {
						if got := sourceError(t, err).SourceCode; got != c.code {
							t.Errorf("%s SourceCode = %q，預期 %q", name, got, c.code)
						}
					}
				}
			})
		}
	})
}

func TestGetUnrecognizedState(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, state := range []string{"TASK_STATE_PAUSED_SYNTHETIC", "TASK_STATE_UNSPECIFIED", ""} {
			f := newFake(t, b)
			f.on(func(c *call) { c.ok(taskJSON(c.taskID, state)) })
			source := f.source()
			record := savedRecord(source, rudy.StatusAccepted)
			client := newClient(t, source)
			res, err := client.Get(testContext(t), record)
			assertKinds(t, err, rudy.InvalidResponse)
			assertRecord(t, res, record)
			updated, err := client.CheckStatus(testContext(t), record)
			assertKinds(t, err, rudy.InvalidResponse)
			assertSameRecord(t, updated, record)
		}
	})
}

func TestGetRecoversAfterTransientErrors(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) {
			if c.n < 3 {
				c.plain(503)
				return
			}
			c.succeed()
		})
		source := f.source()
		res, err := newClient(t, source).Get(testContext(t), savedRecord(source, rudy.StatusAccepted))
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		assertStatus(t, res.Status, rudy.StatusCompleted)
		f.assertCounts(t, 0, 0, 3, 0)
	})
}

func TestGetHonorsRetryAfter(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) {
			if c.n == 1 {
				c.w.Header().Set("Retry-After", "1")
				c.plain(429)
				return
			}
			c.succeed()
		})
		source := f.source()
		if _, err := newClient(t, source).Get(testContext(t), savedRecord(source, rudy.StatusAccepted)); err != nil {
			t.Fatalf("Get: %v", err)
		}
		calls := f.ops(opGet)
		if len(calls) != 2 {
			t.Fatalf("查件 %d 次", len(calls))
		}
		if gap := calls[1].at.Sub(calls[0].at); gap < 900*time.Millisecond {
			t.Errorf("未遵守 Retry-After，只隔 %v", gap)
		}
	})
}

func TestGetTimeoutCancelAndRevokedCredential(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) { c.hang() })
		source := f.source()
		source.Timeouts.Query = 300 * time.Millisecond
		record := savedRecord(source, rudy.StatusAccepted)
		res, err := newClient(t, source).Get(testContext(t), record)
		assertKinds(t, err, rudy.Timeout)
		assertKept(t, res, record)

		source.Timeouts.Query = 0
		ctx, cancel := context.WithCancel(testContext(t))
		defer cancel()
		f.on(func(c *call) { cancel(); c.hang() })
		res, err = newClient(t, source).Get(ctx, record)
		if !errors.Is(err, context.Canceled) || errors.Is(err, rudy.UnknownOutcome) {
			t.Errorf("err = %v", err)
		}
		assertKept(t, res, record)

		revoked := newFake(t, b)
		source = revoked.source()
		creds(source).revoke(credRef)
		record = savedRecord(source, rudy.StatusAccepted)
		res, err = newClient(t, source).Get(testContext(t), record)
		assertKinds(t, err, rudy.AuthenticationFailed)
		assertNoLeak(t, err)
		assertKept(t, res, record)
		revoked.assertNoConnections(t)
	})
}

func TestConcurrentGet(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		client := newClient(t, source)
		record := savedRecord(source, rudy.StatusAccepted)
		ctx := testContext(t)
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if res, err := client.Get(ctx, record); err != nil || res.Status != rudy.StatusCompleted {
					t.Errorf("Get: %q %v", res.Status, err)
				}
			}()
		}
		wg.Wait()
		f.assertCounts(t, 0, 0, 8, 0)
	})
}

// ---- 恢復 ----

func TestRecoverWithTaskID(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, before := range []rudy.Status{rudy.StatusAccepted, rudy.StatusUnknown} {
			f := newFake(t, b)
			source := needCard(f.source())
			record := savedRecord(f.source(), before)
			res, err := newClient(t, source).Recover(testContext(t), record)
			if err != nil {
				t.Fatalf("Recover: %v", err)
			}
			record.Status = rudy.StatusCompleted
			assertRecord(t, res, record)
			f.assertCounts(t, 0, 0, 1, 0)
			assertNoHistory(t, f.last(t, opGet))
		}
	})
}

// 只有訊息識別碼時無法查回：不連線、不列出任務、不重送。
func TestRecoverWithoutTaskID(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		record := wantRecord(source, newRequest(), "", "", b.protocol, rudy.StatusUnknown)
		res, err := newClient(t, source).Recover(testContext(t), record)
		assertKinds(t, err, rudy.UnsupportedCapability, rudy.UnknownOutcome)
		assertRecord(t, res, record)

		// 送件前先保存的紀錄沒有狀態，查回結果仍為 unknown。
		early := wantRecord(source, newRequest(), "", "", b.protocol, "")
		res, err = newClient(t, source).Recover(testContext(t), early)
		assertKinds(t, err, rudy.UnsupportedCapability, rudy.UnknownOutcome)
		assertStatus(t, res.Status, rudy.StatusUnknown)

		if n := creds(source).total(); n != 0 {
			t.Errorf("取憑證 %d 次", n)
		}
		f.assertNoConnections(t)
	})
}

func TestRecoverAfterLostResponse(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(func(c *call) { c.drop() })
		source := f.source()
		res, err := newClient(t, source).Send(testContext(t), newRequest())
		if !errors.Is(err, rudy.UnknownOutcome) || res.Task == nil {
			t.Fatalf("Send: %v", err)
		}
		record := persist(t, *res.Task)
		got, err := newClient(t, f.source()).Recover(testContext(t), record)
		assertKinds(t, err, rudy.UnsupportedCapability, rudy.UnknownOutcome)
		assertRecord(t, got, record)
		f.assertCounts(t, 0, 1, 0, 0)
	})
}

// ---- 停止證據 ----

func TestConfirmStop(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		client := newClient(t, source)
		for name, stop := range map[string]rudy.StopEvidence{
			"沒有證據":  {},
			"已受理取消": {CancelAccepted: new(true)},
			"已拒絕取消": {CancelAccepted: new(false)},
		} {
			for _, state := range []rudy.Status{rudy.StatusAccepted, rudy.StatusCancelled} {
				record := savedRecord(source, state)
				record.Stop = stop
				got, err := client.ConfirmStop(testContext(t), record)
				assertKinds(t, err, rudy.UnsupportedCapability)
				if string(marshal(got)) != string(marshal(stop)) {
					t.Errorf("%s／%s：%s", name, state, marshal(got))
				}
			}
		}
		if n := creds(source).total(); n != 0 {
			t.Errorf("取憑證 %d 次", n)
		}
		f.assertNoConnections(t)
	})
}

// 紀錄保存格式不含任何明文憑證。
func TestRecordHasNoSecrets(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		source := f.source()
		source.Network.Headers = http.Header{"X-Synthetic-Tenant": {"synthetic-header-value"}}
		res, err := newClient(t, source).Send(testContext(t), newRequest())
		if err != nil || res.Task == nil {
			t.Fatalf("Send: %v", err)
		}
		raw, err := json.Marshal(res.Task)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{secretKey, secretPrompt, secretInput, "synthetic-header-value", credRef} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("紀錄含 %q", secret)
			}
		}
	})
}

// 連線被拒時查件失敗，紀錄不變。
func TestGetConnectionRefused(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		source := refusedSource(t, newFake(t, b))
		record := savedRecord(source, rudy.StatusAccepted)
		res, err := newClient(t, source).Get(testContext(t), record)
		assertKinds(t, err, rudy.Unavailable)
		assertKept(t, res, record)
	})
}

// refusedSource 指向已關閉的接聽埠。
func refusedSource(t *testing.T, f *fake) rudy.Source {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "http://" + listener.Addr().String() + basePath
	listener.Close()
	source := f.source()
	source.Endpoint = endpoint
	source.Network.PrivateHTTPEndpoints = []string{endpoint}
	return source
}
