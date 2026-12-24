package rudytest_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

const (
	receiptURI   = "https://corgi.internal/ext/receipt/v1"
	resourcesURI = "https://corgi.internal/ext/resources/v1"
	recoveryURI  = "https://corgi.internal/ext/recovery/v1"
	stopURI      = "https://corgi.internal/ext/stop/v1"
	usageURI     = "https://corgi.internal/ext/usage/v1"
	parent       = "project-1"
)

func wantProblem(t testing.TB, res response, status int) {
	t.Helper()
	if res.status != status || !strings.HasPrefix(res.header.Get("Content-Type"), "application/problem+json") {
		t.Errorf("錯誤 = %d %q %s，要求 %d problem+json", res.status, res.header.Get("Content-Type"), res.body, status)
		return
	}
	body := object(t, res.body)
	if got, _ := body["status"].(json.Number); got.String() != strconv.Itoa(status) || str(body, "title") == "" {
		t.Errorf("problem+json = %s", res.body)
	}
}

// wantReason 核對 A2A 的 google.rpc.Status。
func wantReason(t testing.TB, res response, status int, reason string) {
	t.Helper()
	ok := res.status == status || status == 0 && res.status/100 == 4
	if !ok || strings.HasPrefix(res.header.Get("Content-Type"), "application/problem+json") {
		t.Errorf("錯誤 = %d %q %s", res.status, res.header.Get("Content-Type"), res.body)
		return
	}
	if got := reasons(t, res.body); got == "" || !strings.Contains(strings.ToLower(got), strings.ToLower(reason)) {
		t.Errorf("details[].reason = %q，要求 %q：%s", got, reason, res.body)
	}
}

func (r response) decoded(t testing.TB) map[string]any {
	t.Helper()
	if r.err != nil || r.status/100 != 2 {
		t.Fatalf("回應 = %d %s %v", r.status, r.body, r.err)
	}
	return object(t, r.body)
}

type corgiWire struct {
	t   testing.TB
	src rudy.Source
}

func newCorgiWire(t testing.TB, src rudy.Source) corgiWire { return corgiWire{t, src} }

func (w corgiWire) base() string { return strings.TrimRight(w.src.Endpoint, "/") + "/v1" }
func (w corgiWire) project(id string) string {
	return w.base() + "/projects/" + id
}
func (w corgiWire) agent(id string) string { return w.project(id) + "/agents/summary" }
func (w corgiWire) card(id string) string  { return w.agent(id) + "/.well-known/agent-card.json" }

var a2aHeader = []string{"A2A-Version", "1.0", "A2A-Extensions", receiptURI + ", " + resourcesURI, "Content-Type", "application/a2a+json"}

func (w corgiWire) checked(res response) response {
	w.t.Helper()
	// 名片只是宣告能力，任務須經協商才附用量。
	if strings.Contains(string(res.body), "ext/usage") && !strings.Contains(string(res.body), `"supportedInterfaces"`) {
		w.t.Errorf("未協商時不得附 usage/v1：%s", res.body)
	}
	return res
}

// do 送出請求，headers 覆蓋預設的 A2A 標頭。
func (w corgiWire) do(method, target, body string, headers ...string) response {
	w.t.Helper()
	return w.checked(do(w.t, w.src, method, target, body, append(slices.Clone(a2aHeader), headers...)...))
}

func (w corgiWire) stream(target, body string) sse {
	w.t.Helper()
	got := stream(w.t, w.src, "POST", target, body, a2aHeader...)
	if strings.Contains(strings.Join(got.events, "\n"), "ext/usage") {
		w.t.Errorf("未協商時不得附 usage/v1：%v", got.events)
	}
	return got
}

func message(id, text string, immediate bool) string {
	raw, _ := json.Marshal(map[string]any{
		"message":       map[string]any{"messageId": id, "role": "ROLE_USER", "parts": []any{map[string]any{"data": map[string]any{"text": text}}}},
		"configuration": map[string]any{"returnImmediately": immediate},
	})
	return string(raw)
}

func (w corgiWire) send(project, body string, headers ...string) response {
	w.t.Helper()
	return w.do("POST", w.agent(project)+"/http/v1/message:send", body, headers...)
}

func (w corgiWire) task(project, id string, immediate bool) response {
	w.t.Helper()
	return w.send(project, message(id, "合成", immediate))
}

func (w corgiWire) get(project, id string, headers ...string) response {
	w.t.Helper()
	return w.do("GET", w.agent(project)+"/http/v1/tasks/"+id, "", headers...)
}

func (w corgiWire) cancel(project, id string) response {
	w.t.Helper()
	return w.do("POST", w.agent(project)+"/http/v1/tasks/"+id+":cancel", "{}")
}

func (w corgiWire) subscribe(project, id string) sse {
	w.t.Helper()
	return w.stream(w.agent(project)+"/http/v1/tasks/"+id+":subscribe", "{}")
}

func (w corgiWire) lookup(messageID string) response {
	w.t.Helper()
	return w.do("GET", w.agent(parent)+"/http/v1/tasks?pageSize=1", "",
		"A2A-Extensions", recoveryURI, "Corgi-Message-Id", base64.RawURLEncoding.EncodeToString([]byte(messageID)))
}

// sent 送件並回傳任務。
func (w corgiWire) sent(id string, immediate bool) map[string]any {
	w.t.Helper()
	task, _ := w.task(parent, id, immediate).decoded(w.t)["task"].(map[string]any)
	if task == nil {
		w.t.Fatal("送件回覆沒有 task")
	}
	return task
}

func (w corgiWire) state(id string) string {
	w.t.Helper()
	return str(w.get(parent, id).decoded(w.t), "status", "state")
}

func (w corgiWire) states(id string, n int) []string {
	w.t.Helper()
	var out []string
	for range n {
		out = append(out, w.state(id))
	}
	return out
}

// wantEarly 核對串流或訂閱在送出事件前失敗。status 為 0 時接受任何 4xx。
func (w corgiWire) wantEarly(target, body string, status int, reason string) {
	w.t.Helper()
	earlyFailure(w.t, w.src, target, body, a2aHeader, func(accept string, res response, event bool) {
		w.t.Helper()
		if !event {
			wantReason(w.t, w.checked(res), status, reason)
		} else if got := reasons(w.t, res.body); got == "" || !strings.Contains(strings.ToLower(got), strings.ToLower(reason)) {
			w.t.Errorf("Accept %q 錯誤事件 = %s，要求 %q", accept, res.body, reason)
		}
	})
}

type rawArtifacts []struct {
	Parts []map[string]json.RawMessage `json:"parts"`
}

// outputs 取出查件回覆中各 data 的原始位元組。
func outputs(t testing.TB, raw []byte) []string {
	t.Helper()
	var task struct {
		Artifacts rawArtifacts `json:"artifacts"`
		Task      *struct {
			Artifacts rawArtifacts `json:"artifacts"`
		} `json:"task"`
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	if task.Task != nil {
		task.Artifacts = task.Task.Artifacts
	}
	var out []string
	for _, a := range task.Artifacts {
		for _, p := range a.Parts {
			if data, ok := p["data"]; ok {
				out = append(out, string(data))
			} else {
				t.Errorf("成果應為單一 JSON 資料：%v", p)
			}
		}
	}
	return out
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func TestCorgiDirectory(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	list := func(etag string) response {
		t.Helper()
		return w.do("GET", w.project(parent)+"/agents", "", "If-None-Match", etag)
	}
	first := list("")
	body := first.decoded(t)
	etag := first.header.Get("ETag")
	item := dig(body, "items", 0)
	a2a := str(item, "a2aHttpUrl")
	if etag == "" || dig(body, "items", 1) != nil || str(item, "alias") != "summary" || str(item, "status") != "available" || str(item, "cardUrl") != w.card(parent) || a2a != w.agent(parent)+"/http" || str(body, "nextCursor") != "" {
		t.Errorf("目錄 = %s ETag=%q", first.body, etag)
	}
	if again := list(etag); again.status != 304 || len(again.body) != 0 {
		t.Errorf("條件查詢 = %d %s", again.status, again.body)
	}
	one := w.do("GET", w.agent(parent), "").decoded(t)
	if str(one, "alias") != "summary" || str(one, "status") != "available" || str(one, "cardUrl") != w.card(parent) {
		t.Errorf("單一別名 = %v", one)
	}
	if res := w.do("GET", w.project(parent)+"/agents/other", ""); res.status != 404 {
		t.Errorf("不存在的別名 = %d", res.status)
	}

	// 名片
	card := func() response { t.Helper(); return w.do("GET", w.card(parent), "") }
	signed := card().decoded(t)
	binding := false
	interfaces, _ := signed["supportedInterfaces"].([]any)
	for _, i := range interfaces {
		binding = binding || str(i, "protocolBinding") == "HTTP+JSON" && str(i, "url") == w.agent(parent)+"/http/v1" && str(i, "protocolVersion") == "1.0"
	}
	extensions := map[string]any{}
	list2, _ := dig(signed, "capabilities", "extensions").([]any)
	for _, e := range list2 {
		extensions[str(e, "uri")] = e
	}
	if !binding || dig(signed, "capabilities", "streaming") != true || dig(signed, "signatures", 0) == nil {
		t.Errorf("名片 = %v", signed)
	}
	if extensions[receiptURI] == nil || extensions[usageURI] == nil || dig(extensions[recoveryURI], "params", "lookupByMessageId") != true || str(extensions[recoveryURI], "params", "retention") != "taskLifetime" {
		t.Errorf("名片擴充 = %v", extensions)
	}
	if res := w.do("GET", w.card(parent), "", "Authorization", ""); res.status != 401 {
		t.Errorf("未帶憑證的名片 = %d", res.status)
	}
	c.SetCard(rudytest.CardUnsigned)
	if dig(card().decoded(t), "signatures", 0) != nil {
		t.Error("CardUnsigned 仍有簽章")
	}
	c.SetCard(rudytest.CardTampered)
	if dig(card().decoded(t), "signatures", 0) == nil {
		t.Error("CardTampered 應保留簽章")
	}
	c.SetCard(rudytest.CardSigned)

	c.Pause()
	paused := list(etag)
	pausedTag := paused.header.Get("ETag")
	if paused.status != 200 || str(paused.decoded(t), "items", 0, "status") != "paused" || pausedTag == etag {
		t.Errorf("暫停後目錄 = %d %s", paused.status, paused.body)
	}
	if str(w.do("GET", w.agent(parent), "").decoded(t), "status") != "paused" {
		t.Error("暫停後單一別名不是 paused")
	}
	if res := card(); res.status != 404 {
		t.Errorf("暫停後名片 = %d", res.status)
	}
	c.Resume()
	resumed := list(pausedTag)
	if resumed.status != 200 || str(resumed.decoded(t), "items", 0, "status") != "available" || card().status != 200 {
		t.Errorf("恢復後 = %d %s", resumed.status, resumed.body)
	}
}

func TestCorgiKeys(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	target := w.base() + "/.well-known/jwks.json"
	check := func(label string, headers ...string) {
		t.Helper()
		key := dig(w.do("GET", target, "", headers...).decoded(t), "keys", 0)
		if str(key, "kty") != "OKP" || str(key, "crv") != "Ed25519" || str(key, "kid") == "" || str(key, "x") == "" || str(key, "d") != "" {
			t.Errorf("%s 公鑰 = %v", label, key)
		}
	}
	check("正常")
	check("沒有憑證", "Authorization", "")
	check("錯誤憑證", "Authorization", "Bearer wrong-synthetic")
	c.Revoke()
	check("撤銷後")
	if c.Count(rudytest.Keys) != 4 {
		t.Errorf("Count = %d", c.Count(rudytest.Keys))
	}
}

func TestCorgiStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		immediate bool
		working   int
		first     string
		queries   []string
	}{
		{true, 0, submitted, []string{completed, completed}},
		{true, 2, submitted, []string{working, working, completed}},
		{false, 0, completed, []string{completed}},
		{false, 2, working, []string{working, working, completed}},
	} {
		t.Run(fmt.Sprintf("immediate=%v,working=%d", tc.immediate, tc.working), func(t *testing.T) {
			t.Parallel()
			c := rudytest.NewCorgi(t)
			w := newCorgiWire(t, c.Source())
			c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: tc.working}})
			task := w.sent("m1", tc.immediate)
			id := str(task, "id")
			if got := str(task, "status", "state"); got != tc.first || id == "" || !slices.Equal(c.TaskIDs(), []string{id}) {
				t.Fatalf("送件 = %s %q %v", got, id, c.TaskIDs())
			}
			if done := tc.first == completed; (task["artifacts"] != nil) != done || (dig(task, "metadata", receiptURI) != nil) != done {
				t.Errorf("只有完成的任務帶成果與回條：%v", task)
			}
			for i, want := range tc.queries {
				got := w.get(parent, id).decoded(t)
				done := want == completed
				if str(got, "status", "state") != want || str(got, "id") != id || (got["artifacts"] != nil) != done || (dig(got, "metadata", receiptURI) != nil) != done {
					t.Errorf("第 %d 次查件 = %v，要求 %s", i+1, got, want)
				}
			}
		})
	}
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		c := rudytest.NewCorgi(t)
		w := newCorgiWire(t, c.Source())
		c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{State: failed, Text: "不應出現"}})
		id := str(w.sent("m1", true), "id")
		got := w.get(parent, id).decoded(t)
		if str(got, "status", "state") != failed || got["artifacts"] != nil {
			t.Errorf("失敗任務 = %v", got)
		}
		if state := str(w.sent("m2", false), "status", "state"); state != completed {
			t.Errorf("Reply 用完後 = %s", state)
		}
	})
}

func TestCorgiResultAndReceipt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		reply rudytest.TaskReply
		want  string
	}{
		"default":   {rudytest.TaskReply{}, `{"text":"ok"}`},
		"text":      {rudytest.TaskReply{Text: "摘要"}, `{"text":"摘要"}`},
		"canonical": {rudytest.TaskReply{Data: json.RawMessage(`{ "b": 1, "a": { "z": "值", "y": 12345678901234567890 }, "c": [ 3, 2 ] }`)}, `{"a":{"y":12345678901234567890,"z":"值"},"b":1,"c":[3,2]}`},
		"data_wins": {rudytest.TaskReply{Text: "不送", Data: json.RawMessage(`{"k":true}`)}, `{"k":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, state := range []rudytest.ReceiptState{rudytest.ReceiptValid, rudytest.ReceiptMissing, rudytest.ReceiptTampered} {
				c := rudytest.NewCorgi(t)
				w := newCorgiWire(t, c.Source())
				c.Reply(rudytest.CorgiReply{TaskReply: tc.reply, Receipt: state})
				sent := w.task(parent, "m1", false)
				id := str(sent.decoded(t), "task", "id")
				for label, res := range map[string]response{"送件": sent, "查件": w.get(parent, id)} {
					if got := outputs(t, res.body); !slices.Equal(got, []string{tc.want}) {
						t.Errorf("%s成果 = %q，要求 %q", label, got, tc.want)
					}
					value := res.decoded(t)
					if nested, ok := value["task"].(map[string]any); ok {
						value = nested
					}
					receipt, _ := dig(value, "metadata", receiptURI).(map[string]any)
					if state == rudytest.ReceiptMissing {
						if receipt != nil {
							t.Errorf("ReceiptMissing 仍有回條：%v", receipt)
						}
						continue
					}
					for _, field := range []string{"receiptId", "taskId", "attemptId", "agentId", "issuedAt", "outputSha256", "jws"} {
						if str(receipt, field) == "" {
							t.Errorf("%s回條缺少 %s：%v", label, field, receipt)
						}
					}
					if str(receipt, "taskId") != id || len(strings.Split(str(receipt, "jws"), ".")) != 3 {
						t.Errorf("回條 = %v", receipt)
					}
					if match := str(receipt, "outputSha256") == digest(tc.want); match != (state == rudytest.ReceiptValid) {
						t.Errorf("狀態 %d：outputSha256 相符 = %v", state, match)
					}
				}
				// 未協商回條擴充時不附回條。
				for _, header := range []string{"", resourcesURI} {
					if res := w.get(parent, id, "A2A-Extensions", header); dig(res.decoded(t), "metadata", receiptURI) != nil {
						t.Errorf("未協商仍附回條：%s", res.body)
					}
				}
				plain := w.send(parent, message("m2", "合成", false), "A2A-Extensions", "")
				if dig(plain.decoded(t), "task", "metadata", receiptURI) != nil {
					t.Errorf("未協商的送件仍附回條：%s", plain.body)
				}
			}
		})
	}
}

func TestCorgiIdempotency(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	reply := func(text string) rudytest.CorgiReply {
		return rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Text: text}}
	}
	c.Reply(reply("A"), reply("B"), reply("C"))
	text := func(res response) string {
		t.Helper()
		return str(res.decoded(t), "task", "artifacts", 0, "parts", 0, "data", "text")
	}
	id := func(res response) string { t.Helper(); return str(res.decoded(t), "task", "id") }

	first := w.send(parent, message("m1", "內容", false))
	replay := w.send(parent, message("m1", "內容", false))
	if id(replay) != id(first) || text(replay) != "A" || len(c.TaskIDs()) != 1 {
		t.Errorf("重送 = %s %s %v", id(replay), text(replay), c.TaskIDs())
	}
	if got := text(w.send(parent, message("m2", "內容", false))); got != "B" {
		t.Errorf("重送不得使用排定的結果：%s", got)
	}
	conflict := w.send(parent, message("m1", "不同內容", false))
	wantReason(t, conflict, 400, "idempotency_conflict")
	w.wantEarly(w.agent(parent)+"/http/v1/message:stream", message("m1", "不同內容", false), 400, "idempotency_conflict")
	if len(c.TaskIDs()) != 2 {
		t.Errorf("衝突建立了任務：%v", c.TaskIDs())
	}
	if got := text(w.send(parent, message("m3", "內容", false))); got != "C" {
		t.Errorf("衝突不得消耗 Reply：%s", got)
	}

	c.Fail(rudytest.Send, rudytest.LoseResponse())
	if res := w.send(parent, message("m4", "內容", false)); res.err == nil {
		t.Fatalf("LoseResponse = %d", res.status)
	}
	ids := c.TaskIDs()
	if len(ids) != 4 || id(w.send(parent, message("m4", "內容", false))) != ids[3] || len(c.TaskIDs()) != 4 {
		t.Errorf("回應遺失後重送須沿用原任務：%v → %v", ids, c.TaskIDs())
	}
	c.TaskIDs()[0] = "changed"
	if c.TaskIDs()[0] == "changed" {
		t.Error("TaskIDs 回傳的不是副本")
	}
	if c.Count(rudytest.Send) != 7 || c.Count(rudytest.Stream) != 5 {
		t.Errorf("Count = %d %d", c.Count(rudytest.Send), c.Count(rudytest.Stream))
	}
}

func TestCorgiPause(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 9}})
	id := str(w.sent("m1", true), "id")
	c.Pause()
	wantReason(t, w.task(parent, "m2", true), 0, "")
	w.wantEarly(w.agent(parent)+"/http/v1/message:stream", message("m3", "合成", false), 0, "")
	if len(c.TaskIDs()) != 1 {
		t.Errorf("暫停中建立了任務：%v", c.TaskIDs())
	}
	if state := w.state(id); state != working {
		t.Errorf("暫停中查件 = %s", state)
	}
	if res := w.lookup("m1"); res.header.Get("Corgi-Lookup") != "found" || str(res.decoded(t), "tasks", 0, "id") != id {
		t.Errorf("暫停中查回 = %d %s", res.status, res.body)
	}
	if got := str(w.cancel(parent, id).decoded(t), "status", "state"); got != canceled {
		t.Errorf("暫停中取消 = %s", got)
	}
	c.Resume()
	if w.sent("m2", true); len(c.TaskIDs()) != 2 {
		t.Errorf("恢復後 = %v", c.TaskIDs())
	}
}

func TestCorgiLookup(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	const messageID = "訊息/1 ＋?"
	lookup := func(messageID, want string) map[string]any {
		t.Helper()
		res := w.lookup(messageID)
		body := res.decoded(t)
		tasks, isList := body["tasks"].([]any)
		if res.header.Get("Corgi-Lookup") != want || !isList || len(tasks) != map[string]int{"found": 1, "unknown": 0}[want] {
			t.Errorf("查回 = %q %s，要求 %s", res.header.Get("Corgi-Lookup"), res.body, want)
		}
		if !strings.Contains(strings.Join(res.header.Values("A2A-Extensions"), ","), recoveryURI) {
			t.Errorf("未回顯擴充：%v", res.header)
		}
		task, _ := dig(body, "tasks", 0).(map[string]any)
		return task
	}
	lookup(messageID, "unknown")
	id := str(w.sent(messageID, true), "id")
	if got := str(lookup(messageID, "found"), "id"); got != id {
		t.Errorf("查回 %q，要求 %q", got, id)
	}
	c.Fail(rudytest.Send, rudytest.LoseResponse(), rudytest.Disconnect())
	w.task(parent, "lost", true)
	ids := c.TaskIDs()
	if len(ids) != 2 || str(lookup("lost", "found"), "id") != ids[1] {
		t.Errorf("回應遺失後查回：%v", ids)
	}
	w.task(parent, "never", true)
	lookup("never", "unknown")
	if c.Count(rudytest.Lookup) != 4 || c.Count(rudytest.Get) != 0 {
		t.Errorf("Count = %d %d", c.Count(rudytest.Lookup), c.Count(rudytest.Get))
	}
	bad := w.do("GET", w.agent(parent)+"/http/v1/tasks?pageSize=1", "", "A2A-Extensions", recoveryURI, "Corgi-Message-Id", "%%%")
	wantProblem(t, bad, 400)

	// 查回不算查件，不推進執行中次數。
	c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 1}})
	id = str(w.sent("running", true), "id")
	lookup("running", "found")
	lookup("running", "found")
	if got := w.states(id, 2); !slices.Equal(got, []string{working, completed}) {
		t.Errorf("查回後查件進度 = %v", got)
	}
}

func TestCorgiTaskErrors(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	wantReason(t, w.get(parent, "task-404"), 404, "TASK_NOT_FOUND")
	wantReason(t, w.cancel(parent, "task-404"), 404, "TASK_NOT_FOUND")
	subscribe := func(id string) string { return w.agent(parent) + "/http/v1/tasks/" + id + ":subscribe" }
	w.wantEarly(subscribe("task-404"), "{}", 404, "TASK_NOT_FOUND")
	id := str(w.sent("done", false), "id")
	wantReason(t, w.cancel(parent, id), 0, "TASK_NOT_CANCELABLE")
	if state := w.state(id); state != completed {
		t.Errorf("取消失敗後 = %s", state)
	}
	c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 9}})
	other := str(w.sent("running", true), "id")
	if got := str(w.cancel(parent, other).decoded(t), "status", "state"); got != canceled {
		t.Fatalf("取消 = %s", got)
	}
	wantReason(t, w.cancel(parent, other), 0, "TASK_NOT_CANCELABLE")
	// 已結束的任務無法訂閱。
	w.wantEarly(subscribe(id), "{}", 0, "")
	w.wantEarly(subscribe(other), "{}", 0, "")
}

func TestCorgiStop(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 9}})
	id := str(w.sent("m1", true), "id")
	if dig(w.get(parent, id).decoded(t), "metadata", stopURI) != nil {
		t.Error("取消前已有停止紀錄")
	}
	cancelled := w.cancel(parent, id).decoded(t)
	if str(cancelled, "status", "state") != canceled || cancelled["artifacts"] != nil {
		t.Errorf("取消 = %v", cancelled)
	}
	evidence := func(keys ...string) {
		t.Helper()
		for label, task := range map[string]any{"查件": w.get(parent, id).decoded(t), "查回": dig(w.lookup("m1").decoded(t), "tasks", 0)} {
			stop, _ := dig(task, "metadata", stopURI).(map[string]any)
			if str(stop, "taskId") != id || str(stop, "attemptId") == "" || str(stop, "agentId") == "" {
				t.Errorf("%s停止紀錄 = %v", label, stop)
				continue
			}
			var previous int64
			for _, key := range []string{"canceledAtMs", "stoppedAtMs", "releasedAtMs"} {
				value, present := stop[key].(json.Number)
				if present != slices.Contains(keys, key) {
					t.Errorf("%s：%s 存在 = %v，要求 %v", label, key, present, slices.Contains(keys, key))
					continue
				}
				if !present {
					continue
				}
				at, err := value.Int64()
				if err != nil || at <= 0 || at < previous || at > time.Now().UnixMilli() {
					t.Errorf("%s：%s = %v（前一項 %d）", label, key, value, previous)
				}
				previous = at
			}
		}
	}
	evidence("canceledAtMs")
	c.ConfirmStop(id, false)
	evidence("canceledAtMs", "stoppedAtMs")
	c.ConfirmStop(id, true)
	evidence("canceledAtMs", "stoppedAtMs", "releasedAtMs")
}

func TestCorgiStream(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	shape := a2aWire{t, rudy.Source{Protocol: rudy.A2AHTTPJSON}}.shape
	open := func(id string) sse {
		t.Helper()
		return w.stream(w.agent(parent)+"/http/v1/message:stream", message(id, "合成", false))
	}
	want := []string{"task", working, "artifact", completed}

	c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 5, Data: json.RawMessage(`{"b":2,"a":1}`)}})
	got := open("m1")
	if s := shape(got.events); got.status != 200 || got.err != nil || !slices.Equal(s, want) {
		t.Fatalf("事件序列 = %d %v %v", got.status, s, got.err)
	}
	if !strings.Contains(got.events[2], `"data":{"a":1,"b":2}`) {
		t.Errorf("串流成果 = %s", got.events[2])
	}
	last := object(t, []byte(got.events[3]))
	if str(last, "statusUpdate", "metadata", receiptURI, "outputSha256") != digest(`{"a":1,"b":2}`) {
		t.Errorf("串流最後狀態的回條 = %s", got.events[3])
	}
	ids := c.TaskIDs()
	if len(ids) != 1 || w.state(ids[0]) != completed {
		t.Errorf("串流送完後查件：%v", ids)
	}

	c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{State: failed}})
	if s := shape(open("m2").events); !slices.Equal(s, []string{"task", working, failed}) {
		t.Errorf("失敗任務序列 = %v", s)
	}

	c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 3}})
	id := str(w.sent("m3", true), "id")
	if events := w.subscribe(parent, id); events.err != nil || !slices.Equal(shape(events.events), want) {
		t.Errorf("訂閱序列 = %v %v", events.events, events.err)
	}
	if state := w.state(id); state != completed {
		t.Errorf("訂閱送完後 = %s", state)
	}

	// 第 4 個事件是最後狀態。在它之前中斷不改變查件進度。
	for _, n := range []int{-1, 0, 1, 3, 4, 99} {
		c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 1}})
		c.Fail(rudytest.Stream, rudytest.Interrupt(n))
		events := open("cut-" + strconv.Itoa(n))
		if events.status != 200 || len(events.events) != max(0, min(n, 4)) || events.err == nil {
			t.Errorf("Interrupt(%d) = %d，事件 %d，%v", n, events.status, len(events.events), events.err)
		}
		ids := c.TaskIDs()
		progress := []string{working, completed}
		if n >= 4 {
			progress = []string{completed, completed}
		}
		if states := w.states(ids[len(ids)-1], 2); !slices.Equal(states, progress) {
			t.Errorf("Interrupt(%d) 後進度 = %v", n, states)
		}
	}
}

func TestCorgiSubprojects(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	collection := w.project(parent) + "/subprojects"
	create := func(external, name, key string) response {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"externalProjectId": external, "name": name})
		return w.do("POST", collection, string(raw), "Idempotency-Key", key, "Content-Type", "application/json")
	}
	list := func(query string) []any {
		t.Helper()
		items, ok := w.do("GET", collection+query, "").decoded(t)["subprojects"].([]any)
		if !ok {
			t.Error("子專案列表沒有 subprojects 陣列")
		}
		return items
	}
	if got := list(""); len(got) != 0 {
		t.Errorf("初始列表 = %v", got)
	}
	first := create("ws-1", "合成工作區", "key-1").decoded(t)
	id := str(first, "id")
	if id == "" || id == parent || str(first, "parentProjectId") != parent || str(first, "externalProjectId") != "ws-1" || str(first, "name") != "合成工作區" {
		t.Fatalf("建立 = %v", first)
	}
	if again := create("ws-1", "合成工作區", "key-1").decoded(t); str(again, "id") != id {
		t.Errorf("同鍵同內容 = %v", again)
	}
	wantProblem(t, create("ws-1", "改名", "key-1"), 409)
	wantProblem(t, create("ws-9", "合成工作區", "key-1"), 409)
	create("ws-1", "合成工作區", "key-other")
	want := []rudytest.Subproject{{ProjectID: id, ExternalProjectID: "ws-1", Name: "合成工作區"}}
	if got := c.Subprojects(); !slices.Equal(got, want) {
		t.Fatalf("Subprojects = %+v（須依鍵與外部識別碼防重）", got)
	}
	c.Subprojects()[0].Name = "changed"
	if c.Subprojects()[0].Name != "合成工作區" {
		t.Error("Subprojects 回傳的不是副本")
	}
	if got := list("?externalProjectId=ws-1"); len(got) != 1 || str(got[0], "id") != id {
		t.Errorf("依外部識別碼查找 = %v", got)
	}
	if got := list("?externalProjectId=ws-none"); len(got) != 0 {
		t.Errorf("查無 = %v", got)
	}
	if got := w.do("GET", collection+"/"+id, "").decoded(t); str(got, "id") != id || str(got, "externalProjectId") != "ws-1" {
		t.Errorf("查詢子專案 = %v", got)
	}
	wantProblem(t, w.do("GET", collection+"/project-404", ""), 404)

	one := w.do("GET", w.agent(id), "").decoded(t)
	if str(one, "cardUrl") != w.card(id) || str(one, "status") != "available" {
		t.Errorf("子專案別名 = %v", one)
	}
	if res := w.do("GET", w.card(id), ""); res.status != 200 {
		t.Errorf("子專案名片 = %d", res.status)
	}
	res := w.task(id, "child-1", false)
	task := str(res.decoded(t), "task", "id")
	if str(res.decoded(t), "task", "status", "state") != completed || dig(res.decoded(t), "task", "metadata", receiptURI) == nil {
		t.Errorf("子專案送件 = %s", res.body)
	}
	if got := w.get(id, task).decoded(t); str(got, "id") != task {
		t.Errorf("子專案查件 = %v", got)
	}

	c.Fail(rudytest.CreateSubproject, rudytest.Disconnect(), rudytest.Unavailable(), rudytest.Malformed(), rudytest.Forbidden(), rudytest.RateLimited(0))
	for range 5 {
		create("ws-2", "第二", "key-2")
	}
	if len(c.Subprojects()) != 1 {
		t.Errorf("未處理的請求建立了子專案：%+v", c.Subprojects())
	}
	c.Fail(rudytest.CreateSubproject, rudytest.LoseResponse())
	if res := create("ws-2", "第二", "key-2"); res.err == nil {
		t.Errorf("LoseResponse = %d", res.status)
	}
	all := c.Subprojects()
	if len(all) != 2 || all[0].ProjectID != id || all[1].ExternalProjectID != "ws-2" {
		t.Fatalf("回應遺失的子專案須已建立並依建立順序：%+v", all)
	}
	if got := create("ws-2", "第二", "key-2").decoded(t); str(got, "id") != all[1].ProjectID || len(c.Subprojects()) != 2 {
		t.Errorf("同鍵查回 = %v", got)
	}
}

// 每種操作各自分類、各自套用故障。
func TestCorgiOperations(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	running := rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 99}}
	c.Reply(running, running)
	toCancel := str(w.sent("cancel-me", true), "id")
	toSubscribe := str(w.sent("subscribe-me", true), "id")
	collection := w.project(parent) + "/subprojects"
	child := str(w.do("POST", collection, `{"externalProjectId":"ws","name":"n"}`, "Idempotency-Key", "k").decoded(t), "id")
	plain := func(method, target, body string, headers ...string) func() int {
		return func() int { t.Helper(); return w.do(method, target, body, headers...).status }
	}
	base := w.agent(parent) + "/http/v1"
	calls := map[rudytest.Operation]func() int{
		rudytest.Card:             plain("GET", w.card(parent), ""),
		rudytest.Send:             plain("POST", base+"/message:send", message("op-send", "合成", false)),
		rudytest.Stream:           plain("POST", base+"/message:stream", message("op-stream", "合成", false)),
		rudytest.Get:              plain("GET", base+"/tasks/"+toCancel, ""),
		rudytest.Lookup:           func() int { t.Helper(); return w.lookup("cancel-me").status },
		rudytest.Cancel:           plain("POST", base+"/tasks/"+toCancel+":cancel", "{}"),
		rudytest.Subscribe:        plain("POST", base+"/tasks/"+toSubscribe+":subscribe", "{}"),
		rudytest.ListAgents:       plain("GET", w.project(parent)+"/agents", ""),
		rudytest.GetAgent:         plain("GET", w.agent(parent), ""),
		rudytest.Keys:             plain("GET", w.base()+"/.well-known/jwks.json", ""),
		rudytest.ListSubprojects:  plain("GET", collection, ""),
		rudytest.GetSubproject:    plain("GET", collection+"/"+child, ""),
		rudytest.CreateSubproject: plain("POST", collection, `{"externalProjectId":"ws2","name":"n"}`, "Idempotency-Key", "k2"),
	}
	for op, call := range calls {
		t.Run(string(op), func(t *testing.T) {
			before, total := c.Count(op), len(c.Requests())
			c.Fail(op, rudytest.Unavailable(), rudytest.Unauthorized(), rudytest.Forbidden(), rudytest.RateLimited(1500*time.Millisecond))
			if res := w.do("GET", w.base()+"/unknown", ""); res.status != 404 {
				t.Errorf("未支援的請求 = %d", res.status)
			}
			var got []int
			for range 5 {
				got = append(got, call())
			}
			if len(got) == 5 && (!slices.Equal(got[:4], []int{503, 401, 403, 429}) || got[4]/100 != 2) {
				t.Errorf("狀態 = %v", got)
			}
			if c.Count(op)-before != 5 || len(c.Requests())-total != 6 {
				t.Errorf("Count 增加 %d，總請求增加 %d", c.Count(op)-before, len(c.Requests())-total)
			}
		})
	}
	// 上面逐一驗證了狀態碼，這裡核對本文。
	for _, f := range []struct {
		fault  rudytest.Fault
		status int
	}{{rudytest.Unavailable(), 503}, {rudytest.Unauthorized(), 401}, {rudytest.Forbidden(), 403}, {rudytest.RateLimited(0), 429}} {
		for _, target := range []struct {
			op     rudytest.Operation
			method string
			url    string
			body   string
		}{
			{rudytest.Send, "POST", base + "/message:send", message("body", "合成", false)},
			{rudytest.Stream, "POST", base + "/message:stream", message("body2", "合成", false)},
			{rudytest.Get, "GET", base + "/tasks/" + toSubscribe, ""},
			{rudytest.ListSubprojects, "GET", collection, ""},
		} {
			c.Fail(target.op, f.fault)
			wantProblem(t, w.do(target.method, target.url, target.body), f.status)
		}
	}
	res := w.do("GET", base+"/tasks/"+toSubscribe, "", "Authorization", "Bearer wrong-synthetic")
	wantProblem(t, res, 401)
}

func TestCorgiConcurrent(t *testing.T) {
	t.Parallel()
	c := rudytest.NewCorgi(t)
	w := newCorgiWire(t, c.Source())
	var mu sync.Mutex
	tasks, children := map[string]bool{}, map[string]bool{}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run := func(method, target, body string, headers ...string) map[string]any {
				req := newRequest(t, testCtx(t), c.Source(), method, target, body, append(slices.Clone(a2aHeader), headers...)...)
				res := exchange(req)
				var out map[string]any
				if res.err != nil || res.status/100 != 2 || json.Unmarshal(res.body, &out) != nil {
					t.Errorf("並行請求 = %d %s %v", res.status, res.body, res.err)
				}
				return out
			}
			same := run("POST", w.agent(parent)+"/http/v1/message:send", message("same", "合成", false))
			own := run("POST", w.agent(parent)+"/http/v1/message:send", message("own-"+strconv.Itoa(i), "合成", false))
			child := run("POST", w.project(parent)+"/subprojects", `{"externalProjectId":"ws","name":"n"}`, "Idempotency-Key", "k")
			mu.Lock()
			defer mu.Unlock()
			tasks[str(same, "task", "id")], tasks[str(own, "task", "id")] = true, true
			children[str(child, "id")] = true
		}()
	}
	wg.Wait()
	if len(c.TaskIDs()) != 13 || len(tasks) != 13 || len(children) != 1 || len(c.Subprojects()) != 1 {
		t.Errorf("任務 %d／%d，子專案 %d／%d", len(c.TaskIDs()), len(tasks), len(children), len(c.Subprojects()))
	}
}
