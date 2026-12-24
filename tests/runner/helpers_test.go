// Package runner_test 是 RU-16 的黑箱驗收，只依公開介面與 docs/tracking/p5-run.md 的行為約定。
// 使用 rudytest 的三種模擬來源，模擬服務做不到的回應由代理改寫。
package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
	"github.com/kywk/rudy/runner"
)

const (
	output = `{"answer":42}`
	schema = `{"type":"object","required":["answer"],"properties":{"answer":{"const":42}}}`
	strict = `{"type":"object","required":["合成欄位甲"],"title":"合成結構標記"}` // 一定不符 output。
)

var kinds = []rudy.SourceKind{rudy.SourceModel, rudy.SourceAgent, rudy.SourceCorgi}

func request(id string) rudy.Request {
	return rudy.Request{RequestID: "req-" + id, MessageID: "msg-" + id, Instruction: "合成指示",
		Input: rudy.Input{JSON: []byte(`{"ticket":"synthetic-1"}`)}, OutputSchema: []byte(schema)}
}

func run(ctx context.Context, source rudy.Source, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	return runner.Runner{}.Run(ctx, source, req, opts)
}

func ignore(context.Context, rudy.Event) error { return nil }

// modes 是兩種執行方式，OnEvent 非 nil 時改用串流。
var modes = []struct {
	name string
	opts rudy.RunOptions
}{{"wait", rudy.RunOptions{}}, {"stream", rudy.RunOptions{OnEvent: ignore}}}

// mock 是任一種模擬來源。
type mock struct {
	*rudytest.Server
	model  *rudytest.Model
	agent  *rudytest.Agent
	corgi  *rudytest.Corgi
	source rudy.Source
}

// newMock 啟動模擬來源，之後的工作回覆 output。
func newMock(t *testing.T, kind rudy.SourceKind) *mock {
	t.Helper()
	m := &mock{}
	switch kind {
	case rudy.SourceModel:
		m.model = rudytest.NewModel(t, rudy.ChatCompletions)
		m.Server = m.model.Server
	case rudy.SourceAgent:
		m.agent = rudytest.NewAgent(t, rudy.A2AHTTPJSON)
		m.Server = m.agent.Server
	case rudy.SourceCorgi:
		m.corgi = rudytest.NewCorgi(t)
		m.Server = m.corgi.Server
	}
	m.source = m.Source()
	return m
}

type reply struct {
	data    string // 成果 JSON，空值為 output。
	text    string // 非空時成果只有文字（Corgi 仍包成 JSON）。
	working int
	state   string
}

func (m *mock) reply(replies ...reply) {
	for _, r := range replies {
		if r.data == "" && r.text == "" {
			r.data = output
		}
		task := rudytest.TaskReply{Text: r.text, Working: r.working, State: r.state}
		if r.data != "" {
			task.Data = []byte(r.data)
		}
		switch {
		case m.model != nil:
			m.model.Reply(rudytest.ModelReply{Text: r.data + r.text})
		case m.agent != nil:
			m.agent.Reply(task)
		default:
			m.corgi.Reply(rudytest.CorgiReply{TaskReply: task})
		}
	}
}

// works 是送出工作的請求數，任何情況都不得超過一次。
func (m *mock) works() int {
	return m.Count(rudytest.Inference) + m.Count(rudytest.Send) + m.Count(rudytest.Stream)
}

// ready 回傳已排定一筆符合結構回覆的模擬來源。
func ready(t *testing.T, kind rudy.SourceKind, replies ...reply) *mock {
	t.Helper()
	m := newMock(t, kind)
	if len(replies) == 0 {
		replies = []reply{{}}
	}
	m.reply(replies...)
	return m
}

// trap 是只計算連線數的端點，代表未選用或不得連線的來源。
type trap struct {
	listener net.Listener
	accepted chan struct{}
}

func newTrap(t *testing.T) *trap {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr := &trap{listener: l, accepted: make(chan struct{}, 1024)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			tr.accepted <- struct{}{}
			c.Close()
		}
	}()
	t.Cleanup(func() { l.Close() })
	return tr
}

func (tr *trap) url() string { return "http://" + tr.listener.Addr().String() }

// connections 先自行連一次哨兵。連線依序接受，哨兵之前的都已計入。
func (tr *trap) connections(t *testing.T) int {
	t.Helper()
	c, err := net.Dial("tcp", tr.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Read(make([]byte, 1))
	n := 0
	for {
		select {
		case <-tr.accepted:
			n++
		default:
			return n - 1
		}
	}
}

type resolver struct {
	mu    sync.Mutex
	calls int
}

func (r *resolver) Resolve(context.Context, string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return "rudytest-credential", nil
}

func (r *resolver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// trapped 產生指向陷阱端點的有效設定。
func trapped(t *testing.T, kind rudy.SourceKind) (rudy.Source, *trap, *resolver) {
	t.Helper()
	tr, creds := newTrap(t), &resolver{}
	source := rudy.Source{ID: "trapped-" + string(kind), Version: "1", Kind: kind, Endpoint: tr.url(), CredentialRef: "ref",
		Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{tr.url()}},
		Runtime: rudy.Runtime{Credentials: creds}}
	switch kind {
	case rudy.SourceModel:
		source.Protocol, source.Model = rudy.ChatCompletions, "m"
		source.Capabilities = []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityJSONSchema}
	case rudy.SourceCorgi:
		source.Corgi = &rudy.CorgiConfig{ProjectID: "project-1", Alias: "summary"}
	}
	return source, tr, creds
}

// ---- 斷言 ----

func wantKind(t *testing.T, err error, kind rudy.ErrorKind, code string) {
	t.Helper()
	var e *rudy.Error
	if !errors.Is(err, kind) {
		t.Errorf("錯誤 %v，應符合 %v", err, kind)
		return
	}
	if code == "" {
		return
	}
	if !errors.As(err, &e) || e.SourceCode != code {
		t.Errorf("錯誤 %v 的 SourceCode 應為 %q：%+v", err, code, e)
	}
}

func check(status rudy.VerificationStatus, reason string) rudy.CheckResult {
	return rudy.CheckResult{Status: status, Reason: reason}
}

var (
	unchecked = check(rudy.Unverified, "")
	verified  = check(rudy.Verified, "")
	mismatch  = check(rudy.VerificationFailedStatus, rudy.ReasonOutputMismatch)
	noJSON    = check(rudy.VerificationFailedStatus, rudy.ReasonOutputInvalid)
)

func wantVerification(t *testing.T, got rudy.Verification, overall, schema, receipt rudy.CheckResult) {
	t.Helper()
	want := rudy.Verification{Status: overall.Status, Reason: overall.Reason, Schema: schema, Receipt: receipt}
	if got != want {
		t.Errorf("驗證 %+v，應為 %+v", got, want)
	}
}

// completed 要求成功完成且成果為 output。
func completed(t *testing.T, res rudy.Result, err error) {
	t.Helper()
	if err != nil || res.Status != rudy.StatusCompleted || string(res.Data) != output || res.Verification.Schema != verified {
		t.Errorf("應完成並通過結構驗證：%+v, %v", res, err)
	}
}

func marshal(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}
