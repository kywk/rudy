package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/runner"
)

func TestExistingProject(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	before := w.tasks(t)
	ctx := testContext(t)
	if err := c.CheckConnection(ctx); err != nil {
		t.Fatalf("CheckConnection：%v%s", err, detail(err))
	}
	directory, err := c.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover：%v%s", err, detail(err))
	}
	status := map[string]string{}
	for _, a := range directory.Agents {
		status[a.Alias] = a.Status
		if a.Alias == "contract" && len(a.InputSchema) == 0 {
			t.Error("contract 沒有業務契約")
		}
	}
	if directory.ProjectID != w.main || status["worker"] != "available" || status["contract"] != "available" {
		t.Errorf("目錄 %s %v", directory.ProjectID, status)
	}
	if _, listed := status["draft"]; listed {
		t.Error("未發布的別名出現在目錄")
	}
	resolved, err := c.Resolve(ctx)
	if err != nil {
		t.Fatalf("Resolve：%v%s", err, detail(err))
	}
	if resolved.Target.ProjectID != w.main || resolved.Target.Alias != "worker" || !resolved.Card.Streaming || !resolved.Card.Receipt || !resolved.Card.Recovery {
		t.Errorf("Resolve：%+v %+v", resolved.Target, resolved.Card)
	}
	if w.tasks(t) != before {
		t.Error("唯讀操作建立了任務")
	}
}

func TestSubproject(t *testing.T) {
	w := setup(t)
	source := w.source("worker", "", w.key)
	source.Corgi = &rudy.CorgiConfig{ParentProjectID: w.main, ExternalProjectID: "ru20-space-1", Alias: "worker"}
	c := newClient(t, source)
	ctx := testContext(t)
	children := func() int { return w.count(t, "catalog_projects", "external_project_id='ru20-space-1'") }

	if _, found, err := c.FindSubproject(ctx); err != nil || found {
		t.Fatalf("建立前查找：found=%v %v%s", found, err, detail(err))
	}
	if err := c.CheckConnection(ctx); err != nil {
		t.Errorf("子專案未建立時 CheckConnection：%v%s", err, detail(err))
	}
	if children() != 0 {
		t.Fatal("唯讀操作建立了子專案")
	}

	req := corgi.SubprojectRequest{Name: "合成子專案", IdempotencyKey: "ru20-intent-1"}
	var subs [4]corgi.Subproject
	var errs [4]error
	var group sync.WaitGroup
	for i := range subs {
		group.Add(1)
		go func() {
			defer group.Done()
			subs[i], errs[i] = c.EnsureSubproject(ctx, req)
		}()
	}
	group.Wait()
	for i := range subs {
		if errs[i] != nil {
			t.Errorf("併發建案 %d：%v%s", i, errs[i], detail(errs[i]))
		}
	}
	sub, err := c.EnsureSubproject(ctx, req)
	if err != nil {
		t.Fatalf("EnsureSubproject：%v%s", err, detail(err))
	}
	for i := range subs {
		if errs[i] == nil && subs[i].ID != sub.ID {
			t.Errorf("併發建案得到不同 ID：%s %s", subs[i].ID, sub.ID)
		}
	}
	if n := children(); n != 1 {
		t.Errorf("Gateway 子專案 %d 個，應為 1", n)
	}
	if sub.ParentID != w.main || sub.ID == w.main || sub.ExternalID != "ru20-space-1" {
		t.Fatalf("子專案 %+v", sub)
	}
	found, ok, err := c.FindSubproject(ctx)
	if err != nil || !ok || found.ID != sub.ID {
		t.Errorf("建立後查找：%+v %v %v", found, ok, err)
	}
	directory, err := c.Discover(ctx)
	if err != nil || directory.ProjectID != sub.ID {
		t.Fatalf("子專案 Discover：%+v %v%s", directory, err, detail(err))
	}
	sent := w.send(t, c, request("ok"))
	if sent.Task.Target.ProjectID != sub.ID {
		t.Errorf("任務專案 %s，應為子專案 %s", sent.Task.Target.ProjectID, sub.ID)
	}
	done, err := c.Wait(ctx, *sent.Task)
	completed(t, done, err)
	verified(t, done)
}

func TestSubprojectLostReply(t *testing.T) {
	w := setup(t)
	source := w.source("worker", "", w.key)
	source.Corgi = &rudy.CorgiConfig{ParentProjectID: w.main, ExternalProjectID: "ru20-space-2", Alias: "worker"}
	c := newClient(t, source)
	ctx := testContext(t)
	req := corgi.SubprojectRequest{Name: "合成子專案二", IdempotencyKey: "ru20-intent-2"}
	children := func() int { return w.count(t, "catalog_projects", "external_project_id='ru20-space-2'") }
	mark := w.proxy.mark()
	dropped := w.proxy.dropOnce("/subprojects")
	// 依 P4 約定，結果不明時 Rudy 在同一次呼叫內查回一次，不再建立。
	sub, err := c.EnsureSubproject(ctx, req)
	if !dropped() {
		t.Fatalf("代理沒有丟棄回覆：%v", err)
	}
	if err != nil || sub.ID == "" {
		t.Fatalf("建案回覆遺失後未查回：%+v %v%s", sub, err, detail(err))
	}
	again, err := c.EnsureSubproject(ctx, req)
	if err != nil || again.ID != sub.ID {
		t.Errorf("再次確認：%+v %v", again, err)
	}
	if n, posts := children(), w.proxy.posts(mark, "/subprojects"); n != 1 || posts != 1 {
		t.Errorf("子專案 %d 個，建案請求 %d 次，均應為 1", n, posts)
	}
}

func TestSendWaitGet(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	ctx := testContext(t)
	req := request("hold")
	sent := w.send(t, c, req)
	if sent.Status != rudy.StatusAccepted || sent.Task.MessageID != req.MessageID || sent.Task.Target.ProjectID != w.main {
		t.Fatalf("Send：%s %+v", sent.Status, sent.Task)
	}
	worker := w.agents["worker"]
	claim := worker.await(t, sent.TaskID, claimed)

	record, err := c.CheckStatus(ctx, *sent.Task)
	if err != nil || record.Status != rudy.StatusAccepted {
		t.Errorf("CheckStatus：%+v %v", record, err)
	}
	// 本機中斷等待不取消遠端任務。
	short, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer stop()
	mark := w.proxy.mark()
	waited, err := c.Wait(short, *sent.Task)
	if err == nil || waited.Status != rudy.StatusAccepted || waited.TaskID != sent.TaskID {
		t.Errorf("中斷等待：%s %v", waited.Status, err)
	}
	if w.proxy.posts(mark, ":cancel") != 0 {
		t.Error("中斷等待發出了取消")
	}
	if err := worker.complete(claim.claim); err != nil {
		t.Fatal(err)
	}
	done, err := c.Wait(ctx, *sent.Task)
	completed(t, done, err)
	verified(t, done)
	if done.Task.Target.AgentID != worker.id {
		t.Errorf("AgentID %q，應為 %q", done.Task.Target.AgentID, worker.id)
	}
	if string(done.RawOutput) == "" || !strings.Contains(string(done.Data), "12345678901234567890") || !strings.Contains(string(done.Data), "1.50") {
		t.Errorf("成果數值未保留原文：Data=%s RawOutput=%s", done.Data, done.RawOutput)
	}
	// 消費端保存後重新載入，以新的用戶端查件。
	saved, err := json.Marshal(done.Task)
	if err != nil {
		t.Fatal(err)
	}
	var loaded rudy.TaskRecord
	if err := json.Unmarshal(saved, &loaded); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), w.key) {
		t.Error("任務紀錄含金鑰")
	}
	again, err := w.client(t, "worker").Get(ctx, loaded)
	completed(t, again, err)
	verified(t, again)
	if n := worker.claims(sent.TaskID); n != 1 {
		t.Errorf("Agent 領件 %d 次，應為 1", n)
	}
}

func TestOutputSchema(t *testing.T) {
	w := setup(t)
	req := request("ok")
	req.OutputSchema = json.RawMessage(`{"type":"object","required":["missing"]}`)
	result, err := runner.Runner{}.Run(testContext(t), w.source("worker", w.main, w.key), req, rudy.RunOptions{})
	if !errors.Is(err, rudy.VerificationFailed) {
		t.Errorf("Schema 不符：%v%s", err, detail(err))
	}
	if result.Status != rudy.StatusCompleted || result.Verification.Schema.Status != rudy.VerificationFailedStatus || result.Task == nil {
		t.Errorf("Schema 不符應保留 completed：%s %+v", result.Status, result.Verification)
	}
}

func TestRunner(t *testing.T) {
	w := setup(t)
	source := w.source("worker", w.main, w.key)
	ctx := testContext(t)
	if err := (runner.Runner{}).CheckConnection(ctx, source); err != nil {
		t.Fatalf("CheckConnection：%v%s", err, detail(err))
	}
	found, err := runner.Runner{}.Discover(ctx, source)
	if err != nil || !slices.ContainsFunc(found, func(c runner.Candidate) bool { return c.ID == "worker" && c.Available }) {
		t.Fatalf("Discover：%+v %v", found, err)
	}
	before := w.tasks(t)
	worker := w.agents["worker"]
	calls := 0
	result, err := runner.Runner{}.Run(ctx, source, request("hold"), rudy.RunOptions{OnTask: func(_ context.Context, r rudy.TaskRecord) error {
		calls++
		return worker.complete(worker.await(t, r.TaskID, claimed).claim)
	}})
	completed(t, result, err)
	verified(t, result)
	if calls != 1 {
		t.Errorf("OnTask 呼叫 %d 次", calls)
	}
	if w.tasks(t)-before != 1 {
		t.Errorf("Gateway 任務增加 %d 筆", w.tasks(t)-before)
	}
}

func TestStream(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	worker := w.agents["worker"]
	ctx := testContext(t)
	before := w.tasks(t)
	mark := w.proxy.mark()
	var mu sync.Mutex
	var order []string
	tasks := make(chan string, 1)
	finished := make(chan error, 1)
	var result rudy.Result
	go func() {
		var err error
		result, err = c.Stream(ctx, request("hold"), rudy.RunOptions{
			OnTask: func(_ context.Context, r rudy.TaskRecord) error {
				mu.Lock()
				order = append(order, "task")
				mu.Unlock()
				tasks <- r.TaskID
				return nil
			},
			OnEvent: func(context.Context, rudy.Event) error {
				mu.Lock()
				order = append(order, "event")
				mu.Unlock()
				return nil
			},
		})
		finished <- err
	}()
	var id string
	select {
	case id = <-tasks:
	case err := <-finished:
		t.Fatalf("Stream 提早結束：%s %v%s", result.Status, err, detail(err))
	case <-ctx.Done():
		t.Fatal("沒有收到任務編號")
	}
	claim := worker.await(t, id, claimed)
	if err := worker.complete(claim.claim); err != nil {
		t.Fatal(err)
	}
	err := <-finished
	completed(t, result, err)
	verified(t, result)
	if len(order) < 2 || order[0] != "task" {
		t.Errorf("回呼順序 %v", order)
	}
	if w.tasks(t)-before != 1 || w.proxy.posts(mark, "message:stream") != 1 {
		t.Errorf("任務增加 %d 筆，串流送件 %d 次", w.tasks(t)-before, w.proxy.posts(mark, "message:stream"))
	}
}

func TestSubscribe(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	worker := w.agents["worker"]
	ctx := testContext(t)
	sent := w.send(t, c, request("hold"))
	claim := worker.await(t, sent.TaskID, claimed)
	before := w.tasks(t)
	events := 0
	var once sync.Once
	result, err := c.Subscribe(ctx, *sent.Task, func(context.Context, rudy.Event) error {
		events++
		once.Do(func() {
			go func() {
				if err := worker.complete(claim.claim); err != nil {
					worker.fault(err.Error())
				}
			}()
		})
		return nil
	})
	completed(t, result, err)
	verified(t, result)
	if events == 0 || w.tasks(t) != before {
		t.Errorf("事件 %d 筆，任務增加 %d 筆", events, w.tasks(t)-before)
	}
}

// lost 讓送件回覆在 Gateway 受理後遺失，再依訊息識別碼查回。
func TestLostReply(t *testing.T) {
	for _, mode := range []string{"send", "stream"} {
		t.Run(mode, func(t *testing.T) {
			w := setup(t)
			c := w.client(t, "worker")
			ctx := testContext(t)
			req := request("hold")
			before, mark := w.tasks(t), w.proxy.mark()
			dropped := w.proxy.dropOnce("message:" + mode)
			var result rudy.Result
			var err error
			if mode == "send" {
				result, err = c.Send(ctx, req)
			} else {
				result, err = c.Stream(ctx, req, rudy.RunOptions{})
			}
			if !dropped() {
				t.Fatalf("代理沒有丟棄回覆：%s %v", result.Status, err)
			}
			if !errors.Is(err, rudy.UnknownOutcome) || result.Status != rudy.StatusUnknown || result.Task == nil || result.Task.TaskID != "" {
				t.Fatalf("回覆遺失：%s %v %+v", result.Status, err, result.Task)
			}
			if w.tasks(t)-before != 1 || w.proxy.posts(mark, "message:"+mode) != 1 {
				t.Errorf("任務增加 %d 筆，送件 %d 次", w.tasks(t)-before, w.proxy.posts(mark, "message:"+mode))
			}
			recovered, err := w.client(t, "worker").Recover(ctx, *result.Task)
			if err != nil || recovered.Status != rudy.StatusAccepted || recovered.TaskID == "" || recovered.Task.TaskID != recovered.TaskID {
				t.Fatalf("Recover：%s %v%s %+v", recovered.Status, err, detail(err), recovered.Task)
			}
			worker := w.agents["worker"]
			claim := worker.await(t, recovered.TaskID, claimed)
			if err := worker.complete(claim.claim); err != nil {
				t.Fatal(err)
			}
			done, err := c.Wait(ctx, *recovered.Task)
			completed(t, done, err)
			verified(t, done)
			if w.tasks(t)-before != 1 || w.proxy.posts(mark, "message:"+mode) != 1 || worker.claims(done.TaskID) != 1 {
				t.Error("查回過程重送或重複領件")
			}
		})
	}
}

func TestRecoverUnknownMessage(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	ctx := testContext(t)
	resolved, err := c.Resolve(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before := w.tasks(t)
	result, err := c.Recover(ctx, rudy.TaskRecord{SourceID: "ru20-worker", SourceVersion: "1", Target: resolved.Target, MessageID: "msg-never-sent", Status: rudy.StatusUnknown})
	var e *rudy.Error
	if !errors.Is(err, rudy.UnknownOutcome) || result.Status != rudy.StatusUnknown || !errors.As(err, &e) || e.SourceCode != corgi.CodeMessageNotFound {
		t.Errorf("查無訊息：%s %v%s", result.Status, err, detail(err))
	}
	if w.tasks(t) != before {
		t.Error("查回建立了任務")
	}
}

func TestSameMessageID(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	ctx := testContext(t)
	req := request("ok")
	first := w.send(t, c, req)
	before := w.tasks(t)
	again, err := c.Send(ctx, req)
	if err != nil || again.TaskID != first.TaskID {
		t.Errorf("同內容再送：%s %s %v%s，原任務 %s", again.Status, again.TaskID, err, detail(err), first.TaskID)
	}
	req.Input.JSON = json.RawMessage(`{"mode":"ok","changed":true}`)
	changed, err := c.Send(ctx, req)
	if changed.Status != rudy.StatusRejected || !errors.Is(err, rudy.InvalidRequest) {
		t.Errorf("同訊息識別碼不同內容：%s %v%s", changed.Status, err, detail(err))
	}
	if w.tasks(t) != before {
		t.Errorf("任務多了 %d 筆", w.tasks(t)-before)
	}
}

func TestPausedAlias(t *testing.T) {
	w := setup(t)
	c := w.client(t, "pausable")
	node := w.agents["pausable"]
	ctx := testContext(t)
	held := w.send(t, c, request("hold"))
	claim := node.await(t, held.TaskID, claimed)
	lostReq := request("hold")
	dropped := w.proxy.dropOnce("message:send")
	lost, _ := c.Send(ctx, lostReq)
	if !dropped() || lost.Task == nil {
		t.Fatal("沒有製造出回覆遺失")
	}

	// 停用 Agent 即暫停發布別名。
	w.update(node, obj{"enabled": false})
	before := w.tasks(t)
	mark := w.proxy.mark()
	directory, err := c.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover：%v", err)
	}
	status := ""
	for _, a := range directory.Agents {
		if a.Alias == "pausable" {
			status = a.Status
		}
	}
	if status != "paused" {
		t.Errorf("停用後目錄狀態 %q，應為 paused", status)
	}
	_, err = c.Resolve(ctx)
	var e *rudy.Error
	if !errors.As(err, &e) || e.SourceCode != corgi.CodeAgentPaused {
		t.Errorf("停用後 Resolve：%v%s", err, detail(err))
	}
	refused, err := c.Send(ctx, request("ok"))
	if err == nil || refused.Status != rudy.StatusNotSent || refused.Task != nil {
		t.Errorf("停用後 Send：%s %v", refused.Status, err)
	}
	if w.tasks(t) != before || w.proxy.posts(mark, "message:send") != 0 {
		t.Error("停用別名仍送出工作")
	}
	got, err := c.Get(ctx, *held.Task)
	if err != nil || got.Status != rudy.StatusAccepted {
		t.Errorf("停用後查件：%s %v%s", got.Status, err, detail(err))
	}
	recovered, err := c.Recover(ctx, *lost.Task)
	if err != nil || recovered.TaskID == "" {
		t.Errorf("停用後依訊息識別碼查回：%s %v%s", recovered.Status, err, detail(err))
	}
	// 停用期間 Gateway 不接受該 Agent 的回報，重新啟用後才交付。
	w.update(node, obj{"enabled": true})
	if err := node.complete(claim.claim); err != nil {
		t.Fatal(err)
	}
	done, err := c.Wait(ctx, *held.Task)
	completed(t, done, err)
	verified(t, done)
}

// 覆核 disable 是下架：目錄不再列出，原任務仍可依紀錄查件。
func TestDisabledPublication(t *testing.T) {
	w := setup(t)
	c := w.client(t, "retired")
	node := w.agents["retired"]
	ctx := testContext(t)
	held := w.send(t, c, request("hold"))
	claim := node.await(t, held.TaskID, claimed)

	w.review(node, "disable")
	before, mark := w.tasks(t), w.proxy.mark()
	_, err := c.Resolve(ctx)
	t.Logf("下架後 Resolve：%v%s", err, detail(err))
	refused, sendErr := c.Send(ctx, request("ok"))
	if err == nil || sendErr == nil || refused.Status != rudy.StatusNotSent || refused.Task != nil {
		t.Errorf("下架後送件：%s %v", refused.Status, sendErr)
	}
	if w.tasks(t) != before || w.proxy.posts(mark, "message:send") != 0 {
		t.Error("下架別名仍送出工作")
	}
	recovered, err := c.Recover(ctx, rudy.TaskRecord{SourceID: held.Task.SourceID, SourceVersion: held.Task.SourceVersion,
		Target: held.Task.Target, MessageID: held.Task.MessageID, Status: rudy.StatusUnknown})
	if err != nil || recovered.TaskID != held.TaskID {
		t.Errorf("下架後依訊息識別碼查回：%s %v%s", recovered.Status, err, detail(err))
	}
	if err := node.complete(claim.claim); err != nil {
		t.Fatal(err)
	}
	done, err := c.Wait(ctx, *held.Task)
	completed(t, done, err)
	verified(t, done)
}

func TestUsage(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	run := func(mode string) rudy.Result {
		ctx := testContext(t)
		sent := w.send(t, c, request(mode))
		done, err := c.Wait(ctx, *sent.Task)
		if mode != "fail" {
			completed(t, done, err)
		} else if err != nil || done.Status != rudy.StatusFailed {
			t.Errorf("失敗任務：%s %v", done.Status, err)
		}
		return done
	}
	number := func(m rudy.Measurement[int64], want int64) bool {
		return m.Value != nil && *m.Value == want && m.Source == rudy.Reported
	}
	missing := func(m rudy.Measurement[int64]) bool { return m.Value == nil && m.Source != rudy.Reported }

	full := run("ok").Usage
	if !number(full.InputTokens, 1250) || !number(full.OutputTokens, 320) || !missing(full.TotalTokens) ||
		full.Cost.Value == nil || *full.Cost.Value != (rudy.Money{Amount: "0.0125", Currency: "USD"}) || full.Cost.Source != rudy.Reported {
		t.Errorf("完整用量 %s", dump(full))
	}
	zero := run("zero").Usage
	if !number(zero.InputTokens, 0) || !missing(zero.OutputTokens) || zero.Cost.Value == nil {
		t.Errorf("零與缺值 %s", dump(zero))
	}
	for _, mode := range []string{"nousage", "fail"} {
		u := run(mode).Usage
		if !missing(u.InputTokens) || !missing(u.OutputTokens) || !missing(u.TotalTokens) || u.Cost.Value != nil {
			t.Errorf("%s 用量 %s", mode, dump(u))
		}
	}
}

func dump(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestInputRequired(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	sent := w.send(t, c, request("input"))
	w.agents["worker"].await(t, sent.TaskID, claimed)
	done, err := c.Wait(testContext(t), *sent.Task)
	if !errors.Is(err, rudy.UnsupportedCapability) || done.Status != rudy.StatusAccepted {
		t.Errorf("需要輸入：%s %v%s", done.Status, err, detail(err))
	}
}

func TestCancelAndStopEvidence(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	worker := w.agents["worker"]
	ctx := testContext(t)
	sent := w.send(t, c, request("hold"))
	worker.await(t, sent.TaskID, claimed)
	mark := w.proxy.mark()

	result, err := c.Cancel(ctx, *sent.Task)
	if err != nil || result.Status != rudy.StatusCancelled || result.Task == nil {
		t.Fatalf("Cancel：%s %v%s", result.Status, err, detail(err))
	}
	record := *result.Task
	if record.Stop.CancelAccepted == nil || !*record.Stop.CancelAccepted || record.Stop.ProcessStopped != nil || record.Stop.ResourcesReleased != nil {
		t.Errorf("取消後證據 %s", dump(record.Stop))
	}
	notice := *worker.await(t, sent.TaskID, cancelled).cancel

	evidence, err := c.ConfirmStop(ctx, record)
	if err != nil || evidence.ProcessStopped != nil || evidence.ResourcesReleased != nil {
		t.Errorf("回報前證據 %s %v", dump(evidence), err)
	}
	stopped := time.Now().UnixMilli()
	if err := worker.stopped(notice, stopped, 0); err != nil {
		t.Fatal(err)
	}
	evidence, err = c.ConfirmStop(ctx, record)
	if err != nil || evidence.ProcessStopped == nil || !*evidence.ProcessStopped || evidence.ResourcesReleased != nil {
		t.Errorf("只回報停止 %s %v%s", dump(evidence), err, detail(err))
	}
	if err := worker.stopped(notice, stopped, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	evidence, err = c.ConfirmStop(ctx, record)
	if err != nil || evidence.ProcessStopped == nil || !*evidence.ProcessStopped || evidence.ResourcesReleased == nil || !*evidence.ResourcesReleased {
		t.Errorf("回報釋放 %s %v%s", dump(evidence), err, detail(err))
	}
	after, err := c.CheckStatus(ctx, record)
	if err != nil || after.Status != rudy.StatusCancelled || after.Target.AgentID != worker.id {
		t.Errorf("CheckStatus：%+v %v", after, err)
	}
	if n := w.proxy.posts(mark, ":cancel"); n != 1 {
		t.Errorf("取消送出 %d 次", n)
	}
}

func TestCancelLostReply(t *testing.T) {
	w := setup(t)
	c := w.client(t, "worker")
	ctx := testContext(t)
	sent := w.send(t, c, request("hold"))
	w.agents["worker"].await(t, sent.TaskID, claimed)
	mark := w.proxy.mark()
	dropped := w.proxy.dropOnce(":cancel")
	result, err := c.Cancel(ctx, *sent.Task)
	if !dropped() {
		t.Fatalf("代理沒有丟棄回覆：%s %v", result.Status, err)
	}
	if !errors.Is(err, rudy.UnknownOutcome) || result.Status != rudy.StatusAccepted || result.Task.Stop.CancelAccepted != nil {
		t.Errorf("取消回覆遺失：%s %v%s %s", result.Status, err, detail(err), dump(result.Task.Stop))
	}
	record, err := c.CheckStatus(ctx, *result.Task)
	if err != nil || record.Status != rudy.StatusCancelled || record.Stop.ProcessStopped != nil {
		t.Errorf("查回取消結果：%s %v %s", record.Status, err, dump(record.Stop))
	}
	if n := w.proxy.posts(mark, ":cancel"); n != 1 {
		t.Errorf("取消送出 %d 次", n)
	}
}

// Gateway 管理 API 契約（openapi-v1.json 的 WorkspaceGrant.targets）寫明「單一 * 代表全部」。
// Corgi 1f1e4f76 把 * 當成字面別名，此案例保留失敗，屬上游問題，不屬 Rudy。
func TestWildcardTargets(t *testing.T) {
	w := setup(t)
	key, _ := w.issueKey("ac_ru20wild", w.main, false, "*")
	c := newClient(t, w.source("worker", w.main, key))
	ctx := testContext(t)
	directory, err := c.Discover(ctx)
	if err != nil || len(directory.Agents) == 0 {
		t.Errorf("targets 為 * 的金鑰探索到 %d 個目標，%v", len(directory.Agents), err)
	}
	if _, err := c.Resolve(ctx); err != nil {
		t.Errorf("targets 為 * 的金鑰 Resolve：%v%s", err, detail(err))
	}
}

// 以下為拒權反例。

func TestInvalidKey(t *testing.T) {
	w := setup(t)
	c := newClient(t, w.source("worker", w.main, "cgk_synthetic_invalid"))
	ctx := testContext(t)
	before, mark := w.tasks(t), w.proxy.mark()
	// Gateway 的目錄端點對無效金鑰回 403，資料面回 401，Rudy 依狀態碼分類。
	denied := func(err error) bool {
		return errors.Is(err, rudy.AuthenticationFailed) || errors.Is(err, rudy.PermissionDenied)
	}
	if err := c.CheckConnection(ctx); !denied(err) {
		t.Errorf("CheckConnection：%v%s", err, detail(err))
	} else {
		t.Logf("無效金鑰分類：%v%s", err, detail(err))
	}
	result, err := c.Send(ctx, request("ok"))
	if !denied(err) || result.Status != rudy.StatusNotSent || result.Task != nil {
		t.Errorf("Send：%s %v%s", result.Status, err, detail(err))
	}
	if w.tasks(t) != before || w.proxy.posts(mark, "message:send") != 0 {
		t.Error("無效金鑰仍送出工作")
	}
}

func TestUnauthorizedProject(t *testing.T) {
	w := setup(t)
	owner := w.client(t, "worker")
	held := w.send(t, owner, request("ok"))
	c := newClient(t, w.source("worker", w.main, w.otherKey))
	ctx := testContext(t)
	before, mark := w.tasks(t), w.proxy.mark()
	denied := func(err error) bool {
		return errors.Is(err, rudy.PermissionDenied) || errors.Is(err, rudy.AuthenticationFailed)
	}
	if err := c.CheckConnection(ctx); !denied(err) {
		t.Errorf("CheckConnection：%v%s", err, detail(err))
	} else {
		t.Logf("未授權專案分類：%v%s", err, detail(err))
	}
	result, err := c.Send(ctx, request("ok"))
	if !denied(err) || result.Status != rudy.StatusNotSent {
		t.Errorf("Send：%s %v%s", result.Status, err, detail(err))
	}
	got, err := c.Get(ctx, *held.Task)
	if err == nil || got.Text != "" || got.Data != nil {
		t.Errorf("以他案金鑰查件：%s %v", got.Status, err)
	} else {
		t.Logf("他案金鑰查件：%v%s", err, detail(err))
	}
	if w.tasks(t) != before || w.proxy.posts(mark, "message:send") != 0 {
		t.Error("未授權金鑰仍送出工作")
	}
}

func TestRevokedKey(t *testing.T) {
	w := setup(t)
	c := newClient(t, w.source("worker", w.main, w.revocable))
	ctx := testContext(t)
	sent := w.send(t, c, request("ok"))
	done, err := c.Wait(ctx, *sent.Task)
	completed(t, done, err)
	if err := w.revokeKey(); err != nil {
		t.Fatalf("受阻：撤銷金鑰失敗：%v", err)
	}
	before := w.tasks(t)
	got, err := c.Get(ctx, *done.Task)
	if !errors.Is(err, rudy.AuthenticationFailed) && !errors.Is(err, rudy.PermissionDenied) || got.Data != nil || got.Text != "" {
		t.Errorf("撤銷後查件：%s %v%s", got.Status, err, detail(err))
	}
	if got.Status != rudy.StatusCompleted {
		t.Errorf("撤銷後應保留紀錄已確認的狀態，得到 %s", got.Status)
	}
	refused, err := c.Send(ctx, request("ok"))
	if err == nil || refused.Status != rudy.StatusNotSent || w.tasks(t) != before {
		t.Errorf("撤銷後送件：%s %v", refused.Status, err)
	}
}

func TestUnpublishedAlias(t *testing.T) {
	w := setup(t)
	for _, alias := range []string{"draft", "no-such-alias"} {
		c := w.client(t, alias)
		ctx := testContext(t)
		before, mark := w.tasks(t), w.proxy.mark()
		_, err := c.Resolve(ctx)
		t.Logf("%s：Resolve %v%s", alias, err, detail(err))
		result, sendErr := c.Send(ctx, request("ok"))
		if err == nil || sendErr == nil || result.Status != rudy.StatusNotSent || result.Task != nil {
			t.Errorf("%s：%v / %s %v", alias, err, result.Status, sendErr)
		}
		if w.tasks(t) != before || w.proxy.posts(mark, "message:send") != 0 {
			t.Errorf("%s 仍送出工作", alias)
		}
	}
}

func TestBusinessContract(t *testing.T) {
	w := setup(t)
	c := w.client(t, "contract")
	ctx := testContext(t)
	good := request("ok")
	good.Input.JSON = json.RawMessage(`{"mode":"ok","ticket":"T-1"}`)
	for name, mutate := range map[string]func(*rudy.Request){
		"缺欄位":  func(r *rudy.Request) { r.Input.JSON = json.RawMessage(`{"mode":"ok"}`) },
		"多欄位":  func(r *rudy.Request) { r.Input.JSON = json.RawMessage(`{"mode":"ok","ticket":"T-1","x":1}`) },
		"純文字":  func(r *rudy.Request) { r.Input = rudy.Input{Text: "合成文字"} },
		"多個片段": func(r *rudy.Request) { r.Instruction = "合成指示" },
	} {
		req := good
		req.MessageID += "-" + name
		mutate(&req)
		before, mark := w.tasks(t), w.proxy.mark()
		result, err := c.Send(ctx, req)
		var e *rudy.Error
		if !errors.Is(err, rudy.InvalidRequest) || !errors.As(err, &e) || e.SourceCode != corgi.CodeInputMismatch || result.Status != rudy.StatusNotSent {
			t.Errorf("%s：%s %v%s", name, result.Status, err, detail(err))
		}
		if w.tasks(t) != before || w.proxy.posts(mark, "message:send") != 0 {
			t.Errorf("%s 仍送出工作", name)
		}
	}
	sent := w.send(t, c, good)
	done, err := c.Wait(ctx, *sent.Task)
	completed(t, done, err)
	verified(t, done)
}
