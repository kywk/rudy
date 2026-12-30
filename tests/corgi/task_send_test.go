// RU-15：Send 的本機核對、送件前核對、請求內容與首次回覆（A10、A12）。
package corgi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	a2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

func TestSendRejectsInvalidRequest(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	creds := &counter{}
	source := g.source
	source.Runtime.Credentials = creds
	c := newClient(t, source)
	for _, tc := range []struct {
		name string
		edit func(*rudy.Request)
		kind rudy.ErrorKind
	}{
		{"無訊息識別碼", func(r *rudy.Request) { r.MessageID = " " }, rudy.InvalidRequest},
		{"識別碼含 NUL", func(r *rudy.Request) { r.MessageID = "a\x00b" }, rudy.InvalidRequest},
		{"識別碼非 UTF-8", func(r *rudy.Request) { r.MessageID = "a\xff" }, rudy.InvalidRequest},
		{"沒有輸入", func(r *rudy.Request) { r.Input = rudy.Input{} }, rudy.InvalidRequest},
		{"文字與 JSON 並存", func(r *rudy.Request) { r.Input.Text = "x" }, rudy.InvalidRequest},
		{"JSON 無效", func(r *rudy.Request) { r.Input.JSON = []byte("{") }, rudy.InvalidRequest},
		{"Schema 非物件", func(r *rudy.Request) { r.OutputSchema = []byte("[]") }, rudy.InvalidRequest},
		{"附件缺類型", func(r *rudy.Request) { r.Attachments = []rudy.Attachment{{Data: []byte("x")}} }, rudy.InvalidRequest},
		{"附件缺內容", func(r *rudy.Request) { r.Attachments = []rudy.Attachment{{MediaType: "text/plain"}} }, rudy.InvalidRequest},
		{"中繼資料", func(r *rudy.Request) { r.Metadata = map[string]json.RawMessage{"k": []byte("1")} }, rudy.UnsupportedCapability},
	} {
		r := req("invalid")
		tc.edit(&r)
		res, err := c.Send(t.Context(), r)
		if !errors.Is(err, tc.kind) || unknown(err) || res.Status != rudy.StatusNotSent || res.Task != nil {
			t.Errorf("%s：%+v, %v", tc.name, res, err)
		}
	}
	if n := len(g.Requests()); n != 0 {
		t.Errorf("本機核對失敗仍有 %d 次請求", n)
	}
}

// 送件前執行完整 Resolve，失敗時錯誤相同且不送件。
func TestSendResolvesFirst(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*rig)
	}{
		{"別名暫停", func(g *rig) { g.Pause() }},
		{"名片簽章不符", func(g *rig) { g.SetCard(rudytest.CardTampered) }},
		{"沒有權限", func(g *rig) { g.Fail(rudytest.GetAgent, rudytest.Forbidden()) }},
		{"公鑰取不到", func(g *rig) { g.Fail(rudytest.Keys, rudytest.Forbidden()) }},
		{"名片未宣告回條", func(g *rig) {
			g.editCard(func(c *a2a.AgentCard) { c.Capabilities.Extensions = nil })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, h := newRig(t), newRig(t)
			tc.setup(g)
			tc.setup(h)
			_, wantErr := h.client().Resolve(t.Context())
			res, err := g.client().Send(t.Context(), req("r"))
			if wantErr == nil || err == nil || res.Status != rudy.StatusNotSent || res.Task != nil || unknown(err) {
				t.Fatalf("%+v, %v（Resolve：%v）", res, err, wantErr)
			}
			got, expect := details(t, err), details(t, wantErr)
			if got.Kind != expect.Kind || got.SourceCode != expect.SourceCode {
				t.Errorf("錯誤 %v/%q，Resolve 為 %v/%q", got.Kind, got.SourceCode, expect.Kind, expect.SourceCode)
			}
			if g.Count(rudytest.Send) != 0 {
				t.Error("仍送件")
			}
		})
	}
}

// 名片每次重新核對，前一次通過不代表下一次可送。
func TestSendResolvesEveryTime(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	c := g.client()
	if _, err := c.Send(t.Context(), req("1")); err != nil {
		t.Fatal(err)
	}
	g.Pause()
	res, err := c.Send(t.Context(), req("2"))
	wantCode(t, err, rudy.Unavailable, "agent_paused")
	if res.Status != rudy.StatusNotSent || g.Count(rudytest.Send) != 1 || g.Count(rudytest.Card) != 1 {
		t.Errorf("%+v", res)
	}
}

func TestSendAttachmentTypes(t *testing.T) {
	t.Parallel()
	only := func(modes []string, skill []string) func(*a2a.AgentCard) {
		return func(c *a2a.AgentCard) {
			c.DefaultInputModes = modes
			c.Skills[0].InputModes = skill
		}
	}
	for _, tc := range []struct {
		name string
		card func(*a2a.AgentCard)
		ok   bool
	}{
		{"預設類型", only([]string{"application/json", "image/png"}, nil), true},
		{"技能類型", only([]string{"application/json"}, []string{"image/png"}), true},
		{"任意二進位", only([]string{"application/octet-stream"}, nil), true},
		{"不支援", only([]string{"application/json", "text/plain"}, nil), false},
		{"沒有列出任何類型", only(nil, nil), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			g.editCard(tc.card)
			r := req("a")
			r.Attachments = []rudy.Attachment{{Name: "a.png", MediaType: "image/png", Data: []byte("png")}}
			res, err := g.client().Send(t.Context(), r)
			if tc.ok {
				if err != nil || res.Status != rudy.StatusAccepted || g.Count(rudytest.Send) != 1 {
					t.Errorf("%+v, %v", res, err)
				}
				return
			}
			want(t, err, rudy.UnsupportedCapability)
			if res.Status != rudy.StatusNotSent || res.Task != nil || g.Count(rudytest.Send) != 0 {
				t.Errorf("%+v", res)
			}
		})
	}
}

func TestSendMessageContent(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	full := req("full")
	full.Instruction = "指示"
	full.OutputSchema = []byte(`{"type":"object","title":"不送出的結構"}`)
	full.Input.JSON = []byte(`{"z":9007199254740993,"a":1}`)
	full.Attachments = []rudy.Attachment{{Name: "a.bin", MediaType: "text/csv", Data: []byte("a,b")}}
	text := req("text")
	text.Input = rudy.Input{Text: "只有文字"}
	c := g.client()
	for _, r := range []rudy.Request{full, text} {
		if _, err := c.Send(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	type message struct {
		Message struct {
			MessageID string            `json:"messageId"`
			Role      string            `json:"role"`
			Parts     []json.RawMessage `json:"parts"`
			Metadata  json.RawMessage   `json:"metadata"`
		} `json:"message"`
		Configuration struct {
			ReturnImmediately   bool     `json:"returnImmediately"`
			AcceptedOutputModes []string `json:"acceptedOutputModes"`
		} `json:"configuration"`
	}
	sent := g.Requests(rudytest.Send)
	var first, second message
	json.Unmarshal(sent[0].Body, &first)
	json.Unmarshal(sent[1].Body, &second)
	m := first.Message
	if m.MessageID != "msg-full" || m.Role != "ROLE_USER" || m.Metadata != nil || len(m.Parts) != 3 {
		t.Fatalf("訊息：%s", sent[0].Body)
	}
	var head, attachment struct{ Text, Raw, Filename, MediaType string }
	var data struct{ Data json.RawMessage }
	json.Unmarshal(m.Parts[0], &head)
	json.Unmarshal(m.Parts[1], &data)
	json.Unmarshal(m.Parts[2], &attachment)
	if head.Text != "指示" || string(data.Data) != string(full.Input.JSON) ||
		attachment.Raw != "YSxi" || attachment.Filename != "a.bin" || attachment.MediaType != "text/csv" {
		t.Errorf("片段：%s", sent[0].Body)
	}
	if !first.Configuration.ReturnImmediately || !second.Configuration.ReturnImmediately ||
		!slices.Equal(first.Configuration.AcceptedOutputModes, []string{"application/json"}) ||
		len(second.Configuration.AcceptedOutputModes) != 0 {
		t.Errorf("設定：%s / %s", sent[0].Body, sent[1].Body)
	}
	var only struct{ Text string }
	if len(second.Message.Parts) != 1 || json.Unmarshal(second.Message.Parts[0], &only) != nil || only.Text != "只有文字" {
		t.Errorf("文字輸入：%s", sent[1].Body)
	}
}

func TestSendAccepted(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	resolved, err := g.client().Resolve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	source := g.source
	source.Version = "7"
	res, err := newClient(t, source).Send(t.Context(), req("ok"))
	if err != nil {
		t.Fatal(err)
	}
	record := rudy.TaskRecord{RequestID: "req-ok", SourceID: source.ID, SourceVersion: "7", Target: resolved.Target,
		MessageID: "msg-ok", TaskID: "task-1", Status: rudy.StatusAccepted}
	if res.Task == nil || *res.Task != record || res.TaskID != "task-1" {
		t.Errorf("紀錄：%+v", res.Task)
	}
	wantStatus(t, res, rudy.StatusAccepted)
	wantReceipt(t, res, rudy.Unverified, "")
	if g.Count(rudytest.Send) != 1 || g.Count(rudytest.Get) != 0 || g.Count(rudytest.Keys) != 2 { // 上面的 Resolve 與送件前各一次。
		t.Errorf("請求：%d/%d/%d", g.Count(rudytest.Send), g.Count(rudytest.Get), g.Count(rudytest.Keys))
	}
	if h := g.Requests(rudytest.Send)[0].Header.Get("A2A-Version"); h != "1.0" {
		t.Errorf("A2A-Version %q", h)
	}
}

// 同一訊息識別碼沿用原任務，內容不同則拒絕。
func TestSendSameMessageID(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("same")
	if again := g.send("same"); again.TaskID != record.TaskID {
		t.Errorf("任務 %s / %s", record.TaskID, again.TaskID)
	}
	r := req("same")
	r.Input.JSON = []byte(`{"q":2}`)
	res, err := g.client().Send(t.Context(), r)
	want(t, err, rudy.InvalidRequest)
	wantStatus(t, res, rudy.StatusRejected)
	if unknown(err) || res.Task == nil || res.Task.MessageID != "msg-same" || len(g.TaskIDs()) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
}

// 送件的回覆分類與 P3 相同，各情況都只送一次。
func TestSendOutcome(t *testing.T) {
	t.Parallel()
	named := func(status int, reason string) func(*call) {
		return func(c *call) {
			c.send(status, "application/a2a+json", `{"error":{"code":400,"message":"`+secretEcho+`","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"`+reason+`","domain":"`+a2a.ProtocolDomain+`"}]}}`)
		}
	}
	problem := func(status int, code string) func(*call) {
		return func(c *call) {
			c.send(status, "application/problem+json", `{"type":"https://corgi.internal/errors/`+code+`","detail":"`+secretEcho+`"}`)
		}
	}
	body := func(status int, text string) func(*call) {
		return func(c *call) { c.send(status, "application/json", text) }
	}
	for _, tc := range []struct {
		name   string
		reply  func(*call)
		status rudy.Status
		kind   rudy.ErrorKind
		code   string
	}{
		{"401", problem(401, "unauthorized"), rudy.StatusRejected, rudy.AuthenticationFailed, "unauthorized"},
		{"403", problem(403, "forbidden"), rudy.StatusRejected, rudy.PermissionDenied, "forbidden"},
		{"429", problem(429, "rate-limited"), rudy.StatusRejected, rudy.RateLimited, "rate-limited"},
		{"501", problem(501, "nope"), rudy.StatusRejected, rudy.UnsupportedCapability, "nope"},
		{"具名拒絕", named(403, "UNAUTHORIZED"), rudy.StatusRejected, rudy.PermissionDenied, "UNAUTHORIZED"},
		{"具名不支援", named(400, "UNSUPPORTED_OPERATION"), rudy.StatusRejected, rudy.UnsupportedCapability, "UNSUPPORTED_OPERATION"},
		{"408", problem(408, "slow"), rudy.StatusUnknown, rudy.Timeout, "slow"},
		{"500", problem(500, "boom"), rudy.StatusUnknown, rudy.Unavailable, "boom"},
		{"503", problem(503, "down"), rudy.StatusUnknown, rudy.Unavailable, "down"},
		{"重新導向", func(c *call) { http.Redirect(c.w, c.r, "/elsewhere", http.StatusTemporaryRedirect) }, rudy.StatusUnknown, rudy.EndpointDenied, ""},
		{"無法解析", body(200, "{"), rudy.StatusUnknown, rudy.InvalidResponse, ""},
		{"尾端多餘", body(200, `{"task":{"id":"t","status":{"state":"TASK_STATE_WORKING"}}} x`), rudy.StatusUnknown, rudy.InvalidResponse, ""},
		{"立即訊息", body(200, `{"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":"hi"}]}}`), rudy.StatusUnknown, rudy.InvalidResponse, ""},
		{"欄位大小寫重複", body(200, `{"task":{"id":"t","ID":"u","status":{"state":"TASK_STATE_WORKING"}}}`), rudy.StatusUnknown, rudy.InvalidResponse, ""},
		{"中斷", func(*call) { abortCall() }, rudy.StatusUnknown, rudy.Unavailable, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			g.set(rudytest.Send, tc.reply)
			res, err := g.client().Send(t.Context(), req("x"))
			wantCode(t, err, tc.kind, tc.code)
			wantStatus(t, res, tc.status)
			if unknown(err) != (tc.status == rudy.StatusUnknown) {
				t.Errorf("UnknownOutcome = %v：%v", unknown(err), err)
			}
			if res.Task == nil || res.Task.MessageID != "msg-x" || res.Task.TaskID != "" || res.Task.Target.Alias != alias {
				t.Errorf("紀錄：%+v", res.Task)
			}
			if n := len(g.sentTokens(rudytest.Send)); n != 1 {
				t.Errorf("送件 %d 次", n)
			}
		})
	}
}

func TestSendNotConnected(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.set(rudytest.Card, func(c *call) { g.setRefuse(); c.pass() })
	res, err := g.client().Send(t.Context(), req("x"))
	want(t, err, rudy.Unavailable)
	if res.Status != rudy.StatusNotSent || res.Task != nil || unknown(err) {
		t.Errorf("%+v, %v", res, err)
	}
}

func TestSendInterrupted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		cancel bool
		kind   error
	}{{"逾時", false, rudy.Timeout}, {"取消", true, context.Canceled}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g.set(rudytest.Send, func(c *call) {
				if tc.cancel {
					cancel()
				}
				c.hang()
			})
			source := g.source
			source.Timeouts.Send = 300 * time.Millisecond
			res, err := newClient(t, source).Send(ctx, req("x"))
			if !errors.Is(err, tc.kind) || !unknown(err) {
				t.Errorf("%v", err)
			}
			wantStatus(t, res, rudy.StatusUnknown)
		})
	}
}
