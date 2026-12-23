package rudytest_test

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/rudytest"
)

const (
	completed = "TASK_STATE_COMPLETED"
	working   = "TASK_STATE_WORKING"
	submitted = "TASK_STATE_SUBMITTED"
	failed    = "TASK_STATE_FAILED"
	canceled  = "TASK_STATE_CANCELED"
)

var bindings = []rudy.Protocol{rudy.A2AHTTPJSON, rudy.A2AJSONRPC}

func eachAgent(t *testing.T, fn func(t *testing.T, p rudy.Protocol)) {
	for _, p := range bindings {
		t.Run(string(p), func(t *testing.T) {
			t.Parallel()
			fn(t, p)
		})
	}
}

func agentClient(t *testing.T, src rudy.Source) *agent.Client {
	t.Helper()
	client, err := agent.New(src)
	if err != nil {
		t.Fatalf("agent.New：%v", err)
	}
	return client
}

var sequence struct {
	sync.Mutex
	n int
}

func job() rudy.Request {
	sequence.Lock()
	defer sequence.Unlock()
	sequence.n++
	id := strconv.Itoa(sequence.n)
	return rudy.Request{RequestID: "req-" + id, MessageID: "msg-" + id, Input: rudy.Input{Text: "合成工作"}}
}

// a2aWire 直接送出 A2A 1.0 請求，避開用戶端的狀態對應與重試。
type a2aWire struct {
	t   testing.TB
	src rudy.Source
}

func (w a2aWire) rpc() bool { return w.src.Protocol == rudy.A2AJSONRPC }

func (w a2aWire) target(operation, id string) (method, target, body string) {
	base := strings.TrimRight(w.src.Endpoint, "/")
	message := map[string]any{"message": map[string]any{"messageId": id, "role": "ROLE_USER", "parts": []any{map[string]any{"text": "合成"}}}}
	if w.rpc() {
		name := map[string]string{"send": "SendMessage", "stream": "SendStreamingMessage", "get": "GetTask", "cancel": "CancelTask", "subscribe": "SubscribeToTask"}[operation]
		var params any = map[string]any{"id": id}
		if operation == "send" || operation == "stream" {
			params = message
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": name, "params": params})
		return "POST", w.src.Endpoint, string(raw)
	}
	raw, _ := json.Marshal(message)
	switch operation {
	case "send", "stream":
		return "POST", base + "/message:" + operation, string(raw)
	case "get":
		return "GET", base + "/tasks/" + id, ""
	}
	return "POST", base + "/tasks/" + id + ":" + operation, "{}"
}

func (w a2aWire) headers() []string {
	media := "application/a2a+json"
	if w.rpc() {
		media = "application/json"
	}
	return []string{"A2A-Version", "1.0", "Content-Type", media}
}

func (w a2aWire) call(operation, id string) response {
	w.t.Helper()
	method, target, body := w.target(operation, id)
	return do(w.t, w.src, method, target, body, w.headers()...)
}

func (w a2aWire) stream(operation, id string) sse {
	w.t.Helper()
	method, target, body := w.target(operation, id)
	return stream(w.t, w.src, method, target, body, w.headers()...)
}

// result 解開 JSON-RPC 外層。
func (w a2aWire) result(raw []byte) map[string]any {
	w.t.Helper()
	value := object(w.t, raw)
	if !w.rpc() {
		return value
	}
	out, _ := value["result"].(map[string]any)
	if out == nil {
		w.t.Fatalf("JSON-RPC 沒有 result：%s", raw)
	}
	return out
}

func (w a2aWire) state(id string) string {
	w.t.Helper()
	res := w.call("get", id)
	if res.status != 200 || res.err != nil {
		w.t.Fatalf("查件 %s = %d %s %v", id, res.status, res.body, res.err)
	}
	return str(w.result(res.body), "status", "state")
}

func (w a2aWire) states(id string, n int) []string {
	w.t.Helper()
	var out []string
	for range n {
		out = append(out, w.state(id))
	}
	return out
}

// shape 摘要事件序列，例如 task、status:…、artifact。
func (w a2aWire) shape(events []string) []string {
	w.t.Helper()
	var out []string
	for _, e := range events {
		value := w.result([]byte(e))
		switch {
		case value["task"] != nil:
			out = append(out, "task")
		case value["statusUpdate"] != nil:
			out = append(out, str(value, "statusUpdate", "status", "state"))
		case value["artifactUpdate"] != nil:
			out = append(out, "artifact")
		default:
			out = append(out, "?"+e)
		}
	}
	return out
}

func (w a2aWire) wantError(res response, code int, reason string) {
	w.t.Helper()
	if res.err != nil {
		w.t.Fatal(res.err)
	}
	if w.rpc() {
		if got, _ := dig(object(w.t, res.body), "error", "code").(json.Number); got.String() != strconv.Itoa(code) {
			w.t.Errorf("JSON-RPC 錯誤 = %d %s，要求 %d", res.status, res.body, code)
		}
		return
	}
	if res.status/100 != 4 || !strings.Contains(reasons(w.t, res.body), reason) {
		w.t.Errorf("錯誤 = %d %s，要求 %s", res.status, res.body, reason)
	}
	if reason == "TASK_NOT_FOUND" && res.status != 404 {
		w.t.Errorf("找不到任務 = %d", res.status)
	}
}

// wantSubscribeError 核對訂閱在送出事件前失敗。code 為 0 時只要求是協定錯誤。
func (w a2aWire) wantSubscribeError(id string, status, code int, reason string) {
	w.t.Helper()
	_, target, body := w.target("subscribe", id)
	earlyFailure(w.t, w.src, target, body, w.headers(), func(accept string, res response, event bool) {
		w.t.Helper()
		value := object(w.t, res.body)
		if w.rpc() {
			got, _ := dig(value, "error", "code").(json.Number)
			if res.status != 200 || code != 0 && got.String() != strconv.Itoa(code) || !strings.HasPrefix(got.String(), "-") {
				w.t.Errorf("訂閱 %s Accept %q = %d %s，要求 %d", id, accept, res.status, res.body, code)
			}
			return
		}
		if !event && (res.status/100 != 4 || status != 0 && res.status != status) {
			w.t.Errorf("訂閱 %s Accept %q 狀態 = %d", id, accept, res.status)
		}
		if got := reasons(w.t, res.body); got == "" || !strings.Contains(got, reason) {
			w.t.Errorf("訂閱 %s Accept %q = %s，要求 %s", id, accept, res.body, reason)
		}
	})
}

func TestAgentCard(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		src, signed := a.Source(), a.SignedSource()
		if err := signed.Validate(); err != nil {
			t.Fatal(err)
		}
		if src.CardTrust.SigningKeyRef != "" || signed.CardTrust.SigningKeyRef == "" || signed.ID != src.ID || signed.Endpoint != src.Endpoint || signed.Protocol != p {
			t.Errorf("SignedSource = %+v", signed.CardTrust)
		}
		card := func() map[string]any {
			t.Helper()
			res := do(t, src, "GET", agentProbe(src), "")
			if res.status != 200 {
				t.Fatalf("名片 = %d %v", res.status, res.err)
			}
			return object(t, res.body)
		}
		current := card()
		interfaces, _ := current["supportedInterfaces"].([]any)
		binding := "HTTP+JSON"
		if p == rudy.A2AJSONRPC {
			binding = "JSONRPC"
		}
		if len(interfaces) != 1 || str(interfaces[0], "protocolBinding") != binding || str(interfaces[0], "protocolVersion") != "1.0" || str(interfaces[0], "url") != src.Endpoint {
			t.Errorf("名片介面 = %v", interfaces)
		}
		if dig(current, "capabilities", "streaming") != true || dig(current, "signatures", 0) == nil {
			t.Errorf("預設名片須已簽章並宣告串流：%v", current)
		}

		verify := agentClient(t, signed)
		trust := agentClient(t, src)
		got, err := verify.Discover(testCtx(t))
		if err != nil || !got.Trust.Signed || !got.Streaming || got.Protocol != p {
			t.Fatalf("Discover = %+v %v", got, err)
		}
		if plain, err := trust.Discover(testCtx(t)); err != nil || plain.Trust.Signed {
			t.Errorf("未要求簽章的 Discover = %+v %v", plain.Trust, err)
		}

		for name, state := range map[string]rudytest.CardState{"unsigned": rudytest.CardUnsigned, "tampered": rudytest.CardTampered} {
			a.SetCard(state)
			_, err := verify.Discover(testCtx(t))
			t.Run(name, func(t *testing.T) { wantKind(t, err, rudy.VerificationFailed) })
			if signature := dig(card(), "signatures", 0); (signature == nil) != (state == rudytest.CardUnsigned) {
				t.Errorf("%s 名片的簽章 = %v", name, signature)
			}
			r, err := agentClient(t, signed).Send(testCtx(t), job())
			if err == nil || r.Status == rudy.StatusCompleted {
				t.Errorf("%s 名片仍送件：%q %v", name, r.Status, err)
			}
		}
		if len(a.TaskIDs()) != 0 || a.Count(rudytest.Send) != 0 {
			t.Errorf("名片未通過仍送件：%v", a.TaskIDs())
		}
		a.SetCard(rudytest.CardSigned)
		if got, err := verify.Discover(testCtx(t)); err != nil || !got.Trust.Signed {
			t.Errorf("恢復簽章後 = %v", err)
		}
	})
}

func TestAgentSend(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		c := agentClient(t, a.SignedSource())
		req := job()
		for i, r := range []rudy.Request{req, job(), req} {
			got, err := c.Send(testCtx(t), r)
			id := "task-" + strconv.Itoa(i+1)
			if err != nil || got.Status != rudy.StatusCompleted || got.Text != "ok" || got.TaskID != id || got.Task == nil {
				t.Fatalf("第 %d 次送件 = %q %q %q %v", i+1, got.Status, got.Text, got.TaskID, err)
			}
		}
		if ids := a.TaskIDs(); !slices.Equal(ids, []string{"task-1", "task-2", "task-3"}) {
			t.Errorf("TaskIDs = %v（重送相同訊息須建立新任務）", ids)
		}
		a.TaskIDs()[0] = "changed"
		if a.TaskIDs()[0] != "task-1" {
			t.Error("TaskIDs 回傳的不是副本")
		}
		if a.Count(rudytest.Send) != 3 {
			t.Errorf("Count = %d", a.Count(rudytest.Send))
		}

		a.Reply(rudytest.TaskReply{Working: 2, Text: "成果", Data: json.RawMessage(`{"n":1}`)})
		sent, err := c.Send(testCtx(t), job())
		if err != nil || sent.Status != rudy.StatusAccepted || sent.Text != "" || sent.TaskID != "task-4" {
			t.Fatalf("執行中送件 = %q %q %v", sent.Status, sent.Text, err)
		}
		record := *sent.Task
		for i, want := range []rudy.Status{rudy.StatusAccepted, rudy.StatusAccepted, rudy.StatusCompleted, rudy.StatusCompleted} {
			got, err := c.Get(testCtx(t), record)
			if err != nil || got.Status != want {
				t.Fatalf("第 %d 次查件 = %q %v，要求 %q", i+1, got.Status, err, want)
			}
			if want == rudy.StatusCompleted && (got.Text != "成果" || string(got.Data) != `{"n":1}`) {
				t.Errorf("成果 = %q %s", got.Text, got.Data)
			}
		}

		before := a.Count(rudytest.Get)
		a.Reply(rudytest.TaskReply{Working: 2, Text: "waited"})
		sent, err = c.Send(testCtx(t), job())
		if err != nil {
			t.Fatal(err)
		}
		if got, err := c.Wait(testCtx(t), *sent.Task); err != nil || got.Status != rudy.StatusCompleted || got.Text != "waited" || a.Count(rudytest.Get)-before != 3 {
			t.Errorf("Wait = %q %q %v，查件 %d 次", got.Status, got.Text, err, a.Count(rudytest.Get)-before)
		}
		if got, err := c.Send(testCtx(t), job()); err != nil || got.Status != rudy.StatusCompleted || got.Text != "ok" {
			t.Errorf("Reply 用完後 = %q %q %v", got.Status, got.Text, err)
		}
	})
}

func TestAgentFinalStates(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		for state, want := range map[string]rudy.Status{
			failed: rudy.StatusFailed, "TASK_STATE_REJECTED": rudy.StatusRejected,
			canceled: rudy.StatusCancelled, "TASK_STATE_INPUT_REQUIRED": rudy.StatusAccepted,
		} {
			a := rudytest.NewAgent(t, p)
			w := a2aWire{t, a.Source()}
			c := agentClient(t, a.Source())
			a.Reply(rudytest.TaskReply{State: state, Working: 1})
			sent, err := c.Send(testCtx(t), job())
			if err != nil || sent.Status != rudy.StatusAccepted {
				t.Fatalf("%s 送件 = %q %v", state, sent.Status, err)
			}
			if got := w.states("task-1", 2); !slices.Equal(got, []string{working, state}) {
				t.Errorf("狀態 = %v，要求 working → %s", got, state)
			}
			if got, _ := c.Get(testCtx(t), *sent.Task); got.Status != want {
				t.Errorf("%s 對應 %q，要求 %q", state, got.Status, want)
			}
		}
	})
}

func TestAgentMessage(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		c := agentClient(t, a.Source())
		reply := rudytest.TaskReply{Message: "直接回覆", Working: 3, State: failed, Text: "忽略", Data: json.RawMessage(`{"x":1}`)}
		a.Reply(reply, reply, reply)
		got, err := c.Send(testCtx(t), job())
		if err != nil || got.Status != rudy.StatusCompleted || got.Text != "直接回覆" || got.Task != nil || got.TaskID != "" || got.Data != nil {
			t.Errorf("訊息回覆 = %q %q %q %v", got.Status, got.Text, got.Data, err)
		}
		streamed, err := c.Stream(testCtx(t), job(), rudy.RunOptions{})
		if err != nil || streamed.Status != rudy.StatusCompleted || streamed.Text != "直接回覆" || streamed.Task != nil {
			t.Errorf("串流訊息回覆 = %q %q %v", streamed.Status, streamed.Text, err)
		}
		w := a2aWire{t, a.Source()}
		if res := w.call("send", "raw-message"); w.result(res.body)["message"] == nil || w.result(res.body)["task"] != nil {
			t.Errorf("線上回覆 = %s", res.body)
		}
		if len(a.TaskIDs()) != 0 {
			t.Errorf("訊息回覆不建立任務：%v", a.TaskIDs())
		}
		if got, err := c.Send(testCtx(t), job()); err != nil || got.TaskID != "task-1" {
			t.Errorf("之後的送件 = %q %v", got.TaskID, err)
		}
	})
}

// Data 原樣送出：空白、鍵序與數字寫法都不改。
func TestAgentDataVerbatim(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		const data = `{"b": 1, "big":12345678901234567890, "a": [1.50], "h": "<&>"}`
		a := rudytest.NewAgent(t, p)
		w := a2aWire{t, a.Source()}
		a.Reply(rudytest.TaskReply{Data: json.RawMessage(data)}, rudytest.TaskReply{Data: json.RawMessage(data)})
		if res := w.call("send", "verbatim-1"); !strings.Contains(string(res.body), data) {
			t.Errorf("送件回覆改寫了 Data：%s", res.body)
		}
		if res := w.call("get", "task-1"); !strings.Contains(string(res.body), data) {
			t.Errorf("查件回覆改寫了 Data：%s", res.body)
		}
		if got := w.stream("stream", "verbatim-2"); !strings.Contains(strings.Join(got.events, "\n"), data) {
			t.Errorf("串流改寫了 Data：%v", got.events)
		}
	})
}

func TestAgentStream(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		w := a2aWire{t, a.Source()}
		c := agentClient(t, a.SignedSource())
		sequenceWant := []string{"task", working, "artifact", completed}

		a.Reply(rudytest.TaskReply{Working: 5, Text: "串流成果"})
		got := w.stream("stream", "raw-1")
		if shape := w.shape(got.events); got.status != 200 || got.err != nil || !slices.Equal(shape, sequenceWant) {
			t.Errorf("事件序列 = %d %v %v", got.status, shape, got.err)
		}
		if state := w.state("task-1"); state != completed {
			t.Errorf("串流送完後查件 = %s", state)
		}
		a.Reply(rudytest.TaskReply{State: failed})
		if shape := w.shape(w.stream("stream", "raw-2").events); len(shape) < 2 || shape[0] != "task" || shape[len(shape)-1] != failed {
			t.Errorf("失敗任務的序列 = %v", shape)
		}

		a.Reply(rudytest.TaskReply{Working: 4, Text: "串流成果", Data: json.RawMessage(`{"n":2}`)})
		var tasks []rudy.TaskRecord
		var kinds []rudy.EventKind
		result, err := c.Stream(testCtx(t), job(), rudy.RunOptions{
			OnTask:  func(_ context.Context, r rudy.TaskRecord) error { tasks = append(tasks, r); return nil },
			OnEvent: func(_ context.Context, e rudy.Event) error { kinds = append(kinds, e.Kind); return nil },
		})
		if err != nil || result.Status != rudy.StatusCompleted || result.Text != "串流成果" || string(result.Data) != `{"n":2}` {
			t.Fatalf("Stream = %q %q %s %v", result.Status, result.Text, result.Data, err)
		}
		if len(tasks) != 1 || tasks[0].TaskID != "task-3" || !slices.Contains(kinds, rudy.EventArtifact) || !slices.Contains(kinds, rudy.EventTaskStatus) {
			t.Errorf("回呼 = %v %v", tasks, kinds)
		}
		if r, err := c.Get(testCtx(t), *result.Task); err != nil || r.Status != rudy.StatusCompleted || r.Text != "串流成果" || string(r.Data) != `{"n":2}` {
			t.Errorf("查件與串流成果須相同：%q %q %s %v", r.Status, r.Text, r.Data, err)
		}
		if a.Count(rudytest.Stream) != 3 || a.Count(rudytest.Send) != 0 {
			t.Errorf("Count = %d %d", a.Count(rudytest.Stream), a.Count(rudytest.Send))
		}
	})
}

func TestAgentSubscribe(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		w := a2aWire{t, a.Source()}
		c := agentClient(t, a.Source())
		a.Reply(rudytest.TaskReply{Working: 3, Text: "訂閱成果"}, rudytest.TaskReply{Working: 3, Text: "訂閱成果"})
		sent, err := c.Send(testCtx(t), job())
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Subscribe(testCtx(t), *sent.Task, nil)
		if err != nil || got.Status != rudy.StatusCompleted || got.Text != "訂閱成果" {
			t.Errorf("Subscribe = %q %q %v", got.Status, got.Text, err)
		}
		if state := w.state("task-1"); state != completed {
			t.Errorf("訂閱送完後查件 = %s", state)
		}
		w.call("send", "raw")
		events := w.stream("subscribe", "task-2")
		if shape := w.shape(events.events); events.err != nil || !slices.Equal(shape, []string{"task", working, "artifact", completed}) {
			t.Errorf("訂閱序列 = %v %v", shape, events.err)
		}
		if a.Count(rudytest.Subscribe) != 2 || len(a.TaskIDs()) != 2 {
			t.Errorf("Count = %d，任務 %v", a.Count(rudytest.Subscribe), a.TaskIDs())
		}
	})
}

func TestAgentInterrupt(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		w := a2aWire{t, a.Source()}
		check := func(label string, events sse, want int, id string) {
			t.Helper()
			if events.status != 200 || !strings.HasPrefix(events.header.Get("Content-Type"), "text/event-stream") {
				t.Errorf("%s 須先送出串流標頭：%d %q", label, events.status, events.header.Get("Content-Type"))
			}
			if len(events.events) != want || events.err == nil {
				t.Errorf("%s：事件 %d（要求 %d），結束錯誤 %v", label, len(events.events), want, events.err)
			}
			// 第 4 個事件是最後狀態。在它之前中斷不改變進度。
			progress := []string{working, completed}
			if want == 4 {
				progress = []string{completed, completed}
			}
			if got := w.states(id, 2); !slices.Equal(got, progress) {
				t.Errorf("%s 後查件進度 = %v，要求 %v", label, got, progress)
			}
		}
		for i, n := range []int{-1, 0, 1, 2, 3, 4, 99} {
			want := max(0, min(n, 4))
			id := "task-" + strconv.Itoa(2*i+1)
			a.Reply(rudytest.TaskReply{Working: 1}, rudytest.TaskReply{Working: 1})
			a.Fail(rudytest.Stream, rudytest.Interrupt(n))
			check("送件串流 Interrupt("+strconv.Itoa(n)+")", w.stream("stream", "s"+id), want, id)

			id = "task-" + strconv.Itoa(2*i+2)
			w.call("send", "m"+id)
			a.Fail(rudytest.Subscribe, rudytest.Interrupt(n))
			check("訂閱 Interrupt("+strconv.Itoa(n)+")", w.stream("subscribe", id), want, id)
		}

		c := agentClient(t, a.Source())
		a.Reply(rudytest.TaskReply{Working: 1})
		a.Fail(rudytest.Stream, rudytest.Interrupt(1))
		r, err := c.Stream(testCtx(t), job(), rudy.RunOptions{})
		if err == nil || r.Status == rudy.StatusCompleted || r.Task == nil || r.TaskID != "task-"+strconv.Itoa(len(a.TaskIDs())) {
			t.Fatalf("中斷的 Stream = %q %q %v", r.Status, r.TaskID, err)
		}
		if got, err := c.Wait(testCtx(t), *r.Task); err != nil || got.Status != rudy.StatusCompleted {
			t.Errorf("中斷後接續 = %q %v", got.Status, err)
		}
	})
}

func TestAgentCancelAndNotFound(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		w := a2aWire{t, a.Source()}
		c := agentClient(t, a.Source())
		a.Reply(rudytest.TaskReply{Working: 3}, rudytest.TaskReply{}, rudytest.TaskReply{State: failed})
		sent, err := c.Send(testCtx(t), job())
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Cancel(testCtx(t), *sent.Task)
		if err != nil || got.Status != rudy.StatusCancelled {
			t.Fatalf("Cancel = %q %v", got.Status, err)
		}
		if states := w.states("task-1", 4); !slices.Equal(states, []string{canceled, canceled, canceled, canceled}) {
			t.Errorf("取消後 = %v", states)
		}
		w.wantError(w.call("cancel", "task-1"), -32002, "TASK_NOT_CANCELABLE")

		for _, id := range []string{"task-2", "task-3"} {
			done, err := c.Send(testCtx(t), job())
			if err != nil {
				t.Fatal(err)
			}
			before := w.state(id)
			if _, err := c.Cancel(testCtx(t), *done.Task); err == nil {
				t.Errorf("已結束的任務 %s 取消成功", id)
			}
			w.wantError(w.call("cancel", id), -32002, "TASK_NOT_CANCELABLE")
			if after := w.state(id); after != before {
				t.Errorf("取消失敗後狀態 = %s → %s", before, after)
			}
		}

		missing := *sent.Task
		missing.TaskID, missing.Status = "task-404", rudy.StatusAccepted
		for name, call := range map[string]func() (rudy.Result, error){
			"get":       func() (rudy.Result, error) { return c.Get(testCtx(t), missing) },
			"cancel":    func() (rudy.Result, error) { return c.Cancel(testCtx(t), missing) },
			"subscribe": func() (rudy.Result, error) { return c.Subscribe(testCtx(t), missing, nil) },
		} {
			if r, err := call(); err == nil || r.Status == rudy.StatusCompleted || r.Status == rudy.StatusCancelled {
				t.Errorf("%s 不存在的任務 = %q %v", name, r.Status, err)
			}
		}
		for _, operation := range []string{"get", "cancel"} {
			w.wantError(w.call(operation, "task-404"), -32001, "TASK_NOT_FOUND")
		}
		w.wantSubscribeError("task-404", 404, -32001, "TASK_NOT_FOUND")
		// 已結束的任務無法訂閱。
		for _, id := range []string{"task-1", "task-2"} {
			w.wantSubscribeError(id, 0, 0, "")
		}

		a.Reply(rudytest.TaskReply{Working: 3, State: "TASK_STATE_INPUT_REQUIRED"})
		waiting, err := c.Send(testCtx(t), job())
		if err != nil {
			t.Fatal(err)
		}
		if r, err := c.Cancel(testCtx(t), *waiting.Task); err != nil || r.Status != rudy.StatusCancelled {
			t.Errorf("未結束的任務取消 = %q %v", r.Status, err)
		}
	})
}

type agentFault struct {
	name  string
	fault rudytest.Fault
	kind  rudy.ErrorKind
}

// 未處理請求的故障。
func unprocessed() []agentFault {
	return []agentFault{
		{"rate_limited", rudytest.RateLimited(0), rudy.RateLimited},
		{"unavailable", rudytest.Unavailable(), rudy.Unavailable},
		{"unauthorized", rudytest.Unauthorized(), rudy.AuthenticationFailed},
		{"forbidden", rudytest.Forbidden(), rudy.PermissionDenied},
		{"malformed", rudytest.Malformed(), rudy.InvalidResponse},
		{"disconnect", rudytest.Disconnect(), rudy.UnknownOutcome},
		{"stall", rudytest.Stall(), rudy.UnknownOutcome},
	}
}

func TestAgentSendFaults(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		for _, f := range unprocessed() {
			t.Run(f.name, func(t *testing.T) {
				t.Parallel()
				a := rudytest.NewAgent(t, p)
				c := agentClient(t, noRetry(a.Source()))
				if _, err := c.Discover(testCtx(t)); err != nil {
					t.Fatal(err)
				}
				ctx := func() context.Context {
					if f.name != "stall" {
						return testCtx(t)
					}
					ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
					t.Cleanup(cancel)
					return ctx
				}
				a.Reply(rudytest.TaskReply{Text: "kept"})
				a.Fail(rudytest.Send, f.fault)
				r, err := c.Send(ctx(), job())
				wantKind(t, err, f.kind)
				if r.Status == rudy.StatusCompleted {
					t.Errorf("Status = %q", r.Status)
				}
				a.Fail(rudytest.Stream, f.fault)
				r, err = c.Stream(ctx(), job(), rudy.RunOptions{})
				if err == nil || r.Status == rudy.StatusCompleted {
					t.Errorf("串流故障 = %q %v", r.Status, err)
				}
				if len(a.TaskIDs()) != 0 {
					t.Errorf("未處理的請求建立了任務：%v", a.TaskIDs())
				}
				if a.Count(rudytest.Send) != 1 || a.Count(rudytest.Stream) != 1 {
					t.Errorf("Count = %d %d，送件不得自動重送", a.Count(rudytest.Send), a.Count(rudytest.Stream))
				}
				if got, err := c.Send(testCtx(t), job()); err != nil || got.Text != "kept" || got.TaskID != "task-1" {
					t.Errorf("故障後 = %q %q %v，不應消耗 Reply", got.Text, got.TaskID, err)
				}
			})
		}

		for name, fault := range map[string]rudytest.Fault{"lose_response": rudytest.LoseResponse(), "interrupt": rudytest.Interrupt(3)} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				a := rudytest.NewAgent(t, p)
				c := agentClient(t, a.Source())
				a.Reply(rudytest.TaskReply{Text: "lost"}, rudytest.TaskReply{Text: "next"})
				a.Fail(rudytest.Send, fault)
				r, err := c.Send(testCtx(t), job())
				wantKind(t, err, rudy.UnknownOutcome)
				if r.Status != rudy.StatusUnknown || r.TaskID != "" || r.Task == nil {
					t.Fatalf("回應遺失 = %q %q", r.Status, r.TaskID)
				}
				if !slices.Equal(a.TaskIDs(), []string{"task-1"}) || a.Count(rudytest.Send) != 1 {
					t.Fatalf("任務須已建立：%v，送件 %d 次", a.TaskIDs(), a.Count(rudytest.Send))
				}
				record := *r.Task
				record.TaskID = "task-1"
				if got, err := c.Get(testCtx(t), record); err != nil || got.Text != "lost" {
					t.Errorf("查回 = %q %v", got.Text, err)
				}
				if got, err := c.Send(testCtx(t), job()); err != nil || got.Text != "next" {
					t.Errorf("下一次 = %q %v", got.Text, err)
				}
			})
		}
	})
}

func TestAgentQueryFaults(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		w := a2aWire{t, a.Source()}
		a.Reply(rudytest.TaskReply{Working: 2})
		c := agentClient(t, noRetry(a.Source()))
		sent, err := c.Send(testCtx(t), job())
		if err != nil {
			t.Fatal(err)
		}
		record := *sent.Task
		for _, f := range unprocessed() {
			if f.name == "stall" {
				continue
			}
			// 每次用新的用戶端，避免 net/http 在重用的連線上自動重送 GET。
			a.Fail(rudytest.Get, f.fault)
			r, err := agentClient(t, noRetry(a.Source())).Get(testCtx(t), record)
			if err == nil || r.Status != rudy.StatusAccepted {
				t.Errorf("查件故障 %s = %q %v", f.name, r.Status, err)
			}
			if f.kind != rudy.UnknownOutcome && f.kind != rudy.InvalidResponse {
				wantKind(t, err, f.kind)
			}
		}
		for _, operation := range []struct {
			op   rudytest.Operation
			name string
		}{{rudytest.Cancel, "cancel"}, {rudytest.Subscribe, "subscribe"}} {
			a.Fail(operation.op, rudytest.Unavailable())
			if res := w.call(operation.name, "task-1"); res.status != 503 {
				t.Errorf("%s 故障 = %d %s", operation.name, res.status, res.body)
			}
		}
		if got := w.states("task-1", 3); !slices.Equal(got, []string{working, working, completed}) {
			t.Errorf("未處理的請求改變了進度：%v", got)
		}

		a.Reply(rudytest.TaskReply{Working: 1})
		w.call("send", "lose-get")
		a.Fail(rudytest.Get, rudytest.LoseResponse())
		if res := w.call("get", "task-2"); res.err == nil {
			t.Errorf("LoseResponse 查件 = %d", res.status)
		}
		if state := w.state("task-2"); state != completed {
			t.Errorf("已處理的查件要計入進度：%s", state)
		}

		a.Reply(rudytest.TaskReply{Working: 9})
		w.call("send", "lose-cancel")
		a.Fail(rudytest.Cancel, rudytest.LoseResponse())
		if res := w.call("cancel", "task-3"); res.err == nil {
			t.Errorf("LoseResponse 取消 = %d", res.status)
		}
		if state := w.state("task-3"); state != canceled {
			t.Errorf("回應遺失的取消須已生效：%s", state)
		}
	})
}

func TestAgentCardFaultAndRetry(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		a.Fail(rudytest.Card, rudytest.Unavailable())
		r, err := agentClient(t, noRetry(a.SignedSource())).Send(testCtx(t), job())
		wantKind(t, err, rudy.Unavailable)
		if r.Status != rudy.StatusNotSent || a.Count(rudytest.Send) != 0 || a.Count(rudytest.Card) != 1 {
			t.Errorf("名片故障 = %q，Count %d %d", r.Status, a.Count(rudytest.Card), a.Count(rudytest.Send))
		}

		c := agentClient(t, a.Source())
		a.Reply(rudytest.TaskReply{Working: 5})
		sent, err := c.Send(testCtx(t), job())
		if err != nil {
			t.Fatal(err)
		}
		a.Fail(rudytest.Get, rudytest.Unavailable(), rudytest.RateLimited(0))
		if got, err := c.Get(testCtx(t), *sent.Task); err != nil || got.Status != rudy.StatusAccepted || a.Count(rudytest.Get) != 3 {
			t.Errorf("查件重試 = %q %v，Count %d", got.Status, err, a.Count(rudytest.Get))
		}
	})
}

func TestAgentRevoke(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		c := agentClient(t, noRetry(a.Source()))
		if _, err := c.Discover(testCtx(t)); err != nil {
			t.Fatal(err)
		}
		a.Reply(rudytest.TaskReply{Working: 5})
		a.Fail(rudytest.Send, rudytest.LoseResponse())
		a.Revoke()
		r, err := c.Send(testCtx(t), job())
		wantKind(t, err, rudy.AuthenticationFailed)
		if r.Status != rudy.StatusRejected || len(a.TaskIDs()) != 0 {
			t.Errorf("撤銷中送件 = %q %v", r.Status, a.TaskIDs())
		}
		_, err = c.Discover(testCtx(t))
		wantKind(t, err, rudy.AuthenticationFailed)
		a.Restore()
		r, err = c.Send(testCtx(t), job())
		wantKind(t, err, rudy.UnknownOutcome)
		if len(a.TaskIDs()) != 1 {
			t.Fatalf("恢復後套用保留的故障：%v", a.TaskIDs())
		}
		record := *r.Task
		record.TaskID = "task-1"
		a.Revoke()
		got, err := c.Get(testCtx(t), record)
		wantKind(t, err, rudy.AuthenticationFailed)
		if got.Status == rudy.StatusCompleted || got.Status == rudy.StatusFailed {
			t.Errorf("撤銷中查件 = %q", got.Status)
		}
		a.Restore()
		if got, err := c.Get(testCtx(t), record); err != nil || got.Status != rudy.StatusAccepted {
			t.Errorf("恢復後查件 = %q %v", got.Status, err)
		}
	})
}

func TestAgentConcurrent(t *testing.T) {
	t.Parallel()
	eachAgent(t, func(t *testing.T, p rudy.Protocol) {
		a := rudytest.NewAgent(t, p)
		c := agentClient(t, a.Source())
		var mu sync.Mutex
		seen := map[string]bool{}
		var wg sync.WaitGroup
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := c.Send(testCtx(t), job())
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := c.Get(testCtx(t), *r.Task); err != nil {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				seen[r.TaskID] = true
			}()
		}
		wg.Wait()
		ids := a.TaskIDs()
		slices.Sort(ids)
		if len(seen) != 16 || len(slices.Compact(ids)) != 16 {
			t.Errorf("並行任務 = %d %v", len(seen), ids)
		}
	})
}
