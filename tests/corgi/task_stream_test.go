// RU-15：Stream 與 Subscribe 的事件、結束後查件、中斷恢復與回呼（A12）。
package corgi_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	a2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

// trace 依序記下回呼。
type trace struct {
	order   []string
	records []rudy.TaskRecord
	events  []rudy.Event
}

func (tr *trace) options() rudy.RunOptions {
	return rudy.RunOptions{
		OnTask: func(_ context.Context, r rudy.TaskRecord) error {
			tr.order, tr.records = append(tr.order, "task"), append(tr.records, r)
			return nil
		},
		OnEvent: tr.event,
	}
}

func (tr *trace) event(_ context.Context, e rudy.Event) error {
	tr.order, tr.events = append(tr.order, "event"), append(tr.events, e)
	return nil
}

func TestStream(t *testing.T) {
	t.Parallel()
	r := dataReply(output)
	one := int64(3)
	r.Usage = usageOf(&one, &one, "0.5", "USD")
	g := newRig(t, r)
	creds := &counter{}
	source := g.source
	source.Runtime.Credentials = creds
	var raw []string
	g.editStream(func(events []string) []byte {
		// 事件原文跨多行 data。
		events[0] = strings.Replace(events[0], ",", ",\n", 1)
		raw = events
		return joinEvents(events...)
	})
	tr := &trace{}
	res, err := newClient(t, source).Stream(t.Context(), req("s"), tr.options())
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, res, rudy.StatusCompleted)
	wantReceipt(t, res, rudy.Verified, "")
	if len(tr.order) != 5 || tr.order[0] != "task" || len(tr.records) != 1 {
		t.Fatalf("回呼順序 %v", tr.order)
	}
	first := tr.records[0]
	if first.TaskID != "task-1" || first.MessageID != "msg-s" || first.RequestID != "req-s" || first.SourceID != source.ID ||
		first.Status != rudy.StatusAccepted || first.Target.Alias != alias || first.Target.Kind != rudy.SourceCorgi {
		t.Errorf("OnTask 紀錄 %+v", first)
	}
	var kinds []rudy.EventKind
	var names []string
	for i, e := range tr.events {
		kinds, names = append(kinds, e.Kind), append(names, e.ProtocolEvent)
		if string(e.Raw) != raw[i] || e.TaskID != "task-1" || e.RequestID != "req-s" {
			t.Errorf("事件 %d：%+v\n%s", i, e, e.Raw)
		}
	}
	if !slices.Equal(kinds, []rudy.EventKind{rudy.EventTaskStatus, rudy.EventTaskStatus, rudy.EventArtifact, rudy.EventTaskStatus}) ||
		!slices.Equal(names, []string{"task", "statusUpdate", "artifactUpdate", "statusUpdate"}) ||
		tr.events[3].Status != rudy.StatusCompleted {
		t.Errorf("事件 %v %v", kinds, names)
	}
	// 回傳內容與查件相同。
	got, err := newClient(t, source).Get(t.Context(), *res.Task)
	if err != nil || !reflect.DeepEqual(got, res) {
		t.Errorf("Stream 與 Get 不同：%+v\n%+v", res, got)
	}
	if string(res.RawOutput) != output || len(res.Receipt) == 0 || res.Usage.InputTokens.Value == nil {
		t.Errorf("%+v", res)
	}
	stream, query := g.sentTokens(rudytest.Stream), g.sentTokens(rudytest.Get)
	if len(stream) != 1 || len(query) != 2 || stream[0] == query[0] {
		t.Errorf("結束後的查件須重新取得憑證：%v %v", stream, query)
	}
}

// 結束後查件一次，以其結果回傳；查件失敗時保留串流得知的狀態。
func TestStreamEndStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		state  string
		status rudy.Status
	}{
		{completed, rudy.StatusCompleted},
		{"TASK_STATE_FAILED", rudy.StatusFailed},
		{"TASK_STATE_CANCELED", rudy.StatusCancelled},
		{"TASK_STATE_REJECTED", rudy.StatusRejected},
	} {
		for _, broken := range []bool{false, true} {
			t.Run(tc.state+map[bool]string{true: "/查件失敗"}[broken], func(t *testing.T) {
				t.Parallel()
				g := newRig(t, stateReply(tc.state, 0))
				if broken {
					g.Fail(rudytest.Get, rudytest.Forbidden())
				}
				res, err := g.client().Stream(t.Context(), req("e"), rudy.RunOptions{})
				if broken {
					want(t, err, rudy.PermissionDenied)
					wantReceipt(t, res, rudy.Unverified, "")
				} else if err != nil {
					t.Fatal(err)
				}
				wantStatus(t, res, tc.status)
				if unknown(err) || res.TaskID != "task-1" || res.Task == nil || g.Count(rudytest.Get) != 1 {
					t.Errorf("%+v, %v", res, err)
				}
			})
		}
	}
}

// 停在需要輸入、或串流未完整結束時不查件。
func TestStreamWithoutQuery(t *testing.T) {
	t.Parallel()
	immediate := `{"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":"hi"}]}}`
	for _, tc := range []struct {
		name   string
		reply  reply
		setup  func(*rig)
		status rudy.Status
		kind   rudy.ErrorKind
		lost   bool // 尚無任務識別碼。
		events int
	}{
		{"需要輸入", stateReply("TASK_STATE_INPUT_REQUIRED", 0), nil, rudy.StatusAccepted, rudy.UnsupportedCapability, false, -1},
		{"需要授權", stateReply("TASK_STATE_AUTH_REQUIRED", 0), nil, rudy.StatusAccepted, rudy.UnsupportedCapability, false, -1},
		{"首筆前中斷", dataReply(output), func(g *rig) { g.Fail(rudytest.Stream, rudytest.Interrupt(0)) },
			rudy.StatusUnknown, rudy.Unavailable, true, 0},
		{"任務事件後中斷", dataReply(output), func(g *rig) { g.Fail(rudytest.Stream, rudytest.Interrupt(1)) },
			rudy.StatusAccepted, rudy.Unavailable, false, 1},
		{"末筆沒有空行", dataReply(output), func(g *rig) {
			g.editStream(func(e []string) []byte { return []byte(strings.TrimRight(string(joinEvents(e...)), "\n") + "\n") })
		}, rudy.StatusAccepted, rudy.Unavailable, false, 3},
		{"立即訊息", dataReply(output), func(g *rig) {
			g.editStream(func([]string) []byte { return joinEvents(immediate) })
		}, rudy.StatusUnknown, rudy.InvalidResponse, true, -1},
		{"事件不是 JSON", dataReply(output), func(g *rig) {
			g.editStream(func(e []string) []byte { return joinEvents(e[0], "{") })
		}, rudy.StatusAccepted, rudy.InvalidResponse, false, 1},
		{"其他任務的事件", dataReply(output), func(g *rig) {
			g.editStream(func(e []string) []byte { return joinEvents(e[0], strings.ReplaceAll(e[3], "task-1", "task-2")) })
		}, rudy.StatusAccepted, rudy.InvalidResponse, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t, tc.reply)
			if tc.setup != nil {
				tc.setup(g)
			}
			tr := &trace{}
			res, err := g.client().Stream(t.Context(), req("n"), tr.options())
			want(t, err, tc.kind)
			wantStatus(t, res, tc.status)
			if unknown(err) != tc.lost || (res.TaskID == "") != tc.lost || res.Task == nil || res.Task.MessageID != "msg-n" {
				t.Errorf("%+v, %v", res, err)
			}
			if tc.events >= 0 && len(tr.events) != tc.events {
				t.Errorf("事件 %d，應為 %d", len(tr.events), tc.events)
			}
			if g.Count(rudytest.Get) != 0 || len(g.sentTokens(rudytest.Stream)) != 1 || g.Count(rudytest.Cancel) != 0 {
				t.Error("多餘的查件、重送或取消")
			}
		})
	}
}

// 中斷後以任務紀錄接續，不重送。
func TestStreamResume(t *testing.T) {
	t.Parallel()
	g := newRig(t, stateReply(completed, 1))
	g.Fail(rudytest.Stream, rudytest.Interrupt(1))
	res, err := g.client().Stream(t.Context(), req("r"), rudy.RunOptions{})
	want(t, err, rudy.Unavailable)
	g.Pause()
	tr := &trace{}
	out, err := g.client().Subscribe(t.Context(), *res.Task, tr.event)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, out, rudy.StatusCompleted)
	wantReceipt(t, out, rudy.Verified, "")
	if len(tr.events) == 0 || string(out.Data) != output || out.Task.MessageID != "msg-r" || tr.events[0].RequestID != "req-r" ||
		g.Count(rudytest.Stream) != 1 || g.Count(rudytest.Get) != 1 || g.Count(rudytest.Card) != 1 {
		t.Errorf("%+v", out)
	}
}

func TestStreamRejectedBeforeSending(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		setup    func(*rig)
		deadline time.Time
		kind     rudy.ErrorKind
	}{
		{"名片未宣告串流", func(g *rig) {
			g.editCard(func(c *a2a.AgentCard) { c.Capabilities.Streaming = false })
		}, time.Time{}, rudy.UnsupportedCapability},
		{"遠端期限", func(*rig) {}, time.Now().Add(time.Hour), rudy.UnsupportedCapability},
		{"別名暫停", func(g *rig) { g.Pause() }, time.Time{}, rudy.Unavailable},
	} {
		g := newRig(t)
		tc.setup(g)
		tr := &trace{}
		opts := tr.options()
		opts.RemoteDeadline = tc.deadline
		res, err := g.client().Stream(t.Context(), req("x"), opts)
		want(t, err, tc.kind)
		if res.Status != rudy.StatusNotSent || res.Task != nil || len(tr.order) != 0 || g.Count(rudytest.Stream) != 0 {
			t.Errorf("%s：%+v", tc.name, res)
		}
	}
	g := newRig(t)
	bad := req("x")
	bad.Metadata = map[string]json.RawMessage{"k": []byte("1")}
	res, err := g.client().Stream(t.Context(), bad, rudy.RunOptions{})
	want(t, err, rudy.UnsupportedCapability)
	if res.Status != rudy.StatusNotSent || len(g.Requests()) != 0 {
		t.Errorf("%+v", res)
	}
}

func TestStreamOpenFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		fault  rudytest.Fault
		status rudy.Status
		kind   rudy.ErrorKind
	}{
		{rudytest.Forbidden(), rudy.StatusRejected, rudy.PermissionDenied},
		{rudytest.Unavailable(), rudy.StatusUnknown, rudy.Unavailable},
		{rudytest.Disconnect(), rudy.StatusUnknown, rudy.Unavailable},
		{rudytest.Malformed(), rudy.StatusUnknown, rudy.InvalidResponse},
	} {
		g := newRig(t)
		g.Fail(rudytest.Stream, tc.fault)
		res, err := g.client().Stream(t.Context(), req("x"), rudy.RunOptions{})
		want(t, err, tc.kind)
		wantStatus(t, res, tc.status)
		if unknown(err) != (tc.status == rudy.StatusUnknown) || g.Count(rudytest.Stream) != 1 || g.Count(rudytest.Get) != 0 {
			t.Errorf("%v", err)
		}
	}
}

func TestStreamIdleAndCancel(t *testing.T) {
	t.Parallel()
	hang := func(g *rig, then func()) {
		g.set(rudytest.Stream, func(c *call) {
			_, _, body, _ := c.forward()
			c.w.Header().Set("Content-Type", "text/event-stream")
			c.w.Write(joinEvents(splitEvents(body)[0]))
			then()
			c.hang()
		})
	}
	for _, tc := range []struct {
		name string
		kind error
	}{{"閒置", rudy.Timeout}, {"取消", context.Canceled}} {
		g := newRig(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		source := g.source
		hang(g, func() {
			if tc.name == "取消" {
				time.AfterFunc(100*time.Millisecond, cancel)
			}
		})
		if tc.name == "閒置" {
			source.Timeouts.StreamIdle = 300 * time.Millisecond
		}
		res, err := newClient(t, source).Stream(ctx, req("x"), rudy.RunOptions{})
		if !errors.Is(err, tc.kind) || unknown(err) {
			t.Errorf("%s：%v", tc.name, err)
		}
		wantStatus(t, res, rudy.StatusAccepted)
		if res.TaskID != "task-1" || g.Count(rudytest.Get) != 0 || g.Count(rudytest.Cancel) != 0 {
			t.Errorf("%s：%+v", tc.name, res)
		}
	}
}

func TestStreamCallbackError(t *testing.T) {
	t.Parallel()
	stop := errors.New("callback")
	for _, where := range []string{"task", "event"} {
		g := newRig(t)
		events := 0
		opts := rudy.RunOptions{
			OnTask: func(context.Context, rudy.TaskRecord) error {
				if where == "task" {
					return stop
				}
				return nil
			},
			OnEvent: func(context.Context, rudy.Event) error { events++; return stop },
		}
		res, err := g.client().Stream(t.Context(), req("x"), opts)
		if !errors.Is(err, stop) || res.TaskID != "task-1" || res.Task == nil {
			t.Errorf("%s：%+v, %v", where, res, err)
		}
		if events != map[string]int{"task": 0, "event": 1}[where] || g.Count(rudytest.Get) != 0 || g.Count(rudytest.Cancel) != 0 {
			t.Errorf("%s：事件 %d", where, events)
		}
	}
}

// 重新訂閱是唯讀操作：開啟可重試，收到標頭後不重試。
func TestSubscribeRetries(t *testing.T) {
	t.Parallel()
	subscribe := func(c *corgi.Client, r rudy.TaskRecord) (rudy.Result, error) {
		return c.Subscribe(context.Background(), r, nil)
	}
	g := newRig(t, stateReply(completed, 3), stateReply(completed, 3))
	first, second := g.send("1"), g.send("2")
	g.Fail(rudytest.Subscribe, rudytest.Unavailable(), rudytest.Disconnect())
	res, err := subscribe(g.client(), first)
	if err != nil || g.Count(rudytest.Subscribe) != 3 {
		t.Fatalf("%v（%d 次）", err, g.Count(rudytest.Subscribe))
	}
	wantStatus(t, res, rudy.StatusCompleted)
	g.Fail(rudytest.Subscribe, rudytest.Interrupt(1))
	res, err = subscribe(g.client(), second)
	want(t, err, rudy.Unavailable)
	wantStatus(t, res, rudy.StatusAccepted)
	if unknown(err) || g.Count(rudytest.Subscribe) != 4 || g.Count(rudytest.Get) != 1 {
		t.Errorf("%v", err)
	}
	// 已結束的任務無法訂閱，保留紀錄。
	done := first
	done.Status = rudy.StatusCompleted
	res, err = subscribe(g.client(), done)
	wantCode(t, err, rudy.UnsupportedCapability, "UNSUPPORTED_OPERATION")
	wantStatus(t, res, rudy.StatusCompleted)
}
