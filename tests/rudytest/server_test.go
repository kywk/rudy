package rudytest_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

type service struct {
	name     string
	start    func(testing.TB) *rudytest.Server
	id       string
	kind     rudy.SourceKind
	protocol rudy.Protocol
	op       rudytest.Operation // 需要憑證的唯讀操作。
	probe    func(rudy.Source) string
}

func modelProbe(s rudy.Source) string { return s.Endpoint + "/models" }
func corgiProbe(s rudy.Source) string {
	return strings.TrimRight(s.Endpoint, "/") + "/v1/projects/project-1/agents"
}
func agentProbe(s rudy.Source) string {
	u := strings.SplitAfterN(s.Endpoint, "/", 4)
	return strings.TrimRight(strings.Join(u[:3], ""), "/") + "/.well-known/agent-card.json"
}

func services() []service {
	model := func(p rudy.Protocol) service {
		return service{"model-" + string(p), func(tb testing.TB) *rudytest.Server { return rudytest.NewModel(tb, p).Server },
			"rudytest-model", rudy.SourceModel, p, rudytest.Models, modelProbe}
	}
	agent := func(p rudy.Protocol) service {
		return service{"agent-" + string(p), func(tb testing.TB) *rudytest.Server { return rudytest.NewAgent(tb, p).Server },
			"rudytest-agent", rudy.SourceAgent, p, rudytest.Card, agentProbe}
	}
	return []service{
		model(rudy.ChatCompletions), model(rudy.Responses), agent(rudy.A2AHTTPJSON), agent(rudy.A2AJSONRPC),
		{"corgi", func(tb testing.TB) *rudytest.Server { return rudytest.NewCorgi(tb).Server },
			"rudytest-corgi", rudy.SourceCorgi, "", rudytest.ListAgents, corgiProbe},
	}
}

func eachService(t *testing.T, fn func(t *testing.T, s service)) {
	for _, s := range services() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			fn(t, s)
		})
	}
}

func TestSource(t *testing.T) {
	t.Parallel()
	eachService(t, func(t *testing.T, s service) {
		server := s.start(t)
		src := server.Source()
		if err := src.Validate(); err != nil {
			t.Fatalf("Source 未通過 Validate：%v", err)
		}
		if src.ID != s.id || src.Version != "1" || src.Kind != s.kind {
			t.Errorf("ID／Version／Kind = %q %q %q", src.ID, src.Version, src.Kind)
		}
		if s.protocol != "" && src.Protocol != s.protocol {
			t.Errorf("Protocol = %q", src.Protocol)
		}
		u := hostURL(t, src.Endpoint)
		if ip := net.ParseIP(u.Hostname()); u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			t.Errorf("端點不是回送位址：%s", src.Endpoint)
		}
		if credential(t, src) == "" {
			t.Error("沒有合成憑證")
		}
		switch s.kind {
		case rudy.SourceModel:
			if src.Model != "rudytest-model" || !strings.HasSuffix(u.Path, "/v1") {
				t.Errorf("模型名稱或路徑前綴錯誤：%q %q", src.Model, src.Endpoint)
			}
			for _, c := range []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityTools, rudy.CapabilityJSONSchema} {
				if !slices.Contains(src.Capabilities, c) {
					t.Errorf("未宣告能力 %s", c)
				}
			}
		case rudy.SourceCorgi:
			if src.Corgi == nil || src.Corgi.ProjectID != "project-1" || src.Corgi.Alias != "summary" {
				t.Errorf("Corgi 設定 = %+v", src.Corgi)
			}
		}

		// 每次回傳獨立副本。
		snapshot := func(s rudy.Source) string {
			raw, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
		before := snapshot(server.Source())
		changed := server.Source()
		for i := range changed.Capabilities {
			changed.Capabilities[i] = "changed"
		}
		for i := range changed.Network.Allowlist {
			changed.Network.Allowlist[i] = "changed.invalid"
		}
		for i := range changed.Network.PrivateHTTPEndpoints {
			changed.Network.PrivateHTTPEndpoints[i] = "http://changed.invalid"
		}
		for name := range changed.Network.Headers {
			changed.Network.Headers[name] = []string{"changed"}
		}
		if changed.Network.Headers != nil {
			changed.Network.Headers.Set("X-Changed", "1")
		}
		if changed.Corgi != nil {
			changed.Corgi.Alias, changed.Corgi.ProjectID = "changed", "changed"
		}
		if changed.MaxReadRetries != nil {
			*changed.MaxReadRetries = 99
		}
		if after := snapshot(server.Source()); after != before {
			t.Errorf("修改回傳的 Source 影響了模擬服務：\n%s\n%s", before, after)
		}
	})
}

func TestLoopbackOnly(t *testing.T) {
	t.Parallel()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("無法列出網路介面：%v", err)
	}
	var external []string
	for _, a := range addresses {
		if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && ipn.IP.To4() != nil && !ipn.IP.IsLinkLocalUnicast() {
			external = append(external, ipn.IP.String())
		}
	}
	if len(external) == 0 {
		t.Skip("本機沒有非回送的 IPv4 位址")
	}
	eachService(t, func(t *testing.T, s service) {
		port := hostURL(t, s.start(t).Source().Endpoint).Port()
		for _, ip := range external {
			if conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, port), 200*time.Millisecond); err == nil {
				conn.Close()
				t.Errorf("非回送位址 %s 可連上，監聽範圍過大", ip)
			}
		}
	})
}

func TestCredentials(t *testing.T) {
	t.Parallel()
	eachService(t, func(t *testing.T, s service) {
		server := s.start(t)
		src := server.Source()
		status := func(headers ...string) int {
			t.Helper()
			res := do(t, src, "GET", s.probe(src), "", headers...)
			if res.err != nil {
				t.Fatal(res.err)
			}
			return res.status
		}
		name := src.APIKeyHeader
		if name == "" {
			name = "Authorization"
		}
		check := func(label string, got, want int) {
			t.Helper()
			if got != want {
				t.Errorf("%s 狀態 = %d，要求 %d", label, got, want)
			}
		}
		check("正確憑證", status(), 200)
		check("沒有憑證", status(name, ""), 401)
		check("錯誤憑證", status(name, "Bearer wrong-synthetic"), 401)
		server.Revoke()
		check("撤銷後", status(), 401)
		check("撤銷後再次", status(), 401)
		server.Restore()
		check("恢復後", status(), 200)
		if got := server.Count(s.op); got != 6 {
			t.Errorf("Count(%s) = %d，被拒的請求也要計入", s.op, got)
		}
		if got := len(server.Requests(s.op)); got != 6 {
			t.Errorf("Requests = %d 筆", got)
		}
	})
}

func TestRevokeKeepsFaults(t *testing.T) {
	t.Parallel()
	eachService(t, func(t *testing.T, s service) {
		server := s.start(t)
		src := server.Source()
		server.Fail(s.op, rudytest.Unavailable(), rudytest.Forbidden())
		server.Revoke()
		var got []int
		for range 2 {
			got = append(got, do(t, src, "GET", s.probe(src), "").status)
		}
		server.Restore()
		for range 3 {
			got = append(got, do(t, src, "GET", s.probe(src), "").status)
		}
		if want := []int{401, 401, 503, 403, 200}; !slices.Equal(got, want) {
			t.Errorf("狀態 = %v，要求 %v（撤銷期間不消耗故障，之後依序套用）", got, want)
		}
	})
}

func TestUnsupportedRequest(t *testing.T) {
	t.Parallel()
	eachService(t, func(t *testing.T, s service) {
		server := s.start(t)
		src := server.Source()
		target := strings.TrimRight(src.Endpoint, "/") + "/rudytest-unknown"
		if s.kind == rudy.SourceCorgi {
			target = strings.TrimRight(src.Endpoint, "/") + "/v1/rudytest-unknown"
		}
		if res := do(t, src, "GET", target, ""); res.status != 404 {
			t.Errorf("未支援的請求 = %d %v", res.status, res.err)
		}
		if server.Count(rudytest.Other) != 1 || len(server.Requests(rudytest.Other)) != 1 {
			t.Errorf("Count(other) = %d", server.Count(rudytest.Other))
		}
	})
}

func TestRequestRecord(t *testing.T) {
	t.Parallel()
	server := rudytest.NewModel(t, rudy.ChatCompletions)
	src := server.Source()
	base := hostURL(t, src.Endpoint)
	origin := base.Scheme + "://" + base.Host
	do(t, src, "GET", src.Endpoint+"/models", "", "X-Synthetic", "first")
	do(t, src, "POST", src.Endpoint+"/chat/completions", `{"model":"rudytest-model","messages":[{"role":"user","content":"hi"}]}`)
	do(t, src, "PUT", origin+"/v1/a%2Fb?q=1%202", "second")

	all := server.Requests()
	var ops []rudytest.Operation
	for _, r := range all {
		ops = append(ops, r.Operation)
	}
	if want := []rudytest.Operation{rudytest.Models, rudytest.Inference, rudytest.Other}; !slices.Equal(ops, want) {
		t.Fatalf("順序 = %v，要求 %v", ops, want)
	}
	if all[0].Method != "GET" || all[0].Header.Get("X-Synthetic") != "first" || !strings.HasSuffix(all[0].Path, "/v1/models") {
		t.Errorf("第一筆 = %s %s %v", all[0].Method, all[0].Path, all[0].Header)
	}
	if all[1].Method != "POST" || !strings.Contains(string(all[1].Body), `"content":"hi"`) {
		t.Errorf("第二筆 = %s %s", all[1].Method, all[1].Body)
	}
	if all[2].Method != "PUT" || all[2].Path != "/v1/a%2Fb?q=1%202" || string(all[2].Body) != "second" {
		t.Errorf("第三筆 = %s %q %q，路徑須為跳脫後且含查詢字串", all[2].Method, all[2].Path, all[2].Body)
	}
	if got := server.Requests(rudytest.Other, rudytest.Models); len(got) != 2 || got[0].Operation != rudytest.Models || got[1].Operation != rudytest.Other {
		t.Errorf("多操作篩選須維持收到順序：%+v", got)
	}

	all[0].Header.Set("X-Synthetic", "changed")
	all[1].Body[0] = 'X'
	again := server.Requests()
	if again[0].Header.Get("X-Synthetic") != "first" || again[1].Body[0] != '{' {
		t.Error("Requests 回傳的不是副本")
	}
	if server.Count(rudytest.Models) != 1 || server.Count(rudytest.Send) != 0 {
		t.Errorf("Count = %d %d", server.Count(rudytest.Models), server.Count(rudytest.Send))
	}
}

func TestClose(t *testing.T) {
	t.Parallel()
	eachService(t, func(t *testing.T, s service) {
		var host string
		t.Run("scope", func(t *testing.T) {
			src := s.start(t).Source()
			host = hostURL(t, src.Endpoint).Host
			if res := do(t, src, "GET", s.probe(src), ""); res.status != 200 {
				t.Fatalf("服務未啟動：%d %v", res.status, res.err)
			}
		})
		if conn, err := net.DialTimeout("tcp", host, time.Second); err == nil {
			conn.Close()
			t.Error("測試結束後服務仍在監聽")
		}
	})
}

func TestCloseUnblocksStall(t *testing.T) {
	t.Parallel()
	eachService(t, func(t *testing.T, s service) {
		done := make(chan response, 1)
		started := time.Now()
		t.Run("scope", func(t *testing.T) {
			server := s.start(t)
			src := server.Source()
			server.Fail(s.op, rudytest.Stall())
			req := newRequest(t, context.Background(), src, "GET", s.probe(src), "")
			go func() { done <- exchange(req) }()
			eventually(t, "停滯的請求送達", func() bool { return server.Count(s.op) == 1 })
		})
		select {
		case res := <-done:
			if res.err == nil {
				t.Errorf("Stall 不應回覆，收到 %d %s", res.status, res.body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("服務關閉後，停滯的請求仍未結束")
		}
		if took := time.Since(started); took > 4*time.Second {
			t.Errorf("關閉耗時 %v", took)
		}
	})
}

// fakeTB 攔截模擬服務對 testing.TB 的失敗回報。
type fakeTB struct {
	testing.TB
	mu       sync.Mutex
	failed   bool
	cleanups []func()
}

func (f *fakeTB) Fail()                 { f.mu.Lock(); defer f.mu.Unlock(); f.failed = true }
func (f *fakeTB) Failed() bool          { f.mu.Lock(); defer f.mu.Unlock(); return f.failed }
func (f *fakeTB) FailNow()              { f.Fail(); runtime.Goexit() }
func (f *fakeTB) Error(...any)          { f.Fail() }
func (f *fakeTB) Errorf(string, ...any) { f.Fail() }
func (f *fakeTB) Fatal(...any)          { f.FailNow() }
func (f *fakeTB) Fatalf(string, ...any) { f.FailNow() }
func (f *fakeTB) Helper()               {}
func (f *fakeTB) Log(...any)            {}
func (f *fakeTB) Logf(string, ...any)   {}
func (f *fakeTB) Cleanup(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, fn)
}

func failsTest(t *testing.T, fn func(testing.TB)) bool {
	f := &fakeTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(f)
	}()
	<-done
	for i := len(f.cleanups) - 1; i >= 0; i-- {
		f.cleanups[i]()
	}
	return f.Failed()
}

func TestMisuseFailsTest(t *testing.T) {
	t.Parallel()
	cancelled := func(tb testing.TB, cancel bool) (*rudytest.Corgi, string) {
		c := rudytest.NewCorgi(tb)
		c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 3}})
		w := newCorgiWire(t, c.Source())
		id := str(w.task("project-1", "misuse-1", true).decoded(t), "task", "id")
		if cancel {
			w.cancel("project-1", id)
		}
		return c, id
	}
	cases := map[string]struct {
		want bool
		fn   func(testing.TB)
	}{
		"模型不支援的協定":     {true, func(tb testing.TB) { rudytest.NewModel(tb, rudy.A2AHTTPJSON) }},
		"模型空白協定":       {true, func(tb testing.TB) { rudytest.NewModel(tb, "") }},
		"Agent 不支援的協定": {true, func(tb testing.TB) { rudytest.NewAgent(tb, rudy.Responses) }},
		"Agent 空白協定":   {true, func(tb testing.TB) { rudytest.NewAgent(tb, "") }},
		"停止不存在的任務":     {true, func(tb testing.TB) { rudytest.NewCorgi(tb).ConfirmStop("task-404", true) }},
		"停止尚未取消的任務": {true, func(tb testing.TB) {
			c, id := cancelled(tb, false)
			c.ConfirmStop(id, false)
		}},
		"對照：停止已取消的任務": {false, func(tb testing.TB) {
			c, id := cancelled(tb, true)
			c.ConfirmStop(id, false)
			c.ConfirmStop(id, true)
		}},
		"對照：支援的協定": {false, func(tb testing.TB) {
			rudytest.NewModel(tb, rudy.Responses)
			rudytest.NewAgent(tb, rudy.A2AJSONRPC)
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := failsTest(t, c.fn); got != c.want {
				t.Errorf("測試失敗 = %v，要求 %v", got, c.want)
			}
		})
	}
}

func TestConcurrentControl(t *testing.T) {
	t.Parallel()
	model := rudytest.NewModel(t, rudy.ChatCompletions)
	agent := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	corgi := rudytest.NewCorgi(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, s := range []*rudytest.Server{model.Server, agent.Server, corgi.Server} {
				s.Source()
				s.Fail(rudytest.Cancel, rudytest.Unavailable())
				s.Revoke()
				s.Restore()
				s.Count(rudytest.Models)
				s.Requests()
			}
			model.Reply(rudytest.ModelReply{Text: "a"})
			agent.Reply(rudytest.TaskReply{})
			agent.SetCard(rudytest.CardSigned)
			agent.SignedSource()
			agent.TaskIDs()
			corgi.Reply(rudytest.CorgiReply{})
			corgi.SetCard(rudytest.CardSigned)
			corgi.Pause()
			corgi.Resume()
			corgi.TaskIDs()
			corgi.Subprojects()
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, s := range []struct {
				src rudy.Source
				url func(rudy.Source) string
			}{{model.Source(), modelProbe}, {agent.Source(), agentProbe}, {corgi.Source(), corgiProbe}} {
				res, err := rawClient.Do(newRequest(t, testCtx(t), s.src, http.MethodGet, s.url(s.src), ""))
				if err == nil {
					res.Body.Close()
				}
			}
		}()
	}
	wg.Wait()
	if model.Count(rudytest.Models) != 8 || agent.Count(rudytest.Card) != 8 || corgi.Count(rudytest.ListAgents) != 8 {
		t.Errorf("並行計數 = %d %d %d", model.Count(rudytest.Models), agent.Count(rudytest.Card), corgi.Count(rudytest.ListAgents))
	}
}

// 排定 n 個故障，並行的請求恰好有 n 個失敗。
func TestConcurrentFaultQueue(t *testing.T) {
	t.Parallel()
	server := rudytest.NewModel(t, rudy.ChatCompletions)
	src := server.Source()
	faults := make([]rudytest.Fault, 7)
	for i := range faults {
		faults[i] = rudytest.Unavailable()
	}
	server.Fail(rudytest.Models, faults...)
	var mu sync.Mutex
	got := map[int]int{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := rawClient.Do(newRequest(t, testCtx(t), src, "GET", src.Endpoint+"/models", ""))
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			mu.Lock()
			defer mu.Unlock()
			got[res.StatusCode]++
		}()
	}
	wg.Wait()
	if got[503] != 7 || got[200] != 13 || server.Count(rudytest.Models) != 20 {
		t.Errorf("狀態分布 = %v，Count = %d", got, server.Count(rudytest.Models))
	}
}
