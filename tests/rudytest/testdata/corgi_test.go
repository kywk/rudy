package consumer_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy/rudytest"
	corgi "github.com/whippet/corgi/sdks/go"
)

const (
	usageURI  = "https://corgi.internal/ext/usage/v1"
	completed = "TASK_STATE_COMPLETED"
	canceled  = "TASK_STATE_CANCELED"
	working   = "TASK_STATE_WORKING"
)

type consumer struct {
	t       *testing.T
	ctx     context.Context
	mock    *rudytest.Corgi
	client  *corgi.Client
	agent   corgi.Agent
	keys    corgi.JWKS
	project string
}

func start(t *testing.T) consumer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	mock := rudytest.NewCorgi(t)
	src := mock.Source()
	if err := src.Validate(); err != nil {
		t.Fatal(err)
	}
	token, err := src.Runtime.Credentials.Resolve(ctx, src.CredentialRef)
	if err != nil {
		t.Fatal(err)
	}
	client := corgi.NewClient(src.Endpoint, token)
	agent, err := client.GetAgent(ctx, src.Corgi.ProjectID, src.Corgi.Alias)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := client.FetchJWKS(ctx)
	if err != nil || len(keys.Keys) == 0 {
		t.Fatalf("FetchJWKS = %+v %v", keys, err)
	}
	client.CardKeys = &keys
	return consumer{t, ctx, mock, client, agent, keys, src.Corgi.ProjectID}
}

func body(id, text string, immediate bool) corgi.Object {
	return corgi.Object{
		"message":       corgi.Object{"messageId": id, "role": "ROLE_USER", "parts": []corgi.Object{{"data": corgi.Object{"text": text}}}},
		"configuration": corgi.Object{"returnImmediately": immediate},
	}
}

func (c consumer) reply(r rudytest.CorgiReply) { c.mock.Reply(r) }

func running(working int) rudytest.CorgiReply {
	return rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: working}}
}

func (c consumer) send(id string, immediate bool) corgi.Object {
	c.t.Helper()
	result, err := c.client.SendMessage(c.ctx, c.agent, body(id, "合成", immediate))
	if err != nil {
		c.t.Fatal(err)
	}
	task, _ := result["task"].(map[string]any)
	if task == nil {
		c.t.Fatalf("沒有 task：%v", result)
	}
	return task
}

func (c consumer) get(id string) corgi.Object {
	c.t.Helper()
	task, err := c.client.GetTask(c.ctx, c.agent, id)
	if err != nil {
		c.t.Fatal(err)
	}
	return task
}

func state(task corgi.Object) string {
	status, _ := task["status"].(map[string]any)
	value, _ := status["state"].(string)
	return value
}

func metadata(task corgi.Object, uri string) corgi.Object {
	fields, _ := task["metadata"].(map[string]any)
	value, _ := fields[uri].(map[string]any)
	return value
}

func problem(t *testing.T, err error, status int) *corgi.ProblemDetail {
	t.Helper()
	var p *corgi.ProblemDetail
	if !errors.As(err, &p) {
		t.Fatalf("要求 ProblemDetail，取得 %v", err)
	}
	if status != 0 && p.Status != status || status == 0 && p.Status/100 != 4 {
		t.Errorf("狀態 = %d %v", p.Status, p.Body)
	}
	return p
}

// receiptFrom 從原始回應取出回條。
func receiptFrom(t *testing.T, raw []byte) corgi.Object {
	t.Helper()
	var value corgi.Object
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"task", "statusUpdate"} {
		if nested, ok := value[key].(map[string]any); ok {
			value = nested
		}
	}
	return metadata(value, corgi.ReceiptURI)
}

func output(t *testing.T, raw []byte) []byte {
	t.Helper()
	data, err := corgi.OutputData(raw)
	if err != nil || len(data) != 1 {
		t.Fatalf("OutputData = %d %v：%s", len(data), err, raw)
	}
	return data[0]
}

// signed 只核對回條簽章，不比對成果。
func signed(receipt corgi.Object, keys corgi.JWKS) (corgi.Object, bool) {
	token, _ := receipt["jws"].(string)
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, false
	}
	decode := func(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }
	var header, claims corgi.Object
	if json.Unmarshal(decode(parts[0]), &header) != nil || json.Unmarshal(decode(parts[1]), &claims) != nil || header["alg"] != "EdDSA" {
		return nil, false
	}
	for _, key := range keys.Keys {
		if key.Kid == header["kid"] {
			public := decode(key.X)
			return claims, len(public) == ed25519.PublicKeySize && ed25519.Verify(public, []byte(parts[0]+"."+parts[1]), decode(parts[2]))
		}
	}
	return nil, false
}

func TestDirectory(t *testing.T) {
	c := start(t)
	page, err := c.client.ListAgents(c.ctx, c.project, "")
	if err != nil || page.ETag == "" || page.Data == nil || len(page.Data.Items) != 1 || page.Data.NextCursor != "" {
		t.Fatalf("ListAgents = %+v %v", page, err)
	}
	if a := page.Data.Items[0]; a.Alias != "summary" || a.Status != "available" || a.CardURL != c.agent.CardURL || a.A2AHTTPURL != c.agent.A2AHTTPURL {
		t.Errorf("目錄項目 = %+v", a)
	}
	again, err := c.client.ListAgents(c.ctx, c.project, page.ETag)
	if err != nil || !again.NotModified || again.Data != nil {
		t.Errorf("304 = %+v %v", again, err)
	}
	c.mock.Pause()
	paused, err := c.client.ListAgents(c.ctx, c.project, page.ETag)
	if err != nil || paused.NotModified || paused.ETag == page.ETag || paused.Data.Items[0].Status != "paused" {
		t.Errorf("暫停後 = %+v %v", paused, err)
	}
	if a, err := c.client.GetAgent(c.ctx, c.project, "summary"); err != nil || a.Status != "paused" {
		t.Errorf("GetAgent = %q %v", a.Status, err)
	}
	_, err = c.client.GetCard(c.ctx, c.agent)
	problem(t, err, 404)
	c.mock.Resume()
	if a, err := c.client.GetAgent(c.ctx, c.project, "summary"); err != nil || a.Status != "available" {
		t.Errorf("恢復後 = %q %v", a.Status, err)
	}
}

func TestCardSignature(t *testing.T) {
	c := start(t)
	raw, err := c.client.GetCard(c.ctx, c.agent)
	if err != nil || !corgi.VerifyCard(raw, c.keys) {
		t.Fatalf("GetCard = %v：%s", err, raw)
	}
	if ok, err := c.client.SupportsRecovery(c.ctx, c.agent); err != nil || !ok {
		t.Errorf("SupportsRecovery = %v %v", ok, err)
	}
	for name, cardState := range map[string]rudytest.CardState{"unsigned": rudytest.CardUnsigned, "tampered": rudytest.CardTampered} {
		c.mock.SetCard(cardState)
		if _, err := c.client.GetCard(c.ctx, c.agent); !errors.Is(err, corgi.ErrUnverifiedCard) {
			t.Errorf("%s GetCard = %v", name, err)
		}
		if _, err := c.client.GetTaskByMessageID(c.ctx, c.agent, "m1"); !errors.Is(err, corgi.ErrUnverifiedCard) {
			t.Errorf("%s 查回 = %v", name, err)
		}
	}
	if c.mock.Count(rudytest.Lookup) != 0 {
		t.Errorf("名片未通過仍查件：%d", c.mock.Count(rudytest.Lookup))
	}
	c.mock.SetCard(rudytest.CardSigned)
	if _, err := c.client.GetCard(c.ctx, c.agent); err != nil {
		t.Errorf("恢復簽章後 = %v", err)
	}
}

func TestReceipt(t *testing.T) {
	const data = `{ "b": 1e0, "a": {"big": 12345678901234567890, "文": "值"} }`
	for name, reply := range map[string]rudytest.CorgiReply{
		"default":  {},
		"text":     {TaskReply: rudytest.TaskReply{Text: "摘要 <&> \"引號\""}},
		"data":     {TaskReply: rudytest.TaskReply{Data: json.RawMessage(data)}},
		"missing":  {Receipt: rudytest.ReceiptMissing},
		"tampered": {Receipt: rudytest.ReceiptTampered},
	} {
		t.Run(name, func(t *testing.T) {
			c := start(t)
			c.reply(reply)
			sent, err := c.client.SendMessageRaw(c.ctx, c.agent, body("m1", "合成", false))
			if err != nil {
				t.Fatal(err)
			}
			id := c.mock.TaskIDs()[0]
			got, err := c.client.GetTaskRaw(c.ctx, c.agent, id)
			if err != nil {
				t.Fatal(err)
			}
			out := output(t, sent)
			if again := output(t, got); string(again) != string(out) {
				t.Errorf("送件與查件成果不同：%s / %s", out, again)
			}
			if name == "data" && !strings.Contains(string(out), "12345678901234567890") {
				t.Errorf("大整數未保留：%s", out)
			}
			for _, raw := range [][]byte{sent, got} {
				receipt := receiptFrom(t, raw)
				switch reply.Receipt {
				case rudytest.ReceiptMissing:
					if receipt != nil {
						t.Errorf("應沒有回條：%v", receipt)
					}
				case rudytest.ReceiptTampered:
					claims, ok := signed(receipt, c.keys)
					if !ok {
						t.Fatalf("回條簽章應有效：%v", receipt)
					}
					if claims["outputSha256"] == fmt.Sprintf("%x", sha256.Sum256(out)) || claims["outputSha256"] != receipt["outputSha256"] || claims["taskId"] != id {
						t.Errorf("竄改回條 = %v", claims)
					}
					if corgi.VerifyReceipt(receipt, c.keys, id, out) {
						t.Error("VerifyReceipt 接受了不符成果的回條")
					}
				default:
					if !corgi.VerifyReceipt(receipt, c.keys, id, out) {
						t.Errorf("VerifyReceipt 失敗：%v %s", receipt, out)
					}
					if corgi.VerifyReceipt(receipt, c.keys, "task-404", out) || corgi.VerifyReceipt(receipt, c.keys, id, append(slices.Clone(out), ' ')) {
						t.Error("回條未綁定任務與成果位元組")
					}
				}
			}
		})
	}
}

func drain(t *testing.T, s *corgi.EventStream) (events []json.RawMessage, err error) {
	t.Helper()
	defer s.Close()
	for {
		event, err := s.NextRaw()
		if err == io.EOF {
			return events, nil
		}
		if err != nil {
			return events, err
		}
		events = append(events, event)
	}
}

func TestStreamReceipt(t *testing.T) {
	c := start(t)
	c.reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 3, Text: "串流"}})
	s, err := c.client.StreamMessage(c.ctx, c.agent, body("m1", "合成", false))
	if err != nil {
		t.Fatal(err)
	}
	events, err := drain(t, s)
	if err != nil || len(events) != 4 {
		t.Fatalf("事件 = %d %v", len(events), err)
	}
	id := c.mock.TaskIDs()[0]
	out := output(t, events[2])
	if !corgi.VerifyReceipt(receiptFrom(t, events[3]), c.keys, id, out) {
		t.Errorf("串流回條未通過：%s %s", events[3], out)
	}
}

func TestInterruptedStreamAndSubscribe(t *testing.T) {
	c := start(t)
	c.reply(running(2))
	c.mock.Fail(rudytest.Stream, rudytest.Interrupt(1))
	s, err := c.client.StreamMessage(c.ctx, c.agent, body("m1", "合成", false))
	if err != nil {
		t.Fatal(err)
	}
	events, err := drain(t, s)
	if len(events) != 1 || err == nil {
		t.Fatalf("中斷 = %d %v", len(events), err)
	}
	id := c.mock.TaskIDs()[0]
	if got := state(c.get(id)); got != working {
		t.Errorf("中斷後 = %s", got)
	}
	s, err = c.client.SubscribeToTask(c.ctx, c.agent, id)
	if err != nil {
		t.Fatal(err)
	}
	if events, err := drain(t, s); err != nil || len(events) != 4 {
		t.Errorf("訂閱 = %d %v", len(events), err)
	}
	if got := state(c.get(id)); got != completed {
		t.Errorf("訂閱後 = %s", got)
	}
}

func TestIdempotency(t *testing.T) {
	c := start(t)
	first := c.send("m1", false)
	if again := c.send("m1", false); again["id"] != first["id"] || len(c.mock.TaskIDs()) != 1 {
		t.Errorf("重送 = %v %v", again["id"], c.mock.TaskIDs())
	}
	_, err := c.client.SendMessage(c.ctx, c.agent, body("m1", "不同內容", false))
	p := problem(t, err, 400)
	if raw, _ := json.Marshal(p.Body["error"]); !strings.Contains(strings.ToLower(string(raw)), "idempotency_conflict") {
		t.Errorf("衝突本文 = %v", p.Body)
	}
}

func TestRecovery(t *testing.T) {
	c := start(t)
	c.reply(running(9))
	c.mock.Fail(rudytest.Send, rudytest.LoseResponse())
	const messageID = "訊息/回應遺失"
	_, err := c.client.SendMessage(c.ctx, c.agent, body(messageID, "合成", true))
	var p *corgi.ProblemDetail
	if err == nil || errors.As(err, &p) {
		t.Fatalf("回應遺失 = %v", err)
	}
	task, err := c.client.GetTaskByMessageID(c.ctx, c.agent, messageID)
	if err != nil || task == nil || task["id"] != c.mock.TaskIDs()[0] {
		t.Fatalf("查回 = %v %v", task, err)
	}
	if missing, err := c.client.GetTaskByMessageID(c.ctx, c.agent, "never-sent"); err != nil || missing != nil {
		t.Errorf("查無 = %v %v", missing, err)
	}

	c.mock.Pause()
	id := c.mock.TaskIDs()[0]
	_, err = c.client.SendMessage(c.ctx, c.agent, body("paused-new", "合成", true))
	problem(t, err, 0)
	_, err = c.client.GetTaskByMessageID(c.ctx, c.agent, messageID)
	problem(t, err, 404)
	if task, err := c.client.RecoverTask(c.ctx, c.agent, messageID); err != nil || task["id"] != id {
		t.Errorf("暫停中查回 = %v %v", task, err)
	}
	if missing, err := c.client.RecoverTask(c.ctx, c.agent, "never-sent"); err != nil || missing != nil {
		t.Errorf("暫停中查無 = %v %v", missing, err)
	}
	if got := state(c.get(id)); got != working {
		t.Errorf("暫停中查件 = %s", got)
	}
	if got, err := c.client.CancelTask(c.ctx, c.agent, id); err != nil || state(got) != canceled {
		t.Errorf("暫停中取消 = %v %v", got, err)
	}
	if len(c.mock.TaskIDs()) != 1 {
		t.Errorf("任務 = %v", c.mock.TaskIDs())
	}
}

func TestCancelAndStopEvidence(t *testing.T) {
	c := start(t)
	c.reply(running(9))
	id := c.send("m1", true)["id"].(string)
	got, err := c.client.CancelTask(c.ctx, c.agent, id)
	if err != nil || state(got) != canceled {
		t.Fatalf("取消 = %v %v", got, err)
	}
	check := func(want bool) corgi.Object {
		t.Helper()
		task := c.get(id)
		stop := metadata(task, corgi.StopURI)
		attempt, _ := stop["attemptId"].(string)
		node, _ := stop["agentId"].(string)
		if got := corgi.ConfirmedStop(task, id, attempt, node); got != want {
			t.Errorf("ConfirmedStop = %v，要求 %v：%v", got, want, stop)
		}
		if want && (corgi.ConfirmedStop(task, id, attempt, "other") || corgi.ConfirmedStop(task, id, "other", node)) {
			t.Error("停止證據未綁定執行識別碼")
		}
		return stop
	}
	if stop := check(false); stop["canceledAtMs"] == nil || stop["stoppedAtMs"] != nil {
		t.Errorf("取消後 = %v", stop)
	}
	c.mock.ConfirmStop(id, false)
	if stop := check(false); stop["stoppedAtMs"] == nil || stop["releasedAtMs"] != nil {
		t.Errorf("僅停止 = %v", stop)
	}
	c.mock.ConfirmStop(id, true)
	check(true)
}

func TestSubprojects(t *testing.T) {
	c := start(t)
	create := func(external, name, key string) (corgi.Object, error) {
		return c.client.CreateSubproject(c.ctx, c.project, external, name, key)
	}
	first, err := create("ws-1", "合成工作區", "key-1")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := first["id"].(string)
	if again, err := create("ws-1", "合成工作區", "key-1"); err != nil || again["id"] != id {
		t.Errorf("同鍵 = %v %v", again, err)
	}
	_, err = create("ws-1", "改名", "key-1")
	problem(t, err, 409)
	page, err := c.client.ListSubprojects(c.ctx, c.project, url.Values{"externalProjectId": {"ws-1"}})
	items, _ := page["subprojects"].([]any)
	if err != nil || len(items) != 1 {
		t.Errorf("列表 = %v %v", page, err)
	}
	if got, err := c.client.GetSubproject(c.ctx, c.project, id); err != nil || got["externalProjectId"] != "ws-1" {
		t.Errorf("查詢 = %v %v", got, err)
	}

	child, err := c.client.GetAgent(c.ctx, id, "summary")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.client.GetCard(c.ctx, child); err != nil {
		t.Errorf("子專案名片 = %v", err)
	}
	raw, err := c.client.SendMessageRaw(c.ctx, child, body("child-1", "合成", false))
	if err != nil {
		t.Fatal(err)
	}
	task := c.mock.TaskIDs()[0]
	if !corgi.VerifyReceipt(receiptFrom(t, raw), c.keys, task, output(t, raw)) {
		t.Errorf("子專案回條未通過：%s", raw)
	}
	if got, err := c.client.GetTask(c.ctx, child, task); err != nil || state(got) != completed {
		t.Errorf("子專案查件 = %v %v", got, err)
	}

	c.mock.Fail(rudytest.CreateSubproject, rudytest.LoseResponse())
	before := c.mock.Count(rudytest.CreateSubproject)
	if _, err := create("ws-2", "第二", "key-2"); err == nil {
		t.Error("回應遺失應回報錯誤")
	}
	all := c.mock.Subprojects()
	if len(all) != 2 || c.mock.Count(rudytest.CreateSubproject) != before+1 {
		t.Fatalf("回應遺失 = %+v，請求 %d", all, c.mock.Count(rudytest.CreateSubproject)-before)
	}
	if got, err := create("ws-2", "第二", "key-2"); err != nil || got["id"] != all[1].ProjectID || len(c.mock.Subprojects()) != 2 {
		t.Errorf("依鍵查回 = %v %v", got, err)
	}
}

func TestUsage(t *testing.T) {
	c := start(t)
	input := int64(0)
	c.reply(rudytest.CorgiReply{Usage: &rudytest.CorgiUsage{InputTokens: &input, EstimatedCost: "0.0125", Currency: "USD"}})
	sent := c.send("m1", false)
	for name, task := range map[string]corgi.Object{"送件": sent, "查件": c.get(sent["id"].(string))} {
		used := corgi.ReportedUsage(task)
		if used == nil || used.InputTokens == nil || *used.InputTokens != 0 || used.OutputTokens != nil || used.EstimatedCost != "0.0125" || used.Currency != "USD" || used.AttemptID == "" {
			t.Errorf("%s用量 = %+v", name, used)
		}
	}
	if none := c.send("m2", false); corgi.ReportedUsage(none) != nil {
		t.Errorf("沒有回報時不應附用量：%v", none)
	}
}

func TestFaults(t *testing.T) {
	c := start(t)
	c.mock.Fail(rudytest.GetAgent, rudytest.RateLimited(1500*time.Millisecond), rudytest.Unavailable())
	_, err := c.client.GetAgent(c.ctx, c.project, "summary")
	if p := problem(t, err, 429); p.RetryAfter != 2*time.Second || p.Title == "" {
		t.Errorf("429 = %+v", p)
	}
	_, err = c.client.GetAgent(c.ctx, c.project, "summary")
	problem(t, err, 503)

	c.mock.Fail(rudytest.Send, rudytest.Forbidden(), rudytest.Unauthorized())
	_, err = c.client.SendMessage(c.ctx, c.agent, body("m1", "合成", false))
	problem(t, err, 403)
	_, err = c.client.SendMessage(c.ctx, c.agent, body("m1", "合成", false))
	problem(t, err, 401)

	c.mock.Fail(rudytest.Send, rudytest.Malformed(), rudytest.Disconnect(), rudytest.Stall())
	for range 3 {
		ctx, cancel := context.WithTimeout(c.ctx, 300*time.Millisecond)
		_, err = c.client.SendMessage(ctx, c.agent, body("m1", "合成", false))
		cancel()
		var p *corgi.ProblemDetail
		if err == nil || errors.As(err, &p) {
			t.Errorf("傳輸故障 = %v", err)
		}
	}
	if len(c.mock.TaskIDs()) != 0 {
		t.Errorf("故障建立了任務：%v", c.mock.TaskIDs())
	}

	c.mock.Revoke()
	_, err = c.client.ListAgents(c.ctx, c.project, "")
	problem(t, err, 401)
	_, err = c.client.GetCard(c.ctx, c.agent)
	problem(t, err, 401)
	if _, err := c.client.FetchJWKS(c.ctx); err != nil {
		t.Errorf("公鑰端點不核對憑證：%v", err)
	}
	c.mock.Restore()
	c.send("m1", false)
}

// 官方 SDK 的串流只接受 text/event-stream，送出事件前的失敗是一筆錯誤事件。
func TestStreamErrorEvent(t *testing.T) {
	c := start(t)
	first := c.send("m1", false)["id"].(string)
	want := func(name string, s *corgi.EventStream, err error, reason string) {
		t.Helper()
		if err != nil {
			t.Errorf("%s：%v", name, err)
			return
		}
		events, err := drain(t, s)
		if err != nil || len(events) != 1 {
			t.Errorf("%s 事件 = %d %v", name, len(events), err)
			return
		}
		var event corgi.Object
		if json.Unmarshal(events[0], &event) != nil || event["error"] == nil || !strings.Contains(strings.ToLower(string(events[0])), strings.ToLower(reason)) {
			t.Errorf("%s = %s", name, events[0])
		}
	}
	s, err := c.client.StreamMessage(c.ctx, c.agent, body("m1", "不同內容", false))
	want("內容衝突", s, err, "idempotency_conflict")
	s, err = c.client.SubscribeToTask(c.ctx, c.agent, "task-404")
	want("找不到任務", s, err, "TASK_NOT_FOUND")
	s, err = c.client.SubscribeToTask(c.ctx, c.agent, first)
	want("已結束", s, err, "reason")
	c.mock.Pause()
	s, err = c.client.StreamMessage(c.ctx, c.agent, body("m2", "合成", false))
	want("暫停", s, err, "reason")
	if len(c.mock.TaskIDs()) != 1 {
		t.Errorf("任務 = %v", c.mock.TaskIDs())
	}
}
