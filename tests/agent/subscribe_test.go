// RU-12：Subscribe 的紀錄核對、開啟重試、中斷與接續（A10、A12）。
package agent_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

type subscribeRun struct {
	f      *fake
	source rudy.Source
	record rudy.TaskRecord
	rec    *recorder
	res    rudy.Result
	err    error
}

// runSubscribe 以 h 回覆訂閱。重啟後的用戶端不指定繫結，名片端點一律失敗。
func runSubscribe(t *testing.T, b binding, h handler, edit func(*rudy.Source), rec *recorder) subscribeRun {
	t.Helper()
	f := newFake(t, b)
	f.onCard(status(500))
	f.on(h)
	record := savedRecord(f.source(), rudy.StatusAccepted)
	source := needCard(f.source())
	if edit != nil {
		edit(&source)
	}
	if rec == nil {
		rec = &recorder{}
	}
	start := time.Now()
	res, err := newClient(t, source).Subscribe(testContext(t), record, rec.event)
	assertPrompt(t, start)
	return subscribeRun{f, source, record, rec, res, err}
}

func (r subscribeRun) with(status rudy.Status) rudy.TaskRecord {
	record := r.record
	record.Status = status
	return record
}

func TestSubscribe(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, tenant := range []string{"", "synthetic-tenant"} {
			payloads := []string{
				taskEvent("TASK_STATE_WORKING"),
				artifactEvent("a1", false, textPart("甲")),
				artifactEvent("a1", true, textPart("乙")),
				statusEvent("TASK_STATE_COMPLETED", ""),
			}
			f := newFake(t, b)
			f.onCard(status(500))
			f.on(emitHang(payloads...))
			record := savedRecord(f.source(), rudy.StatusAccepted)
			record.Target.Tenant = tenant
			record.Stop.CancelAccepted = new(true)
			source := needCard(f.source())
			source.Version = "99"
			source.CardTrust = rudy.CardTrust{SigningKeyRef: cardKeyRef}
			var rec recorder
			res, err := newClient(t, source).Subscribe(testContext(t), persist(t, record), rec.event)
			if err != nil {
				t.Fatalf("Subscribe: %v", err)
			}
			want := record
			want.Status = rudy.StatusCompleted
			assertRecord(t, res, want)
			if res.Text != "甲乙" {
				t.Errorf("Text = %q", res.Text)
			}
			assertArtifacts(t, res.RawOutput, []string{"a1", textPart("甲"), textPart("乙")})
			assertMetadata(t, res, "a2a.state", `"TASK_STATE_COMPLETED"`)
			assertUnverified(t, res)
			assertEvents(t, rec.events, record.RequestID, taskID,
				wantEvent{rudy.EventTaskStatus, "task", rudy.StatusAccepted, "", payloads[0]},
				wantEvent{rudy.EventArtifact, "artifactUpdate", "", "甲", payloads[1]},
				wantEvent{rudy.EventArtifact, "artifactUpdate", "", "乙", payloads[2]},
				wantEvent{rudy.EventTaskStatus, "statusUpdate", rudy.StatusCompleted, "", payloads[3]})
			f.assertStreamCounts(t, 0, 0, 1)
			if n := creds(source).calls[cardKeyRef]; n != 0 {
				t.Errorf("取名片金鑰 %d 次", n)
			}

			sent := f.last(t, opSubscribe)
			checkHeaders(t, sent)
			if sent.taskID != taskID || sent.tenant != tenant || sent.rpc != (b.protocol == rudy.A2AJSONRPC) {
				t.Errorf("訂閱 id=%q tenant=%q rpc=%v", sent.taskID, sent.tenant, sent.rpc)
			}
			if !sent.rpc {
				path := basePath + "/tasks/" + taskID + ":subscribe"
				if tenant != "" {
					path = basePath + "/" + tenant + "/tasks/" + taskID + ":subscribe"
				}
				if sent.path != path || sent.method != http.MethodPost && sent.method != http.MethodGet {
					t.Errorf("請求 %s %s", sent.method, sent.path)
				}
			}
		}
	})
}

func TestSubscribeNilCallback(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(emit(taskEvent("TASK_STATE_WORKING"), statusEvent("TASK_STATE_COMPLETED", "")))
		source := f.source()
		res, err := newClient(t, source).Subscribe(testContext(t), savedRecord(source, rudy.StatusAccepted), nil)
		if err != nil || res.Status != rudy.StatusCompleted {
			t.Errorf("status=%q err=%v", res.Status, err)
		}
	})
}

// 紀錄核對與查件相同。
func TestSubscribeRecordMismatch(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f, trap := newFake(t, b), newFake(t, b)
		other := rudy.A2AHTTPJSON
		if b.protocol == rudy.A2AHTTPJSON {
			other = rudy.A2AJSONRPC
		}
		source := f.source()
		source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.endpoint())
		client := newClient(t, source)
		cases := []struct {
			name string
			edit func(r *rudy.TaskRecord)
			want rudy.ErrorKind
		}{
			{"來源 ID", func(r *rudy.TaskRecord) { r.SourceID = "another-source" }, rudy.InvalidRequest},
			{"缺 TaskID", func(r *rudy.TaskRecord) { r.TaskID = "" }, rudy.InvalidRequest},
			{"來源種類", func(r *rudy.TaskRecord) { r.Target.Kind = rudy.SourceCorgi }, rudy.EndpointDenied},
			{"網址", func(r *rudy.TaskRecord) { r.Target.Endpoint = trap.endpoint() }, rudy.EndpointDenied},
			{"繫結", func(r *rudy.TaskRecord) { r.Target.Protocol = other }, rudy.EndpointDenied},
		}
		for _, c := range cases {
			record := savedRecord(source, rudy.StatusAccepted)
			c.edit(&record)
			var rec recorder
			res, err := client.Subscribe(testContext(t), record, rec.event)
			assertKinds(t, err, c.want)
			assertStatus(t, res.Status, record.Status)
			if res.Task != nil && string(marshal(*res.Task)) != string(marshal(record)) {
				t.Errorf("%s：紀錄被改動", c.name)
			}
			if len(rec.events) != 0 {
				t.Errorf("%s：呼叫了回呼", c.name)
			}
		}
		if n := creds(source).total(); n != 0 {
			t.Errorf("取憑證 %d 次", n)
		}
		f.assertNoConnections(t)
		trap.assertNoConnections(t)
	})
}

// ---- 開啟失敗與重試 ----

// assertSubscribeFailed 失敗時保留紀錄，不含 UnknownOutcome。
func assertSubscribeFailed(t *testing.T, r subscribeRun, requests int, kinds ...rudy.ErrorKind) {
	t.Helper()
	assertKinds(t, r.err, kinds...)
	assertNoLeak(t, r.err)
	assertKept(t, r.res, r.record)
	r.f.assertStreamCounts(t, 0, 0, requests)
}

func TestSubscribeOpenErrors(t *testing.T) {
	t.Parallel()
	body := func(s string) handler { return func(c *call) { c.ok(s) } }
	cases := []struct {
		name     string
		h        handler
		edit     func(*rudy.Source)
		requests int
		kind     rudy.ErrorKind
	}{
		{name: "401", h: status(401), requests: 1, kind: rudy.AuthenticationFailed},
		{name: "403", h: status(403), requests: 1, kind: rudy.PermissionDenied},
		{name: "429", h: status(429), requests: 3, kind: rudy.RateLimited},
		{name: "500", h: status(500), requests: 3, kind: rudy.Unavailable},
		{name: "503", h: status(503), requests: 3, kind: rudy.Unavailable},
		{name: "標頭前斷線", h: func(c *call) { c.drop() }, requests: 3, kind: rudy.Unavailable},
		{name: "503 停用重試", h: status(503), edit: func(s *rudy.Source) { s.MaxReadRetries = new(0) }, requests: 1, kind: rudy.Unavailable},
		{name: "一般 JSON 回覆", h: body(taskEvent("TASK_STATE_COMPLETED")), requests: 1, kind: rudy.InvalidResponse},
		{name: "HTML", h: func(c *call) { writeJSON(c.w, 200, []byte("<html>"+secretEcho)) }, requests: 1, kind: rudy.InvalidResponse},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				assertSubscribeFailed(t, runSubscribe(t, b, c.h, c.edit, nil), c.requests, c.kind)
			})
		})
	}
}

func TestSubscribeNamedErrors(t *testing.T) {
	t.Parallel()
	for _, e := range namedErrors {
		t.Run(e.reason, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := runSubscribe(t, b, func(c *call) { c.named(e) }, nil, nil)
				assertSubscribeFailed(t, r, 1, e.kind)
				if got := sourceError(t, r.err).SourceCode; got != e.reason {
					t.Errorf("SourceCode = %q", got)
				}
			})
		})
	}
}

func TestSubscribeOpenRecovers(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		done := emit(statusEvent("TASK_STATE_COMPLETED", ""))
		r := runSubscribe(t, b, func(c *call) {
			switch c.n {
			case 1:
				c.w.Header().Set("Retry-After", "1")
				c.plain(429)
			case 2:
				c.plain(503)
			default:
				done(c)
			}
		}, nil, nil)
		if r.err != nil {
			t.Fatalf("Subscribe: %v", r.err)
		}
		assertStatus(t, r.res.Status, rudy.StatusCompleted)
		r.f.assertStreamCounts(t, 0, 0, 3)
		calls := r.f.ops(opSubscribe)
		if gap := calls[1].at.Sub(calls[0].at); gap < 900*time.Millisecond {
			t.Errorf("未遵守 Retry-After，只隔 %v", gap)
		}
		if len(r.rec.events) != 1 {
			t.Errorf("事件 %d 個", len(r.rec.events))
		}
	})
}

func TestSubscribeHeaderTimeoutAndRefused(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		r := runSubscribe(t, b, func(c *call) { c.hang() }, func(s *rudy.Source) {
			s.Timeouts.Send, s.Timeouts.Query = 400*time.Millisecond, 400*time.Millisecond
			s.Timeouts.StreamIdle = 10 * time.Second
		}, nil)
		assertKinds(t, r.err, rudy.Timeout)
		assertKept(t, r.res, r.record)

		source := refusedSource(t, newFake(t, b))
		record := savedRecord(source, rudy.StatusAccepted)
		res, err := newClient(t, source).Subscribe(testContext(t), record, nil)
		assertKinds(t, err, rudy.Unavailable)
		assertKept(t, res, record)
	})
}

func TestSubscribeRedirect(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		trap := newFake(t, b)
		r := runSubscribe(t, b, func(c *call) {
			http.Redirect(c.w, c.r, trap.endpoint()+"/tasks/x:subscribe", http.StatusTemporaryRedirect)
		},
			func(s *rudy.Source) {
				s.Network.PrivateHTTPEndpoints = append(s.Network.PrivateHTTPEndpoints, trap.endpoint())
			}, nil)
		assertSubscribeFailed(t, r, 1, rudy.EndpointDenied)
		trap.assertNoConnections(t)
	})
}

// ---- 開啟後中斷：不重連 ----

func TestSubscribeInterrupted(t *testing.T) {
	t.Parallel()
	working := taskEvent("TASK_STATE_WORKING")
	after := func(write func(s *sse)) handler {
		return func(c *call) {
			s := c.stream()
			s.send(working)
			write(s)
		}
	}
	cases := []struct {
		name   string
		h      handler
		edit   func(*rudy.Source)
		events int
		kind   rudy.ErrorKind
	}{
		{"沒有事件就結束", emit(), nil, 0, rudy.Unavailable},
		{"沒有事件就斷線", func(c *call) { c.stream(); abort() }, nil, 0, rudy.Unavailable},
		{"提前結束", emit(working), nil, 1, rudy.Unavailable},
		{"斷線", after(func(*sse) { abort() }), nil, 1, rudy.Unavailable},
		{"閒置", after(func(s *sse) { s.c.hang() }), func(s *rudy.Source) { s.Timeouts.StreamIdle = 400 * time.Millisecond }, 1, rudy.Timeout},
		{"整體期限", after(func(s *sse) {
			for s.c.r.Context().Err() == nil {
				time.Sleep(100 * time.Millisecond)
				s.write(": ping\n\n")
			}
		}), func(s *rudy.Source) { s.Timeouts.Wait = 900 * time.Millisecond }, 1, rudy.Timeout},
		{"事件不是 JSON", after(func(s *sse) { s.write("data: {" + secretEcho + "\n\n"); s.c.hang() }), nil, 1, rudy.InvalidResponse},
		{"首個事件屬其他任務", emitHang(`{"task":` + taskJSON("task-other", "TASK_STATE_COMPLETED") + `}`), nil, 0, rudy.InvalidResponse},
		{"後續事件屬其他任務", after(func(s *sse) {
			s.send(`{"statusUpdate":{"taskId":"task-other","contextId":"c","status":{"state":"TASK_STATE_COMPLETED"}}}`)
			s.c.hang()
		}), nil, 1, rudy.InvalidResponse},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := runSubscribe(t, b, c.h, c.edit, nil)
				assertSubscribeFailed(t, r, 1, c.kind)
				if len(r.rec.events) != c.events {
					t.Errorf("事件 %d 個，預期 %d", len(r.rec.events), c.events)
				}
			})
		})
	}
}

func TestSubscribeErrorEvent(t *testing.T) {
	t.Parallel()
	for code, kind := range map[int]rudy.ErrorKind{-32001: rudy.InvalidRequest, -32603: rudy.Unavailable, -31403: rudy.PermissionDenied} {
		t.Run(kind.Error(), func(t *testing.T) {
			t.Parallel()
			r := runSubscribe(t, jsonRPC, func(c *call) {
				c.stream().write(rpcErrorEvent(c, code, ""))
				c.hang()
			}, nil, nil)
			// 成功標頭後不重試，即使是暫時錯誤。
			assertSubscribeFailed(t, r, 1, kind)
		})
	}
}

func TestSubscribeCallerCancel(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		f.on(emitHang(taskEvent("TASK_STATE_WORKING")))
		source := f.source()
		record := savedRecord(source, rudy.StatusAccepted)
		ctx, cancel := context.WithCancel(testContext(t))
		defer cancel()
		res, err := newClient(t, source).Subscribe(ctx, record, func(context.Context, rudy.Event) error {
			time.AfterFunc(100*time.Millisecond, cancel)
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
		assertKinds(t, err)
		assertRecord(t, res, record)
		f.assertStreamCounts(t, 0, 0, 1)
	})
}

func TestSubscribeStops(t *testing.T) {
	t.Parallel()
	for _, s := range states {
		t.Run(s.state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				needs := s.state == "TASK_STATE_INPUT_REQUIRED" || s.state == "TASK_STATE_AUTH_REQUIRED"
				h := emitHang(statusEvent(s.state, ""), artifactEvent("late", false, textPart("晚")))
				if s.status == rudy.StatusAccepted && !needs {
					h = emit(statusEvent(s.state, ""), statusEvent("TASK_STATE_COMPLETED", ""))
				}
				r := runSubscribe(t, b, h, nil, nil)
				switch {
				case needs:
					assertKinds(t, r.err, rudy.UnsupportedCapability)
					if got := sourceError(t, r.err).SourceCode; got != s.state {
						t.Errorf("SourceCode = %q", got)
					}
					assertRecord(t, r.res, r.record)
				case r.err != nil:
					t.Fatalf("Subscribe: %v", r.err)
				case s.status == rudy.StatusAccepted:
					assertRecord(t, r.res, r.with(rudy.StatusCompleted))
				default:
					assertRecord(t, r.res, r.with(s.status))
				}
				want := 1
				if s.status == rudy.StatusAccepted && !needs {
					want = 2
				}
				if len(r.rec.events) != want {
					t.Errorf("事件 %d 個，預期 %d", len(r.rec.events), want)
				}
				r.f.assertStreamCounts(t, 0, 0, 1)
			})
		})
	}
}

func TestSubscribeCallbackFailure(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for n, status := range map[int]rudy.Status{1: rudy.StatusAccepted, 2: rudy.StatusCompleted} {
			r := runSubscribe(t, b, emitHang(taskEvent("TASK_STATE_WORKING"), statusEvent("TASK_STATE_COMPLETED", "")), nil, failAt(n)())
			if r.err != errCallback {
				t.Errorf("須原樣回傳回呼錯誤：%v", r.err)
			}
			assertRecord(t, r.res, r.with(status))
			if len(r.rec.events) != n {
				t.Errorf("事件 %d 個", len(r.rec.events))
			}
			r.f.assertStreamCounts(t, 0, 0, 1)
		}
	})
}

// 串流中斷後由保存的紀錄接續，全程只送件一次。
func TestResumeAfterStreamInterrupted(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		subscribe := emit(taskEvent("TASK_STATE_WORKING"), statusEvent("TASK_STATE_COMPLETED", ""))
		f := newStreamFake(t, b, func(c *call) {
			switch c.op {
			case opStream:
				c.stream().send(taskEvent("TASK_STATE_WORKING"))
				abort()
			case opSubscribe:
				subscribe(c)
			default:
				c.succeed()
			}
		})
		var rec recorder
		_, err := newClient(t, f.source()).Stream(testContext(t), newRequest(), rec.options())
		assertKinds(t, err, rudy.Unavailable)
		if len(rec.tasks) != 1 {
			t.Fatalf("OnTask %d 次", len(rec.tasks))
		}
		record := persist(t, rec.tasks[0])
		client := newClient(t, needCard(f.source()))
		for name, op := range map[string]func() (rudy.Result, error){
			"Get":       func() (rudy.Result, error) { return client.Get(testContext(t), record) },
			"Wait":      func() (rudy.Result, error) { return client.Wait(testContext(t), record) },
			"Recover":   func() (rudy.Result, error) { return client.Recover(testContext(t), record) },
			"Subscribe": func() (rudy.Result, error) { return client.Subscribe(testContext(t), record, nil) },
		} {
			res, err := op()
			if err != nil || res.Status != rudy.StatusCompleted {
				t.Errorf("%s：%q %v", name, res.Status, err)
			}
		}
		if got := []int{len(f.ops(opStream)), len(f.ops(opSend)), len(f.ops(opCancel)), len(f.ops(opCard))}; !slices.Equal(got, []int{1, 0, 0, 1}) {
			t.Errorf("stream/send/cancel/card = %v", got)
		}
	})
}
