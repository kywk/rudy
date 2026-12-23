// 十五個公開操作共用的案例表：恰好觀測一次、送件前失敗、停用觀測與 panic（A06、A18）。
package observe_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/model"
)

func modelRequest() model.Request {
	return model.Request{Request: rudy.Request{RequestID: "req-1", Instruction: secretInstruction, Input: rudy.Input{Text: secretInput}}}
}

func agentRequest() rudy.Request {
	return rudy.Request{
		RequestID: "req-1", MessageID: "msg-1", Instruction: secretInstruction, Input: rudy.Input{Text: secretInput},
		Attachments: []rudy.Attachment{{Name: secretFileName + ".txt", MediaType: "text/plain", Data: []byte(secretAttachment)}},
		Metadata:    map[string]json.RawMessage{"note": json.RawMessage(`"` + secretMetadata + `"`)},
	}
}

func newModel(source rudy.Source) *model.Client {
	c, err := model.New(source)
	if err != nil {
		panic(err)
	}
	return c
}

func newAgent(source rudy.Source) *agent.Client {
	c, err := agent.New(source)
	if err != nil {
		panic(err)
	}
	return c
}

func fromResponse(r model.Response, events string) outcome {
	return outcome{r.Status, r.Verification.Status, r.TaskID, r.Usage, string(marshal(r)) + events}
}

func fromResult(r rudy.Result, events string) outcome {
	return outcome{r.Status, r.Verification.Status, r.TaskID, r.Usage, string(marshal(r)) + events}
}

type opCase struct {
	name, label       string
	protocol          rudy.Protocol // 空值為外部 Agent。
	requestID, taskID string
	status            rudy.Status
	usage             string
	reads             bool // 第一個請求為唯讀，暫時錯誤會再試。
	run               func(context.Context, rudy.Source) (outcome, error)
}

func modelCases() []opCase {
	var out []opCase
	for _, p := range []rudy.Protocol{rudy.ChatCompletions, rudy.Responses} {
		add := func(name, requestID string, status rudy.Status, usage string, reads bool, run func(context.Context, rudy.Source) (outcome, error)) {
			out = append(out, opCase{name: name, label: string(p) + "/" + name, protocol: p, requestID: requestID, status: status, usage: usage, reads: reads, run: run})
		}
		add("check_connection", "", "", "", true, func(ctx context.Context, s rudy.Source) (outcome, error) {
			return outcome{}, newModel(s).CheckConnection(ctx)
		})
		add("discover", "", "", "", true, func(ctx context.Context, s rudy.Source) (outcome, error) {
			list, err := newModel(s).Discover(ctx)
			return outcome{dump: string(marshal(list))}, err
		})
		add("probe", "", rudy.StatusCompleted, fullUsage, false, func(ctx context.Context, s rudy.Source) (outcome, error) {
			r, err := newModel(s).Probe(ctx)
			return fromResponse(r, ""), err
		})
		add("generate", "req-1", rudy.StatusCompleted, fullUsage, false, func(ctx context.Context, s rudy.Source) (outcome, error) {
			r, err := newModel(s).Generate(ctx, modelRequest())
			return fromResponse(r, ""), err
		})
		add("stream", "req-1", rudy.StatusCompleted, fullUsage, false, func(ctx context.Context, s rudy.Source) (outcome, error) {
			var events []byte
			r, err := newModel(s).Stream(ctx, modelRequest(), func(_ context.Context, e rudy.Event) error {
				events = append(events, marshal(e)...)
				return nil
			})
			return fromResponse(r, string(events)), err
		})
	}
	return out
}

func agentCases() []opCase {
	var out []opCase
	add := func(name, requestID, taskID string, status rudy.Status, reads bool, run func(context.Context, rudy.Source) (outcome, error)) {
		out = append(out, opCase{name: name, label: "agent/" + name, requestID: requestID, taskID: taskID, status: status, reads: reads, run: run})
	}
	add("check_connection", "", "", "", true, func(ctx context.Context, s rudy.Source) (outcome, error) {
		return outcome{}, newAgent(s).CheckConnection(ctx)
	})
	add("discover", "", "", "", true, func(ctx context.Context, s rudy.Source) (outcome, error) {
		card, err := newAgent(s).Discover(ctx)
		return outcome{dump: string(marshal(card))}, err
	})
	add("send", "req-1", "task-1", rudy.StatusAccepted, false, func(ctx context.Context, s rudy.Source) (outcome, error) {
		r, err := newAgent(s).Send(ctx, agentRequest())
		return fromResult(r, ""), err
	})
	add("stream", "req-1", "task-1", rudy.StatusCompleted, true, func(ctx context.Context, s rudy.Source) (outcome, error) {
		var log []byte
		r, err := newAgent(s).Stream(ctx, agentRequest(), rudy.RunOptions{
			OnTask:  func(_ context.Context, rec rudy.TaskRecord) error { log = append(log, marshal(rec)...); return nil },
			OnEvent: func(_ context.Context, e rudy.Event) error { log = append(log, marshal(e)...); return nil },
		})
		return fromResult(r, string(log)), err
	})
	record := func(name string, status rudy.Status, call func(*agent.Client, context.Context, rudy.TaskRecord) (rudy.Result, error)) {
		add(name, "req-record", "task-1", status, name != "cancel", func(ctx context.Context, s rudy.Source) (outcome, error) {
			r, err := call(newAgent(s), ctx, savedRecord(s))
			return fromResult(r, ""), err
		})
	}
	record("get", rudy.StatusCompleted, (*agent.Client).Get)
	add("check_status", "req-record", "task-1", rudy.StatusCompleted, true, func(ctx context.Context, s rudy.Source) (outcome, error) {
		rec, err := newAgent(s).CheckStatus(ctx, savedRecord(s))
		return outcome{status: rec.Status, taskID: rec.TaskID, dump: string(marshal(rec))}, err
	})
	record("wait", rudy.StatusCompleted, (*agent.Client).Wait)
	record("cancel", rudy.StatusCancelled, (*agent.Client).Cancel)
	record("recover", rudy.StatusCompleted, (*agent.Client).Recover)
	record("subscribe", rudy.StatusCompleted, func(c *agent.Client, ctx context.Context, r rudy.TaskRecord) (rudy.Result, error) {
		return c.Subscribe(ctx, r, nil)
	})
	return out
}

func allCases() []opCase { return append(modelCases(), agentCases()...) }

type env struct {
	source   rudy.Source
	requests func() int
	server   string
}

func (c opCase) env(t *testing.T, obs rudy.Observer) env {
	t.Helper()
	if c.protocol != "" {
		f := newModelFake(t)
		return env{f.source(c.protocol, obs), f.count, f.server.URL}
	}
	f := newAgentFake(t)
	return env{f.source(obs), func() int { return f.count() }, f.server.URL}
}

func (c opCase) expect() expect {
	return expect{op: c.name, requestID: c.requestID, taskID: c.taskID, usage: c.usage}
}

// failedExpect 是沒有取得遠端任務時的預期值：直接送件的操作沒有 TaskID。
func (c opCase) failedExpect(kind rudy.ErrorKind) expect {
	w := c.expect()
	w.usage, w.kind = "", kind
	if c.name == "send" || c.name == "stream" {
		w.taskID = ""
	}
	return w
}

func eachCase(t *testing.T, cases []opCase, run func(t *testing.T, c opCase)) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			t.Parallel()
			run(t, c)
		})
	}
}

// 每個操作恰好觀測一次，回傳前於同一 goroutine 呼叫，欄位同結果。
func TestObservedOnce(t *testing.T) {
	t.Parallel()
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		var got capture
		var returned bool
		e := c.env(t, observerFunc(func(ctx context.Context, o rudy.Observation) {
			time.Sleep(50 * time.Millisecond) // 非同步呼叫時，回傳會早於此處完成。
			if returned {
				t.Error("觀測晚於回傳")
			}
			got.Observe(ctx, o)
		}))
		ctx := context.WithValue(testContext(t), ctxKey{}, "caller-value")
		start := time.Now()
		res, err := c.run(ctx, e.source)
		elapsed := time.Since(start)
		returned = true
		if err != nil {
			t.Fatal(err)
		}
		if res.status != c.status {
			t.Errorf("結果 Status = %q，預期 %q", res.status, c.status)
		}
		o := got.one(t)
		check(t, o, e.source, res, err, c.expect())
		s := got.all()[0]
		if s.gid != goid() {
			t.Error("未在呼叫端的 goroutine 觀測")
		}
		if s.value != "caller-value" || s.err != nil || s.done {
			t.Errorf("context value=%v err=%v done=%v", s.value, s.err, s.done)
		}
		if o.Duration > elapsed {
			t.Errorf("Duration %v 超過實際耗時 %v", o.Duration, elapsed)
		}
	})
}

// JSON-RPC 繫結的操作名稱與欄位相同。
func TestObservedJSONRPC(t *testing.T) {
	t.Parallel()
	eachCase(t, agentCases(), func(t *testing.T, c opCase) {
		var got capture
		f := newAgentFake(t)
		f.binding = "JSONRPC"
		source := f.source(&got)
		res, err := c.run(testContext(t), source)
		if err != nil {
			t.Fatal(err)
		}
		check(t, got.one(t), source, res, err, c.expect())
	})
}

// 呼叫前已取消或逾期：照樣觀測，觀測器的 context 不受影響。
func TestCallerContextDone(t *testing.T) {
	t.Parallel()
	contexts := map[string]func(context.Context) (context.Context, context.CancelFunc){
		"cancelled": func(parent context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(parent)
			cancel()
			return ctx, cancel
		},
		"expired": func(parent context.Context) (context.Context, context.CancelFunc) {
			return context.WithDeadline(parent, time.Now().Add(-time.Second))
		},
	}
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		for name, derive := range contexts {
			var got capture
			e := c.env(t, &got)
			ctx, cancel := derive(context.WithValue(t.Context(), ctxKey{}, "caller-value"))
			res, err := c.run(ctx, e.source)
			cancel()
			if err == nil {
				t.Fatalf("%s：預期失敗", name)
			}
			w := c.failedExpect(0)
			if name == "expired" {
				w.kind = kindOf(err)
			}
			if c.requestID == "req-record" {
				w.taskID = "task-1"
			}
			check(t, got.one(t), e.source, res, err, w)
			s := got.all()[0]
			if s.value != "caller-value" || s.err != nil || s.done {
				t.Errorf("%s：context value=%v err=%v done=%v", name, s.value, s.err, s.done)
			}
			if n := e.requests(); n != 0 {
				t.Errorf("%s：仍送出 %d 次", name, n)
			}
		}
	})
}

// refused 把來源改指向無人監聽的埠。不用關閉測試伺服器的做法，釋出的埠可能立刻被並行案例取走。
func (e env) refused() rudy.Source {
	move := func(s string) string { return strings.Replace(s, e.server, "http://127.0.0.1:1", 1) }
	s := e.source
	s.Endpoint = move(s.Endpoint)
	approved := slices.Clone(s.Network.PrivateHTTPEndpoints)
	for i := range approved {
		approved[i] = move(approved[i])
	}
	s.Network.PrivateHTTPEndpoints = approved
	return s
}

// 取得連線前失敗。重試策略再次執行的嘗試一樣計入 Retries。
func TestConnectionRefused(t *testing.T) {
	t.Parallel()
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		var got capture
		e := c.env(t, &got)
		source := e.refused()
		res, err := c.run(testContext(t), source)
		w := c.failedExpect(rudy.Unavailable)
		if c.reads {
			w.retries = 2
		}
		check(t, got.one(t), source, res, err, w)
		if n := e.requests(); n != 0 {
			t.Errorf("伺服器收到 %d 次", n)
		}
	})
}

func TestCredentialFailure(t *testing.T) {
	t.Parallel()
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		var got capture
		e := c.env(t, &got)
		e.source.Runtime.Credentials = resolverFunc(func() (string, error) { return "", errors.New(secretCallback) })
		res, err := c.run(testContext(t), e.source)
		check(t, got.one(t), e.source, res, err, c.failedExpect(rudy.AuthenticationFailed))
	})
}

// 停用觀測時，結果、錯誤與請求次數和啟用時相同。
func TestNilObserverBehavesTheSame(t *testing.T) {
	t.Parallel()
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		var got capture
		e := c.env(t, &got)
		for _, failing := range []bool{false, true} {
			run := func(obs rudy.Observer) (string, string, int) {
				s := e.source
				s.Runtime.Observer = obs
				if failing {
					s.Runtime.Credentials = resolverFunc(func() (string, error) { return "", errors.New("x") })
				}
				before := e.requests()
				res, err := c.run(testContext(t), s)
				msg := ""
				if err != nil {
					msg = err.Error()
				}
				return res.dump + string(res.status), msg, e.requests() - before
			}
			onRes, onErr, onN := run(&got)
			offRes, offErr, offN := run(nil)
			if onRes != offRes || onErr != offErr || onN != offN {
				t.Errorf("failing=%v\n啟用 %d %q %s\n停用 %d %q %s", failing, onN, onErr, onRes, offN, offErr, offRes)
			}
		}
		if n := len(got.all()); n != 2 {
			t.Errorf("觀測 %d 次，預期 2 次", n)
		}
	})
}

// 觀測器的 panic 不攔截。
func TestObserverPanicPropagates(t *testing.T) {
	t.Parallel()
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		calls := 0
		e := c.env(t, observerFunc(func(context.Context, rudy.Observation) {
			calls++
			panic("observer-boom")
		}))
		ctx := testContext(t)
		recovered := func() (r any) {
			defer func() { r = recover() }()
			c.run(ctx, e.source)
			return nil
		}()
		if recovered != "observer-boom" || calls != 1 {
			t.Errorf("recover=%v calls=%d", recovered, calls)
		}
	})
}

// New、Capabilities 與 ConfirmStop 不觀測。
func TestNotObserved(t *testing.T) {
	t.Parallel()
	var got capture
	m := newModel(newModelFake(t).source(rudy.Responses, &got))
	m.Capabilities()
	f := newAgentFake(t)
	source := f.source(&got)
	a := newAgent(source)
	if _, err := a.ConfirmStop(testContext(t), savedRecord(source)); !errors.Is(err, rudy.UnsupportedCapability) {
		t.Errorf("ConfirmStop: %v", err)
	}
	bad := source
	bad.ID = ""
	if _, err := agent.New(bad); err == nil {
		t.Error("預期設定錯誤")
	}
	if _, err := model.New(bad); err == nil {
		t.Error("預期設定錯誤")
	}
	if all := got.all(); len(all) != 0 {
		var ops []string
		for _, s := range all {
			ops = append(ops, s.o.Operation)
		}
		t.Errorf("不應觀測：%s", strings.Join(ops, ","))
	}
}
