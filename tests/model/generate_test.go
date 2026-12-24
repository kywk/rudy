package model_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

// generate 以固定回覆呼叫一次，回傳回覆與伺服器實收的唯一請求。
func generate(t *testing.T, source rudy.Source, f *fake, req model.Request) (model.Response, record, error) {
	t.Helper()
	resp, err := newClient(t, source).Generate(t.Context(), req)
	records := f.requests()
	if len(records) != 1 {
		t.Fatalf("伺服器實收 %d 次，預期 1 次（err=%v）", len(records), err)
	}
	return resp, records[0], err
}

func assertRoute(t *testing.T, p protocol, got record) {
	t.Helper()
	if got.method != http.MethodPost || got.path != p.path || got.query != "" {
		t.Errorf("請求為 %s %s?%s，預期 POST %s", got.method, got.path, got.query, p.path)
	}
}

func assertMessage(t *testing.T, raw any, role, text string) {
	t.Helper()
	m, ok := raw.(map[string]any)
	if !ok || m["role"] != role || contentText(m["content"]) != text {
		t.Errorf("訊息不符，預期 role=%s content=%q，實際 %v", role, text, raw)
	}
}

func TestGenerateRequestAndResponse(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		body := p.reply(answer{text: secretReply, usage: fullUsage()})
		f := newFake(t, reply(200, body))
		resp, got, err := generate(t, newSource(f.endpoint(), p.protocol), f, textRequest())
		if err != nil {
			t.Fatal(err)
		}
		assertRoute(t, p, got)
		if h := got.header.Get("Authorization"); h != "Bearer "+secretKey {
			t.Error("缺少執行期憑證")
		}
		if ct := got.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("Content-Type = %q", ct)
		}

		sent := decode(t, got.body)
		if sent["model"] != modelName {
			t.Errorf("model = %v", sent["model"])
		}
		if v, ok := sent["stream"]; ok && v != false {
			t.Errorf("一般請求不得要求串流: %v", v)
		}
		for _, key := range []string{"tools", "metadata", "response_format", "previous_response_id", "conversation"} {
			if _, ok := sent[key]; ok {
				t.Errorf("未要求卻送出 %s", key)
			}
		}
		switch p.protocol {
		case rudy.ChatCompletions:
			messages, _ := sent["messages"].([]any)
			if len(messages) != 2 {
				t.Fatalf("messages 數量 %d，預期 2", len(messages))
			}
			assertMessage(t, messages[0], "system", secretPrompt)
			assertMessage(t, messages[1], "user", secretInput)
		case rudy.Responses:
			if sent["instructions"] != secretPrompt {
				t.Errorf("instructions = %v", sent["instructions"])
			}
			if v, ok := sent["store"]; !ok || v != false {
				t.Errorf("Responses 須固定 store:false，實際 %v", v)
			}
			if text := p.userText(sent); text != secretInput {
				t.Errorf("input 文字 = %q", text)
			}
		}

		assertStatus(t, resp.Status, rudy.StatusCompleted)
		if resp.Text != secretReply || resp.Refusal != "" || len(resp.ToolCalls) != 0 {
			t.Errorf("回覆內容不符: text=%q refusal=%q calls=%d", resp.Text, resp.Refusal, len(resp.ToolCalls))
		}
		wantID := map[rudy.Protocol]string{rudy.ChatCompletions: "chatcmpl-synthetic", rudy.Responses: "resp-synthetic"}[p.protocol]
		if resp.ID != wantID || resp.Model != modelName {
			t.Errorf("ID/Model = %q/%q", resp.ID, resp.Model)
		}
		if p.protocol == rudy.ChatCompletions && resp.FinishReason != "stop" || resp.FinishReason == "" {
			t.Errorf("FinishReason = %q", resp.FinishReason)
		}
		if !bytes.Equal(resp.RawOutput, body) {
			t.Error("RawOutput 未保留原始位元組")
		}
		if resp.Data != nil {
			t.Error("未要求 OutputSchema 不應填 Data")
		}
		assertUsage(t, resp.Usage, fullUsage())
	})
}

// 空白、欄位順序與未知欄位都要原樣保留在 RawOutput。
func TestRawOutputKeepsBytes(t *testing.T) {
	t.Parallel()
	raw := map[rudy.Protocol]string{
		rudy.ChatCompletions: "{\n  \"x_vendor\" :  {\"b\":2,\"a\":1},\n \"id\":\"c1\",\"object\":\"chat.completion\",\"created\":1,\"model\":\"m\",\n \"choices\":[{\"index\":0,\"finish_reason\":\"stop\",\"message\":{\"role\":\"assistant\",\"content\":\"\\u5408\\u6210\"}}]\n}\n\n",
		rudy.Responses:       "{\n  \"x_vendor\" :  {\"b\":2,\"a\":1},\n \"id\":\"r1\",\"object\":\"response\",\"created_at\":1,\"model\":\"m\",\"status\":\"completed\",\n \"output\":[{\"type\":\"message\",\"id\":\"m1\",\"status\":\"completed\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"\\u5408\\u6210\",\"annotations\":[]}]}]\n}\n\n",
	}
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, []byte(raw[p.protocol])))
		resp, _, err := generate(t, newSource(f.endpoint(), p.protocol), f, textRequest())
		if err != nil {
			t.Fatal(err)
		}
		if resp.Text != "合成" {
			t.Errorf("Text = %q", resp.Text)
		}
		if string(resp.RawOutput) != raw[p.protocol] {
			t.Errorf("RawOutput 被改寫: %q", resp.RawOutput)
		}
	})
}

func TestEndpointTrailingSlash(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
		_, got, err := generate(t, newSource(f.endpoint()+"/", p.protocol), f, textRequest())
		if err != nil {
			t.Fatal(err)
		}
		assertRoute(t, p, got)
	})
}

// JSON 輸入以原文作為文字送出，Instruction 可省略。
func TestJSONInputWithoutInstruction(t *testing.T) {
	t.Parallel()
	const input = `{ "z": "合成",   "a": [1, 2] }`
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
		req := model.Request{Request: rudy.Request{Input: rudy.Input{JSON: json.RawMessage(input)}}}
		_, got, err := generate(t, newSource(f.endpoint(), p.protocol), f, req)
		if err != nil {
			t.Fatal(err)
		}
		sent := decode(t, got.body)
		if text := p.userText(sent); text != input {
			t.Errorf("JSON 輸入應以原文送出，實際 %q", text)
		}
		if v, ok := sent["instructions"]; ok && v != "" && v != nil {
			t.Errorf("省略 Instruction 卻送出 instructions=%v", v)
		}
		if messages, _ := sent["messages"].([]any); p.protocol == rudy.ChatCompletions && len(messages) != 1 {
			t.Errorf("省略 Instruction 應只有使用者訊息，實際 %d 則", len(messages))
		}
	})
}

// 純文字的先前輪次不需要 tools 能力，依序接在 Input 之後。
func TestPriorTextTurns(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
		req := textRequest()
		req.Turns = []model.Turn{{Text: "合成第一輪"}, {Text: "合成第二輪"}}
		_, got, err := generate(t, newSource(f.endpoint(), p.protocol), f, req)
		if err != nil {
			t.Fatal(err)
		}
		sent := decode(t, got.body)
		key := "messages"
		if p.protocol == rudy.Responses {
			key = "input"
		}
		items, _ := sent[key].([]any)
		if p.protocol == rudy.ChatCompletions && len(items) > 0 {
			items = items[1:] // system
		}
		if len(items) != 3 {
			t.Fatalf("%s 預期使用者與兩輪回覆共 3 則，實際 %d", key, len(items))
		}
		assertMessage(t, items[0], "user", secretInput)
		assertMessage(t, items[1], "assistant", "合成第一輪")
		assertMessage(t, items[2], "assistant", "合成第二輪")
	})
}

func TestUsage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		usage *usage
	}{
		{"缺漏", nil},
		{"空物件", &usage{}},
		{"僅輸入", &usage{input: new(int64(5))}},
		{"缺總量不自行相加", &usage{input: new(int64(5)), output: new(int64(2))}},
		{"明確的零", &usage{new(int64(3)), new(int64(0)), new(int64(3))}},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newFake(t, reply(200, p.reply(answer{text: "ok", usage: tc.usage})))
				resp, _, err := generate(t, newSource(f.endpoint(), p.protocol), f, textRequest())
				if err != nil {
					t.Fatal(err)
				}
				assertUsage(t, resp.Usage, tc.usage)
			})
		}
	})
}

func TestRefusal(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, p.reply(answer{refusal: "合成拒答", usage: fullUsage()})))
		resp, _, err := generate(t, newSource(f.endpoint(), p.protocol), f, textRequest())
		if err != nil {
			t.Fatalf("拒答的 error 應為 nil: %v", err)
		}
		assertStatus(t, resp.Status, rudy.StatusCompleted)
		if resp.Refusal != "合成拒答" || resp.Text != "" {
			t.Errorf("refusal=%q text=%q", resp.Refusal, resp.Text)
		}
		assertUsage(t, resp.Usage, fullUsage())
	})
}

func TestTruncationAndContentFilter(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, cut := range []string{"max_output_tokens", "content_filter"} {
			t.Run(cut, func(t *testing.T) {
				body := p.reply(answer{text: secretReply, cut: cut, usage: fullUsage()})
				f := newFake(t, reply(200, body))
				resp, _, err := generate(t, newSource(f.endpoint(), p.protocol), f, textRequest())
				assertStatus(t, resp.Status, rudy.StatusFailed)
				assertKinds(t, err, rudy.InvalidResponse)
				if d := sourceError(t, err); d.SourceCode != cut {
					t.Errorf("SourceCode = %q，預期 %q", d.SourceCode, cut)
				}
				if resp.Text != secretReply {
					t.Errorf("部分內容應保留，實際 %q", resp.Text)
				}
				if !bytes.Equal(resp.RawOutput, body) {
					t.Error("RawOutput 未保留")
				}
				if resp.FinishReason == "" {
					t.Error("缺少 FinishReason")
				}
				assertUsage(t, resp.Usage, fullUsage())
				assertNoLeak(t, err)
			})
		}
	})
}

// Responses 的 failed 狀態是已確認的失敗。無法對應的來源代碼歸為 Unavailable。
func TestResponsesFailedStatus(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"server_error", "synthetic_unmapped"} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			body := marshal(map[string]any{
				"id": "resp-synthetic", "object": "response", "created_at": 1, "model": modelName,
				"status": "failed", "output": []any{},
				"error": map[string]any{"code": code, "message": secretEcho},
			})
			f := newFake(t, reply(200, body))
			resp, _, err := generate(t, newSource(f.endpoint(), rudy.Responses), f, textRequest())
			assertStatus(t, resp.Status, rudy.StatusFailed)
			assertKinds(t, err, rudy.Unavailable)
			if d := sourceError(t, err); d.SourceCode != code {
				t.Errorf("SourceCode = %q", d.SourceCode)
			}
			assertNoLeak(t, err)
		})
	}
}

var schema = json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`)

func schemaRequest() model.Request {
	req := textRequest()
	req.OutputSchema = schema
	return req
}

func TestOutputSchema(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, text string
		check      rudy.CheckResult
		kind       rudy.ErrorKind // 零值表示沒有錯誤。
	}{
		{"符合", `{"ok":true}`, rudy.CheckResult{Status: rudy.Verified}, 0},
		{"不符結構仍解析", `{"other":1}`, schemaMismatch, rudy.VerificationFailed},
		{"非 JSON", secretReply, noUsableJSON, rudy.InvalidResponse},
		{"截斷的 JSON", `{"ok":`, noUsableJSON, rudy.InvalidResponse},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newFake(t, reply(200, p.reply(answer{text: tc.text})))
				source := newSource(f.endpoint(), p.protocol, rudy.CapabilityJSONSchema)
				resp, got, err := generate(t, source, f, schemaRequest())

				sent := decode(t, got.body)
				var format map[string]any
				if p.protocol == rudy.ChatCompletions {
					outer, _ := sent["response_format"].(map[string]any)
					if outer["type"] != "json_schema" {
						t.Fatalf("response_format = %v", sent["response_format"])
					}
					format, _ = outer["json_schema"].(map[string]any)
				} else {
					text, _ := sent["text"].(map[string]any)
					format, _ = text["format"].(map[string]any)
					if format["type"] != "json_schema" {
						t.Fatalf("text = %v", sent["text"])
					}
				}
				if name, _ := format["name"].(string); name == "" {
					t.Error("json_schema 缺少 name")
				}
				var want any
				json.Unmarshal(schema, &want)
				if !reflect.DeepEqual(format["schema"], want) {
					t.Errorf("schema = %v", format["schema"])
				}

				assertStatus(t, resp.Status, rudy.StatusCompleted)
				assertSchema(t, resp, err, tc.check, tc.kind)
				if resp.Text != tc.text {
					t.Errorf("Text = %q", resp.Text)
				}
				if tc.kind == rudy.InvalidResponse {
					if len(resp.Data) != 0 {
						t.Errorf("無效 JSON 不應填 Data: %q", resp.Data)
					}
					return
				}
				var gotData, wantData any
				json.Unmarshal([]byte(tc.text), &wantData)
				if json.Unmarshal(resp.Data, &gotData) != nil || !reflect.DeepEqual(gotData, wantData) {
					t.Errorf("Data = %q", resp.Data)
				}
			})
		}
	})
}

// 已宣告的附件能力要實際把資料送出，不得略過。
func TestDeclaredAttachmentsAreSent(t *testing.T) {
	t.Parallel()
	data := []byte("synthetic-attachment-bytes")
	cases := []struct {
		media string
		cap   rudy.Capability
	}{{"image/png", rudy.CapabilityImageInput}, {"application/pdf", rudy.CapabilityFileInput}}
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range cases {
			t.Run(string(tc.cap), func(t *testing.T) {
				f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
				req := textRequest()
				req.Attachments = []rudy.Attachment{{Name: "synthetic", MediaType: tc.media, Data: data}}
				resp, got, err := generate(t, newSource(f.endpoint(), p.protocol, tc.cap), f, req)
				if err != nil {
					t.Fatal(err)
				}
				assertStatus(t, resp.Status, rudy.StatusCompleted)
				// JSON 編碼可能把斜線跳脫，解碼後再比對。
				plain := fmt.Sprint(decode(t, got.body))
				if !strings.Contains(plain, base64.StdEncoding.EncodeToString(data)) {
					t.Error("請求未帶附件資料")
				}
				if p.userText(decode(t, got.body)) != secretInput {
					t.Error("附件不得取代輸入文字")
				}
			})
		}
	})
}

// SDK 慣用的環境變數不得改變目的地、身分或標頭。此測試改環境變數，不可平行。
func TestIgnoresSDKEnvironment(t *testing.T) {
	other := newFake(t, nil)
	t.Setenv("OPENAI_API_KEY", "synthetic-env-key")
	t.Setenv("OPENAI_BASE_URL", other.endpoint())
	t.Setenv("OPENAI_ORG_ID", "synthetic-env-org")
	t.Setenv("OPENAI_PROJECT_ID", "synthetic-env-project")
	for _, p := range protocols {
		for _, ref := range []string{"synthetic-ref", ""} {
			t.Run(p.name+"/ref="+ref, func(t *testing.T) {
				f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
				source := newSource(f.endpoint(), p.protocol)
				source.CredentialRef = ref
				_, got, err := generate(t, source, f, textRequest())
				if err != nil {
					t.Fatal(err)
				}
				want := ""
				if ref != "" {
					want = "Bearer " + secretKey
				}
				if h := got.header.Get("Authorization"); h != want {
					t.Errorf("Authorization 不符，含憑證=%v", h != "")
				}
				for _, name := range []string{"OpenAI-Organization", "OpenAI-Project"} {
					if got.header.Get(name) != "" {
						t.Errorf("帶出環境變數標頭 %s", name)
					}
				}
			})
		}
	}
	other.assertNoConnections(t)
}

func TestEnterpriseKeyHeader(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
		source := newSource(f.endpoint(), p.protocol)
		source.APIKeyHeader = "X-Synthetic-Key"
		_, got, err := generate(t, source, f, textRequest())
		if err != nil {
			t.Fatal(err)
		}
		if got.header.Get("X-Synthetic-Key") != secretKey || got.header.Get("Authorization") != "" {
			t.Error("企業金鑰標頭不符")
		}
	})
}

// 同一用戶端可並行使用，回覆不串線，憑證逐次取得。
func TestConcurrentGenerate(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		f := newFake(t, func(w http.ResponseWriter, _ *http.Request, _ int, body []byte) {
			var sent map[string]any
			json.Unmarshal(body, &sent)
			writeJSON(w, 200, p.reply(answer{text: "回覆:" + p.userText(sent)}))
		})
		source := newSource(f.endpoint(), p.protocol)
		keys := &resolver{value: func(n int) (string, error) { return "synthetic-rotating-" + strconv.Itoa(n), nil }}
		source.Runtime.Credentials = keys
		client := newClient(t, source)
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				input := "合成輸入" + strconv.Itoa(i)
				resp, err := client.Generate(t.Context(), model.Request{Request: rudy.Request{Input: rudy.Input{Text: input}}})
				if err != nil || resp.Text != "回覆:"+input {
					t.Errorf("第 %d 筆: text=%q err=%v", i, resp.Text, err)
				}
			})
		}
		wg.Wait()
		seen := map[string]bool{}
		for _, r := range f.requests() {
			seen[r.header.Get("Authorization")] = true
		}
		if f.count() != 8 || len(seen) != 8 {
			t.Errorf("實收 %d 次、不同憑證 %d 個，預期各 8", f.count(), len(seen))
		}
	})
}

// 端點只支援 JSON 物件模式時不送出 Schema，仍在本機核對。兩者都宣告時送出 Schema。
func TestOutputJSONObject(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, tc := range []struct {
			name, text   string
			capabilities []rudy.Capability
			format       string
			check        rudy.CheckResult
			kind         rudy.ErrorKind
		}{
			{"符合", `{"ok":true}`, []rudy.Capability{rudy.CapabilityJSONObject}, "json_object", rudy.CheckResult{Status: rudy.Verified}, 0},
			{"不符結構", `{"other":1}`, []rudy.Capability{rudy.CapabilityJSONObject}, "json_object", schemaMismatch, rudy.VerificationFailed},
			{"兩者皆有", `{"ok":true}`, []rudy.Capability{rudy.CapabilityJSONObject, rudy.CapabilityJSONSchema}, "json_schema", rudy.CheckResult{Status: rudy.Verified}, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newFake(t, reply(200, p.reply(answer{text: tc.text})))
				resp, got, err := generate(t, newSource(f.endpoint(), p.protocol, tc.capabilities...), f, schemaRequest())
				sent := decode(t, got.body)
				format, _ := sent["response_format"].(map[string]any)
				if p.protocol == rudy.Responses {
					text, _ := sent["text"].(map[string]any)
					format, _ = text["format"].(map[string]any)
				}
				if format["type"] != tc.format || tc.format == "json_object" && len(format) != 1 {
					t.Errorf("輸出格式 %v", format)
				}
				assertSchema(t, resp, err, tc.check, tc.kind)
			})
		}
	})
}
