// RU-15：任務操作的觀測與去敏（A18）。
package corgi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

func TestTaskObservation(t *testing.T) {
	t.Parallel()
	one := int64(5)
	replies := make([]reply, 3)
	for i := range replies {
		replies[i] = stateReply(completed, 1)
		replies[i].Usage = usageOf(&one, &one, "1.5", "USD")
	}
	g := newRig(t, replies...)
	rec := &recorder{}
	g.source.Runtime.Observer = rec
	c := g.client()
	ctx := t.Context()
	last := func(name, requestID, taskID string, res rudy.Result) {
		t.Helper()
		if len(rec.got) == 0 {
			t.Fatalf("%s：沒有觀測", name)
		}
		o := rec.got[len(rec.got)-1]
		if o.Operation != name || o.RequestID != requestID || o.TaskID != taskID || o.Status != res.Status ||
			o.Verification != res.Verification.Status || !reflect.DeepEqual(o.Usage.InputTokens, res.Usage.InputTokens) ||
			!reflect.DeepEqual(o.Usage.Cost, res.Usage.Cost) || o.Failed || o.Kind != rudy.SourceCorgi || o.SourceID != g.source.ID {
			t.Errorf("%s：%+v", name, o)
		}
	}
	count := 0
	once := func() {
		t.Helper()
		count++
		if len(rec.got) != count {
			t.Fatalf("觀測 %d 筆，應為 %d：%+v", len(rec.got), count, rec.got)
		}
	}
	res, err := c.Send(ctx, req("1"))
	if err != nil {
		t.Fatal(err)
	}
	once()
	last("send", "req-1", "task-1", res)
	record := *res.Task

	res, _ = c.Wait(ctx, record)
	once()
	last("wait", "req-1", "task-1", res)
	res, _ = c.Get(ctx, record)
	once()
	last("get", "req-1", "task-1", res)
	res, _ = c.Recover(ctx, record)
	once()
	last("recover", "req-1", "task-1", res)

	plain := func(name string, status rudy.Status) {
		t.Helper()
		once()
		o := rec.got[len(rec.got)-1]
		if o.Operation != name || o.Status != status || o.Verification != "" || o.TaskID == "" || o.RequestID == "" ||
			o.Usage.InputTokens.Value != nil || o.Usage.Cost.Value != nil {
			t.Errorf("%s：%+v", name, o)
		}
	}
	if _, err := c.CheckStatus(ctx, record); err != nil {
		t.Fatal(err)
	}
	plain("check_status", rudy.StatusCompleted)
	if _, err := c.ConfirmStop(ctx, record); err != nil {
		t.Fatal(err)
	}
	plain("confirm_stop", rudy.StatusCompleted)

	res, err = c.Stream(ctx, req("2"), rudy.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	once()
	last("stream", "req-2", "task-2", res)

	res, err = c.Send(ctx, req("3"))
	if err != nil {
		t.Fatal(err)
	}
	once()
	record = *res.Task
	res, err = c.Subscribe(ctx, record, nil)
	if err != nil {
		t.Fatal(err)
	}
	once()
	last("subscribe", "req-3", "task-3", res)
}

func TestTaskObservationCancelAndRejects(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 9))
	record := g.send("c")
	rec := &recorder{}
	g.source.Runtime.Observer = rec
	res, err := g.client().Cancel(t.Context(), record)
	if err != nil || len(rec.got) != 1 || rec.got[0].Operation != "cancel" || rec.got[0].Status != res.Status || rec.got[0].Retries != 0 {
		t.Errorf("%+v", rec.got)
	}
	// 本機核對失敗同樣觀測。
	other := record
	other.SourceID = "other"
	g.client().Get(t.Context(), other)
	bad := req("x")
	bad.MessageID = ""
	g.client().Send(t.Context(), bad)
	if len(rec.got) != 3 || rec.got[1].Operation != "get" || rec.got[1].ErrorKind != rudy.InvalidRequest || !rec.got[1].Failed ||
		rec.got[2].Operation != "send" || rec.got[2].Status != rudy.StatusNotSent {
		t.Errorf("%+v", rec.got)
	}
}

func TestTaskRedaction(t *testing.T) {
	t.Parallel()
	const input, echoed = "合成輸入-丙案", "合成成果-丁案"
	g := newRig(t, dataReply(`"`+echoed+`"`))
	rec := &recorder{}
	g.source.Runtime.Observer = rec
	leak := func(c *call) {
		c.send(500, "application/problem+json", `{"title":"`+secretEcho+`","detail":"`+secretEcho+`"}`)
	}
	r := req("x")
	r.Instruction = input
	c := newClient(t, noRetry(g.source))
	var errs []error
	ctx := context.Background()
	for _, op := range []rudytest.Operation{rudytest.Send, rudytest.Stream} {
		g.set(op, leak)
	}
	res, err := c.Send(ctx, r)
	errs = append(errs, err)
	_, err = c.Stream(ctx, r, rudy.RunOptions{})
	errs = append(errs, err)
	record := *res.Task
	record.TaskID = "task-1"
	for _, op := range []rudytest.Operation{rudytest.Get, rudytest.Cancel, rudytest.Lookup, rudytest.Subscribe} {
		g.set(op, leak)
	}
	for _, o := range recordOps {
		_, err := o.run(ctx, c, record)
		errs = append(errs, err)
	}
	lost := record
	lost.TaskID = ""
	_, err = c.Recover(ctx, lost)
	errs = append(errs, err)
	observed, _ := json.Marshal(rec.got)
	text := string(observed)
	for _, err := range errs {
		if err == nil {
			t.Error("應回錯誤")
			continue
		}
		text += fmt.Sprintf("\n%v %+v", err, details(t, err))
	}
	for _, secret := range []string{secretEcho, input, echoed, upstreamKey, g.target, "127.0.0.1"} {
		if strings.Contains(text, secret) {
			t.Errorf("洩漏 %q", secret)
		}
	}
}
