// RU-10：送件內容、回覆解析、任務狀態與原始位元組保留（A09）。
package agent_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kywk/rudy"
)

// ---- 送件內容 ----

type wirePart struct {
	Text      *string         `json:"text"`
	Raw       *string         `json:"raw"`
	Data      json.RawMessage `json:"data"`
	URL       *string         `json:"url"`
	Filename  string          `json:"filename"`
	MediaType string          `json:"mediaType"`
}

type wireSend struct {
	Tenant  string `json:"tenant"`
	Message struct {
		MessageID string                     `json:"messageId"`
		Role      string                     `json:"role"`
		TaskID    string                     `json:"taskId"`
		Parts     []wirePart                 `json:"parts"`
		Metadata  map[string]json.RawMessage `json:"metadata"`
	} `json:"message"`
	Configuration struct {
		ReturnImmediately   bool            `json:"returnImmediately"`
		AcceptedOutputModes []string        `json:"acceptedOutputModes"`
		PushConfig          json.RawMessage `json:"taskPushNotificationConfig"`
	} `json:"configuration"`
}

// sendOnce 送件並解析伺服器實收的內容。
func sendOnce(t *testing.T, f *fake, source rudy.Source, req rudy.Request) (wireSend, *call) {
	t.Helper()
	res, err := newClient(t, source).Send(testContext(t), req)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	assertStatus(t, res.Status, rudy.StatusAccepted)
	if n := len(f.ops(opSend)); n != 1 {
		t.Fatalf("送件 %d 次", n)
	}
	sent := f.last(t, opSend)
	var wire wireSend
	unmarshal(t, sent.params, &wire)
	return wire, sent
}

func checkHeaders(t *testing.T, c *call) {
	t.Helper()
	if got := c.header.Values("A2A-Version"); !slices.Equal(got, []string{"1.0"}) {
		t.Errorf("A2A-Version = %v", got)
	}
	if got := c.header.Get("Authorization"); got != "Bearer "+secretKey {
		t.Errorf("Authorization = %q", got)
	}
	if ct := c.header.Get("Content-Type"); c.method == "POST" && len(c.body) > 0 && !strings.Contains(ct, "json") {
		t.Errorf("Content-Type = %q", ct)
	}
}

// 兩種繫結以同一輸入核對路徑、本文、版本標頭、租戶、附件與 metadata。
func TestSendWireFormat(t *testing.T) {
	t.Parallel()
	const input = `{"z":1.00,"a":9007199254740993,"m":{"b":2,"a":1E+2},"s":"` + secretInput + `"}`
	metadata := map[string]json.RawMessage{
		"vendor.z":   json.RawMessage(`1.00`),
		"vendor.a":   json.RawMessage(`9007199254740993`),
		"vendor.obj": json.RawMessage(`{"k":"v","a":[1,2]}`),
	}
	binary := []byte{0x00, 0xff, 0x10, 0x0a, 0x0d, 0x80}
	each(t, func(t *testing.T, b binding) {
		for _, tenant := range []string{"", "synthetic-tenant"} {
			f := newFake(t, b)
			source := f.source()
			if tenant != "" {
				f.editCard(func(doc map[string]any) {
					doc["supportedInterfaces"] = []any{tenantIface(f.endpoint(), b.card, tenant)}
					doc["defaultInputModes"] = []any{"text/plain", "application/json", "application/octet-stream"}
				})
				source.Protocol = ""
			}
			req := newRequest()
			req.Input = rudy.Input{JSON: json.RawMessage(input)}
			req.Metadata = metadata
			req.Attachments = []rudy.Attachment{
				{Name: "甲.bin", MediaType: "application/octet-stream", Data: binary},
				{Name: "乙.txt", MediaType: "text/plain", Data: []byte("synthetic attachment")},
			}
			wire, sent := sendOnce(t, f, source, req)
			checkHeaders(t, sent)

			if b.protocol == rudy.A2AHTTPJSON {
				want := basePath + "/message:send"
				if tenant != "" {
					want = basePath + "/" + tenant + "/message:send"
				}
				if sent.rpc || sent.method != "POST" || sent.path != want || sent.query != "" {
					t.Errorf("請求 %s %s?%s，預期 POST %s", sent.method, sent.path, sent.query, want)
				}
				if wire.Tenant != "" && wire.Tenant != tenant {
					t.Errorf("本文租戶 %q", wire.Tenant)
				}
			} else {
				if !sent.rpc || sent.path != basePath || wire.Tenant != tenant {
					t.Errorf("JSON-RPC path=%s tenant=%q", sent.path, wire.Tenant)
				}
			}

			m := wire.Message
			if m.MessageID != req.MessageID || m.Role != "ROLE_USER" || m.TaskID != "" {
				t.Errorf("message id=%q role=%q taskId=%q", m.MessageID, m.Role, m.TaskID)
			}
			if !wire.Configuration.ReturnImmediately {
				t.Error("未要求 returnImmediately")
			}
			if len(wire.Configuration.PushConfig) != 0 {
				t.Error("不得設定推播")
			}
			checkParts(t, m.Parts, req)
			if len(m.Parts) == 0 || m.Parts[0].Text == nil || *m.Parts[0].Text != secretPrompt {
				t.Error("Instruction 應為第一個文字片段")
			}
			if len(m.Metadata) != len(metadata) {
				t.Errorf("metadata 鍵數 %d", len(m.Metadata))
			}
			for k, want := range metadata {
				if !bytes.Equal(m.Metadata[k], want) {
					t.Errorf("metadata[%s] = %s，預期 %s", k, m.Metadata[k], want)
				}
			}
		}
	})
}

// checkParts 核對每個輸入恰好出現一次。
func checkParts(t *testing.T, parts []wirePart, req rudy.Request) {
	t.Helper()
	var texts, data []string
	var files []wirePart
	for _, p := range parts {
		switch {
		case p.Text != nil:
			texts = append(texts, *p.Text)
		case p.Raw != nil:
			files = append(files, p)
		case len(p.Data) != 0:
			data = append(data, string(p.Data))
		default:
			t.Errorf("非預期的片段：%s", marshal(p))
		}
	}
	var wantTexts, wantData []string
	if req.Instruction != "" {
		wantTexts = append(wantTexts, req.Instruction)
	}
	if req.Input.Text != "" {
		wantTexts = append(wantTexts, req.Input.Text)
	}
	if req.Input.JSON != nil {
		wantData = append(wantData, string(req.Input.JSON))
	}
	if !slices.Equal(texts, wantTexts) {
		t.Errorf("文字片段 %q，預期 %q", texts, wantTexts)
	}
	if !slices.Equal(data, wantData) {
		t.Errorf("data 片段 %q，預期原文 %q", data, wantData)
	}
	if len(files) != len(req.Attachments) {
		t.Fatalf("raw 片段 %d 個，預期 %d", len(files), len(req.Attachments))
	}
	for i, a := range req.Attachments {
		got, err := base64.StdEncoding.DecodeString(*files[i].Raw)
		if err != nil || !bytes.Equal(got, a.Data) || files[i].Filename != a.Name || files[i].MediaType != a.MediaType {
			t.Errorf("附件 %d：filename=%q mediaType=%q err=%v", i, files[i].Filename, files[i].MediaType, err)
		}
	}
}

func TestSendInputForms(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*rudy.Request){
		"省略 Instruction": func(r *rudy.Request) { r.Instruction = "" },
		"JSON 陣列":        func(r *rudy.Request) { r.Input = rudy.Input{JSON: json.RawMessage(`[1.00,9007199254740993,"x"]`)} },
		"JSON 純量":        func(r *rudy.Request) { r.Input = rudy.Input{JSON: json.RawMessage(`9007199254740993`)} },
		"省略 RequestID":   func(r *rudy.Request) { r.RequestID = "" },
		"特殊訊息識別碼":        func(r *rudy.Request) { r.MessageID = "Msg:合成/識別 碼-01" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				req := newRequest()
				edit(&req)
				wire, _ := sendOnce(t, f, f.source(), req)
				checkParts(t, wire.Message.Parts, req)
				if wire.Message.MessageID != req.MessageID {
					t.Errorf("messageId = %q", wire.Message.MessageID)
				}
			})
		})
	}
}

func TestSendOutputSchema(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newFake(t, b)
		req := newRequest()
		req.OutputSchema = json.RawMessage(`{"type":"object","title":"synthetic-schema-marker"}`)
		wire, sent := sendOnce(t, f, f.source(), req)
		if !slices.Contains(wire.Configuration.AcceptedOutputModes, "application/json") {
			t.Errorf("acceptedOutputModes = %v", wire.Configuration.AcceptedOutputModes)
		}
		if bytes.Contains(sent.body, []byte("synthetic-schema-marker")) {
			t.Error("不得傳送 Schema")
		}
	})
}

// ---- 回覆解析 ----

// 成果原文刻意保留不一致的空白、鍵序、大整數、1.00 與跳脫序列。
const (
	rawData      = `{"z":1.00,  "a":9007199254740993,` + "\n" + ` "e":1E+2,"u":"\u4e2d","s":"` + secretReply + `"}`
	rawArtifacts = `[ {"artifactId":"a1","name":"r","parts":[{"text":"甲"},{"text":"乙"}]},` + "\n\t" +
		`{"artifactId":"a2","x-unknown":1.50,"parts":[ {"data": ` + rawData + ` ,"mediaType":"application/json"}, {"text":"丙"} ]} ]`
	rawParts = `[ {"text":"甲"} ,  {"data":` + rawData + `},{"text":"乙"} ]`
)

func statusJSON(state, message string) string {
	s := `{"state":"` + state + `"`
	if message != "" {
		s += `,"message":{"messageId":"status-msg","role":"ROLE_AGENT","parts":[{"text":"` + message + `"}]}`
	}
	return s + `}`
}

func fullTask(state, statusMessage, artifacts, metadata string) string {
	s := `{"id":"` + taskID + `","contextId":"ctx-synthetic","status":` + statusJSON(state, statusMessage)
	if artifacts != "" {
		s += `,"artifacts": ` + artifacts + ` `
	}
	if metadata != "" {
		s += `,"metadata":` + metadata
	}
	return s + `}`
}

// reply 讓送件回覆指定的 SendMessageResponse。
func reply(t *testing.T, b binding, payload string) (*fake, rudy.Source, rudy.Result, error) {
	t.Helper()
	f := newFake(t, b)
	f.on(func(c *call) { c.ok(payload) })
	source := f.source()
	res, err := newClient(t, source).Send(testContext(t), newRequest())
	if n := len(f.ops(opSend)); n != 1 {
		t.Errorf("送件 %d 次", n)
	}
	return f, source, res, err
}

func assertOutput(t *testing.T, res rudy.Result, text, data, raw string) {
	t.Helper()
	if res.Text != text {
		t.Errorf("Text = %q，預期 %q", res.Text, text)
	}
	if string(res.Data) != data {
		t.Errorf("Data = %q，預期 %q", res.Data, data)
	}
	if string(res.RawOutput) != raw {
		t.Errorf("RawOutput = %q，預期 %q", res.RawOutput, raw)
	}
}

func assertMetadata(t *testing.T, res rudy.Result, key, want string) {
	t.Helper()
	if got := string(res.Metadata[key]); got != want {
		t.Errorf("Metadata[%s] = %q，預期 %q", key, got, want)
	}
}

var states = []struct {
	state  string
	status rudy.Status
}{
	{"TASK_STATE_SUBMITTED", rudy.StatusAccepted},
	{"TASK_STATE_WORKING", rudy.StatusAccepted},
	{"TASK_STATE_INPUT_REQUIRED", rudy.StatusAccepted},
	{"TASK_STATE_AUTH_REQUIRED", rudy.StatusAccepted},
	{"TASK_STATE_COMPLETED", rudy.StatusCompleted},
	{"TASK_STATE_FAILED", rudy.StatusFailed},
	{"TASK_STATE_CANCELED", rudy.StatusCancelled},
	{"TASK_STATE_REJECTED", rudy.StatusRejected},
}

func TestSendTaskStates(t *testing.T) {
	t.Parallel()
	for _, s := range states {
		t.Run(s.state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				_, source, res, err := reply(t, b, `{"task":`+fullTask(s.state, "", "", "")+`}`)
				if err != nil {
					t.Fatalf("來源確認的狀態不附錯誤：%v", err)
				}
				assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", b.protocol, s.status))
				assertMetadata(t, res, "a2a.state", `"`+s.state+`"`)
				assertOutput(t, res, "", "", "")
				assertUnverified(t, res)
			})
		})
	}
}

func TestSendUnrecognizedState(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ status, state string }{
		"未知字串":        {`,"status":{"state":"TASK_STATE_PAUSED_SYNTHETIC"}`, "TASK_STATE_PAUSED_SYNTHETIC"},
		"UNSPECIFIED": {`,"status":{"state":"TASK_STATE_UNSPECIFIED"}`, "TASK_STATE_UNSPECIFIED"},
		"舊版寫法":        {`,"status":{"state":"completed"}`, "completed"},
		"缺少 state":    {`,"status":{}`, ""},
		"缺少 status":   {``, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				_, source, res, err := reply(t, b, `{"task":{"id":"`+taskID+`","contextId":"c"`+c.status+`}}`)
				assertKinds(t, err, rudy.InvalidResponse)
				assertNoLeak(t, err)
				assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", b.protocol, rudy.StatusAccepted))
				if c.state != "" {
					assertMetadata(t, res, "a2a.state", `"`+c.state+`"`)
				}
			})
		})
	}
}

func TestSendTaskOutput(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		// 有成果時不取狀態訊息；來源 metadata 不得蓋掉 a2a.state。
		metadata := `{"vendor.number": 1.00 ,"vendor.big":9007199254740993,"vendor.obj":{"b" : 1,"a":2},"a2a.state":"spoofed"}`
		_, source, res, err := reply(t, b, `{"task":`+fullTask("TASK_STATE_COMPLETED", "狀態訊息", rawArtifacts, metadata)+`}`)
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", b.protocol, rudy.StatusCompleted))
		assertOutput(t, res, "甲乙\n丙", rawData, rawArtifacts)
		assertMetadata(t, res, "a2a.state", `"TASK_STATE_COMPLETED"`)
		assertMetadata(t, res, "vendor.number", `1.00`)
		assertMetadata(t, res, "vendor.big", `9007199254740993`)
		assertMetadata(t, res, "vendor.obj", `{"b" : 1,"a":2}`)
		assertUnverified(t, res)
	})
}

func TestSendStatusMessageText(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, s := range []string{"TASK_STATE_INPUT_REQUIRED", "TASK_STATE_FAILED"} {
			_, _, res, err := reply(t, b, `{"task":`+fullTask(s, secretReply, "", "")+`}`)
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			assertOutput(t, res, secretReply, "", "")
		}
	})
}

// data 片段不是恰好一個時 Data 留空。
func TestSendDataParts(t *testing.T) {
	t.Parallel()
	artifacts := func(parts ...string) string {
		var out []string
		for i, p := range parts {
			out = append(out, fmt.Sprintf(`{"artifactId":"a%d","parts":[%s]}`, i, p))
		}
		return "[" + strings.Join(out, ",") + "]"
	}
	cases := []struct {
		name      string
		artifacts string
		data      string
	}{
		{"沒有 data", artifacts(`{"text":"x"}`), ""},
		{"同一成果兩個", artifacts(`{"data":{"a":1}},{"data":{"b":2}}`), ""},
		{"分屬兩個成果", artifacts(`{"data":{"a":1}}`, `{"data":{"a":1}}`), ""},
		{"單一純量", artifacts(`{"data":9007199254740993}`), `9007199254740993`},
		{"單一小數", artifacts(`{"data":1.00}`), `1.00`},
		{"單一陣列", artifacts(`{"data":[ 1.00 , 2 ]}`), `[ 1.00 , 2 ]`},
		{"單一字串", artifacts(`{"data":"\u4e2d"}`), `"\u4e2d"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				_, _, res, err := reply(t, b, `{"task":`+fullTask("TASK_STATE_COMPLETED", "", c.artifacts, "")+`}`)
				if err != nil {
					t.Fatalf("Send: %v", err)
				}
				if string(res.Data) != c.data {
					t.Errorf("Data = %q，預期 %q", res.Data, c.data)
				}
				if string(res.RawOutput) != c.artifacts {
					t.Errorf("RawOutput = %q", res.RawOutput)
				}
			})
		})
	}
}

func TestSendImmediateMessage(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		payload := `{"message": {"messageId":"reply-1","role":"ROLE_AGENT","parts": ` + rawParts +
			` ,"metadata":{"vendor.number":1.00,"a2a.note":"n"}}}`
		f, _, res, err := reply(t, b, payload)
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		assertStatus(t, res.Status, rudy.StatusCompleted)
		if res.Task != nil || res.TaskID != "" {
			t.Errorf("立即訊息不得附任務：taskID=%q", res.TaskID)
		}
		if res.Text != "甲乙" { // 單一訊息內的片段依序串接，沒有成果分隔。
			t.Errorf("Text = %q", res.Text)
		}
		if string(res.Data) != rawData || string(res.RawOutput) != rawParts {
			t.Errorf("Data = %q\nRawOutput = %q", res.Data, res.RawOutput)
		}
		assertMetadata(t, res, "vendor.number", `1.00`)
		assertUnverified(t, res)
		f.assertCounts(t, 0, 1, 0, 0)
	})
}
