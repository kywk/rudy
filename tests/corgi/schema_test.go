// RU-16：受管任務的結構驗證與業務契約（docs/tracking/p5-run.md）。
package corgi_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

const (
	passingSchema = `{"type":"object","required":["answer"],"properties":{"answer":{"const":42}}}`
	failingSchema = `{"type":"object","required":["合成欄位甲"]}`
)

func schemaReq(id, schema string) rudy.Request {
	r := req(id)
	r.OutputSchema = []byte(schema)
	return r
}

// completedOps 是能在送件操作中取得完成結果的兩種方式。
// 重送相同訊息時 Gateway 沿用已完成的任務。
var completedOps = []struct {
	name string
	run  func(*testing.T, *rig, *corgi.Client, rudy.Request) (rudy.Result, error)
}{
	{"send", func(t *testing.T, g *rig, c *corgi.Client, r rudy.Request) (rudy.Result, error) {
		first, err := c.Send(t.Context(), r)
		if err != nil || first.Status != rudy.StatusAccepted || first.Verification.Schema.Status != rudy.Unverified {
			t.Fatalf("首次送件：%+v, %v", first, err)
		}
		// 依紀錄查件沒有 Schema，不驗證。
		got, err := c.Get(t.Context(), *first.Task)
		if err != nil || got.Verification.Schema.Status != rudy.Unverified {
			t.Fatalf("Get：%+v, %v", got, err)
		}
		return c.Send(t.Context(), r)
	}},
	{"stream", func(t *testing.T, _ *rig, c *corgi.Client, r rudy.Request) (rudy.Result, error) {
		return c.Stream(t.Context(), r, rudy.RunOptions{})
	}},
}

// 專用介面只附結構的錯誤，回條結果仍保留。整體原已 failed 時保留原因。
func TestSchemaWithReceipt(t *testing.T) {
	t.Parallel()
	passed := rudy.CheckResult{Status: rudy.Verified}
	rejected := rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonOutputMismatch}
	for _, tc := range []struct {
		name    string
		state   rudytest.ReceiptState
		policy  rudy.ReceiptPolicy
		noKeys  bool
		receipt rudy.CheckResult
	}{
		{"回條有效", rudytest.ReceiptValid, "", false, passed},
		{"回條不符", rudytest.ReceiptTampered, "", false, rudy.CheckResult{Status: rudy.VerificationFailedStatus, Reason: rudy.ReasonReceiptInvalid}},
		{"允許缺回條", rudytest.ReceiptMissing, rudy.ReceiptIfPresent, false, rudy.CheckResult{Status: rudy.Unverified, Reason: rudy.ReasonReceiptMissing}},
		{"公鑰取不到", rudytest.ReceiptValid, "", true, rudy.CheckResult{Status: rudy.Unverified, Reason: rudy.ReasonKeysUnavailable}},
	} {
		for _, match := range []bool{true, false} {
			for _, op := range completedOps {
				if tc.noKeys && op.name == "send" {
					continue // 重送前的名片核對也需要公鑰。
				}
				name := tc.name + map[bool]string{true: "/符合/", false: "/不符/"}[match] + op.name
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					r := dataReply(output)
					r.Receipt = tc.state
					g := newRig(t, r)
					if tc.noKeys {
						// 名片驗證照常取公鑰，查件之後的回條驗證取不到。
						g.set(rudytest.Get, func(c *call) {
							g.set(rudytest.Keys, func(c *call) { c.send(403, "application/problem+json", `{}`) })
							c.pass()
						})
					}
					source := g.source
					source.ReceiptPolicy = tc.policy
					schema, check := passingSchema, passed
					if !match {
						schema, check = failingSchema, rejected
					}
					res, err := op.run(t, g, newClient(t, source), schemaReq("s", schema))
					if match {
						if err != nil {
							t.Errorf("不應有錯誤：%v", err)
						}
					} else {
						wantCode(t, err, rudy.VerificationFailed, rudy.ReasonOutputMismatch)
						if strings.Contains(err.Error()+details(t, err).Reason, "合成欄位甲") {
							t.Errorf("錯誤含 Schema 內容：%v", err)
						}
					}
					overall := tc.receipt
					if !match && overall.Status != rudy.VerificationFailedStatus {
						overall = check
					}
					want := rudy.Verification{Status: overall.Status, Reason: overall.Reason, Schema: check, Receipt: tc.receipt}
					if res.Verification != want {
						t.Errorf("驗證 %+v，應為 %+v", res.Verification, want)
					}
					if res.Status != rudy.StatusCompleted || string(res.Data) != output || (len(res.Receipt) != 0) != (tc.state != rudytest.ReceiptMissing) {
						t.Errorf("%+v", res)
					}
					if n := len(g.TaskIDs()); n != 1 {
						t.Errorf("任務 %d 個", n)
					}
				})
			}
		}
	}
}

// 完成後查件失敗時保留查件的錯誤，不驗證結構。
func TestSchemaKeepsQueryError(t *testing.T) {
	t.Parallel()
	g := newRig(t, dataReply(output))
	g.Fail(rudytest.Get, rudytest.Forbidden())
	res, err := g.client().Stream(t.Context(), schemaReq("q", failingSchema), rudy.RunOptions{})
	want(t, err, rudy.PermissionDenied)
	if errors.Is(err, rudy.VerificationFailed) || res.Status != rudy.StatusCompleted || res.Verification.Schema.Status != rudy.Unverified {
		t.Errorf("%+v, %v", res, err)
	}
}

func TestSchemaObserved(t *testing.T) {
	t.Parallel()
	g := newRig(t, dataReply(output))
	rec := &recorder{}
	source := g.source
	source.Runtime.Observer = rec
	newClient(t, source).Stream(t.Context(), schemaReq("o", failingSchema), rudy.RunOptions{})
	if len(rec.got) != 1 || rec.got[0].Verification != rudy.VerificationFailedStatus || rec.got[0].ErrorKind != rudy.VerificationFailed ||
		!rec.got[0].Failed || rec.got[0].Status != rudy.StatusCompleted {
		t.Errorf("%+v", rec.got)
	}
}

// submitOps 是兩種送件。
var submitOps = []struct {
	name string
	run  func(context.Context, *corgi.Client, rudy.Request) (rudy.Result, error)
}{
	{"send", func(ctx context.Context, c *corgi.Client, r rudy.Request) (rudy.Result, error) { return c.Send(ctx, r) }},
	{"stream", func(ctx context.Context, c *corgi.Client, r rudy.Request) (rudy.Result, error) {
		return c.Stream(ctx, r, rudy.RunOptions{})
	}},
}

// Schema 無法使用時零連線、不取憑證。
func TestSchemaRejectedBeforeSending(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	creds := &counter{}
	source := g.source
	source.Runtime.Credentials = creds
	c := newClient(t, source)
	for _, bad := range []string{`true`, `{"type":123}`, `{"$ref":"other.json"}`, `{"$schema":"https://schema.invalid/dialect"}`} {
		for _, op := range submitOps {
			res, err := op.run(t.Context(), c, schemaReq("bad", bad))
			if !errors.Is(err, rudy.InvalidRequest) || unknown(err) || res.Status != rudy.StatusNotSent || res.Task != nil {
				t.Errorf("%s %s：%+v, %v", bad, op.name, res, err)
			}
		}
	}
	if len(g.Requests()) != 0 || creds.count() != 0 {
		t.Errorf("請求 %d，憑證 %d", len(g.Requests()), creds.count())
	}
}

func works(g *rig) int { return g.Count(rudytest.Send) + g.Count(rudytest.Stream) }

// refusedByContract 核對契約拒絕：未送件、沒有紀錄。
func refusedByContract(t *testing.T, g *rig, res rudy.Result, err error, sent int) {
	t.Helper()
	wantCode(t, err, rudy.InvalidRequest, "input_contract_mismatch")
	if unknown(err) || res.Status != rudy.StatusNotSent || res.Task != nil || works(g) != sent {
		t.Errorf("%+v，送件 %d 次", res, works(g))
	}
}

// 驗證對象與 Gateway 交給 Agent 的任務輸入相同。
func TestContractInput(t *testing.T) {
	t.Parallel()
	const big = `{"n":9007199254740993}`
	for _, tc := range []struct {
		name     string
		input    rudy.Input
		contract string
		ok       bool
	}{
		{"JSON 片段", rudy.Input{JSON: []byte(`{"q":1}`)}, `{"const":{"q":1}}`, true},
		{"JSON 不符", rudy.Input{JSON: []byte(`{"q":2}`)}, `{"const":{"q":1}}`, false},
		{"JSON 陣列", rudy.Input{JSON: []byte(`[1,2]`)}, `{"const":[1,2]}`, true},
		{"JSON 純量", rudy.Input{JSON: []byte(`7`)}, `{"type":"integer"}`, true},
		{"文字片段", rudy.Input{Text: "合成輸入"}, `{"const":{"text":"合成輸入"}}`, true},
		{"文字不是字串本身", rudy.Input{Text: "合成輸入"}, `{"type":"string"}`, false},
		{"布林 true", rudy.Input{Text: "x"}, `true`, true},
		{"布林 false", rudy.Input{Text: "x"}, `false`, false},
		{"null 表示沒有契約", rudy.Input{Text: "x"}, `null`, true},
		{"大整數相符", rudy.Input{JSON: []byte(big)}, `{"properties":{"n":{"const":9007199254740993}}}`, true},
		{"大整數超過", rudy.Input{JSON: []byte(big)}, `{"properties":{"n":{"maximum":9007199254740992}}}`, false},
		{"預設 2020-12", rudy.Input{JSON: []byte(`[1]`)}, `{"prefixItems":[{"type":"string"}]}`, false},
		{"引用標準 Schema", rudy.Input{JSON: []byte(`{"type":"string"}`)}, `{"$ref":"https://json-schema.org/draft/2020-12/schema"}`, true},
		{"引用標準 Schema 不符", rudy.Input{JSON: []byte(`{"type":123}`)}, `{"$ref":"https://json-schema.org/draft/2020-12/schema"}`, false},
		{"draft-07", rudy.Input{JSON: []byte(`[1]`)}, `{"$schema":"http://json-schema.org/draft-07/schema#","items":[{"type":"string"}]}`, false},
	} {
		for _, op := range submitOps {
			t.Run(tc.name+"/"+op.name, func(t *testing.T) {
				t.Parallel()
				g := newRig(t)
				g.SetInputContract([]byte(tc.contract))
				r := req("c")
				r.Input = tc.input
				res, err := op.run(t.Context(), g.client(), r)
				if !tc.ok {
					refusedByContract(t, g, res, err, 0)
					if strings.Contains(err.Error()+details(t, err).Reason, "合成輸入") {
						t.Errorf("錯誤含輸入：%v", err)
					}
					return
				}
				if err != nil || res.Task == nil || works(g) != 1 {
					t.Errorf("%+v, %v，送件 %d 次", res, err, works(g))
				}
			})
		}
	}
}

// 多個片段時驗證 {"parts": […]}，內容為實際送出的片段。
func TestContractParts(t *testing.T) {
	t.Parallel()
	attachment := []rudy.Attachment{{Name: "a.bin", MediaType: "text/csv", Data: []byte("a,b")}}
	for name, edit := range map[string]func(*rudy.Request){
		"指示與 JSON": func(r *rudy.Request) { r.Instruction = "指示" },
		"指示與文字":    func(r *rudy.Request) { r.Instruction, r.Input = "指示", rudy.Input{Text: "輸入"} },
		"JSON 與附件": func(r *rudy.Request) { r.Attachments = attachment },
		"全部":       func(r *rudy.Request) { r.Instruction, r.Attachments = "指示", attachment },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			c := g.client()
			r := req("first")
			edit(&r)
			if _, err := c.Send(t.Context(), r); err != nil {
				t.Fatal(err)
			}
			var sent struct {
				Message struct {
					Parts []json.RawMessage `json:"parts"`
				} `json:"message"`
			}
			if err := json.Unmarshal(g.Requests(rudytest.Send)[0].Body, &sent); err != nil || len(sent.Message.Parts) < 2 {
				t.Fatalf("%v：%v", sent, err)
			}
			exact, _ := json.Marshal(map[string]any{"const": map[string]any{"parts": sent.Message.Parts}})
			g.SetInputContract(exact)
			r.MessageID = "msg-second"
			if _, err := c.Send(t.Context(), r); err != nil {
				t.Errorf("送出的片段應符合：%v（%s）", err, exact)
			}
			fewer, _ := json.Marshal(map[string]any{"const": map[string]any{"parts": sent.Message.Parts[1:]}})
			g.SetInputContract(fewer)
			r.MessageID = "msg-third"
			res, err := c.Send(t.Context(), r)
			refusedByContract(t, g, res, err, 2)
		})
	}
}

// 契約無法編譯或引用外部文件時為 UnsupportedCapability。Resolve 與 Discover 不驗證契約。
func TestContractUnusable(t *testing.T) {
	t.Parallel()
	for name, contract := range map[string]string{
		"型別錯誤":      `{"type":123}`,
		"網路參照":      `{"$ref":"https://schema.invalid/s.json"}`,
		"相對參照":      `{"$ref":"other.json"}`,
		"檔案參照":      `{"$ref":"file:///etc/hosts"}`,
		"單一詞彙":      `{"$schema":"https://json-schema.org/draft/2020-12/meta/validation"}`,
		"指數過大":      `{"maximum":1e4097}`,
		"lookahead": `{"pattern":"a(?=b)"}`,
		"不認得的方言":    `{"$schema":"https://schema.invalid/dialect"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t)
			g.SetInputContract([]byte(contract))
			c := g.client()
			if _, err := c.Resolve(t.Context()); err != nil {
				t.Errorf("Resolve：%v", err)
			}
			if _, err := c.Discover(t.Context()); err != nil {
				t.Errorf("Discover：%v", err)
			}
			for _, op := range submitOps {
				res, err := op.run(t.Context(), c, req("u"))
				want(t, err, rudy.UnsupportedCapability)
				if unknown(err) || res.Status != rudy.StatusNotSent || res.Task != nil || works(g) != 0 {
					t.Errorf("%s：%+v，送件 %d 次", op.name, res, works(g))
				}
			}
		})
	}
}

// 契約在名片核對之後。
func TestContractAfterCard(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.SetInputContract([]byte(`false`))
	g.SetCard(rudytest.CardTampered)
	for _, op := range submitOps {
		res, err := op.run(t.Context(), g.client(), req("a"))
		want(t, err, rudy.VerificationFailed)
		if res.Status != rudy.StatusNotSent || works(g) != 0 {
			t.Errorf("%+v", res)
		}
	}
}
