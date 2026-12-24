package runner_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kywk/rudy"
)

func finished(data, text string) rudy.Result {
	res := rudy.Result{Status: rudy.StatusCompleted, Text: text, RawOutput: []byte(`[ "raw" ]`), Receipt: []byte(`{"r":1}`),
		Task:         &rudy.TaskRecord{TaskID: "task-1", Status: rudy.StatusCompleted},
		Verification: rudy.Verification{Status: rudy.Unverified, Schema: unchecked, Receipt: unchecked}}
	if data != "" {
		res.Data = []byte(data)
	}
	return res
}

func TestVerifyOutput(t *testing.T) {
	t.Parallel()
	receiptOK := func(r *rudy.Result) {
		r.Verification = rudy.Verification{Status: rudy.Verified, Schema: unchecked, Receipt: verified}
	}
	receiptBad := func(r *rudy.Result) {
		r.Verification = rudy.Verification{Status: rudy.VerificationFailedStatus, Reason: "invalid_receipt",
			Schema: unchecked, Receipt: check(rudy.VerificationFailedStatus, "invalid_receipt")}
	}
	for _, tc := range []struct {
		name       string
		data, text string
		schema     string
		edit       func(*rudy.Result)
		shape      rudy.CheckResult
		overall    rudy.CheckResult // 零值表示維持原整體。
		filled     string           // Data 應有的內容。
	}{
		{name: "符合", data: output, schema: schema, shape: verified, filled: output},
		{name: "符合且回條已驗", data: output, schema: schema, edit: receiptOK, shape: verified, filled: output},
		{name: "取自 Text", text: ` {"answer": 42} `, schema: schema, shape: verified, filled: ` {"answer": 42} `},
		{name: "Data 優先", data: output, text: `{"answer":0}`, schema: schema, shape: verified, filled: output},
		{name: "不符", data: `{"answer":41}`, schema: schema, shape: mismatch, overall: mismatch, filled: `{"answer":41}`},
		{name: "不符改掉已驗", data: `{}`, schema: schema, edit: receiptOK, shape: mismatch, overall: mismatch, filled: `{}`},
		{name: "整體已失敗保留原因", data: `{}`, schema: schema, edit: receiptBad, shape: mismatch, filled: `{}`},
		{name: "不是 JSON", text: "合成文字", schema: schema, shape: noJSON, overall: noJSON},
		{name: "沒有成果", schema: schema, shape: noJSON, overall: noJSON},
		{name: "JSON 後有雜訊", text: `{"answer":42} x`, schema: schema, shape: noJSON, overall: noJSON},
		{name: "兩個 JSON", text: `{"answer":42}{}`, schema: schema, shape: noJSON, overall: noJSON},
		// 數值不經浮點數轉換。
		{name: "大整數相等", data: `{"n":9007199254740993}`, schema: `{"properties":{"n":{"const":9007199254740993}}}`, shape: verified, filled: `{"n":9007199254740993}`},
		{name: "大整數超過上限", data: `{"n":9007199254740993}`, schema: `{"properties":{"n":{"maximum":9007199254740992}}}`, shape: mismatch, overall: mismatch, filled: `{"n":9007199254740993}`},
		// 方言。
		{name: "預設 2020-12", data: `[1]`, schema: `{"prefixItems":[{"type":"string"}]}`, shape: mismatch, overall: mismatch, filled: `[1]`},
		{name: "draft-04", data: `3`, schema: `{"$schema":"http://json-schema.org/draft-04/schema#","maximum":3,"exclusiveMaximum":true}`, shape: mismatch, overall: mismatch, filled: `3`},
		{name: "draft-06", data: `3`, schema: `{"$schema":"http://json-schema.org/draft-06/schema#","exclusiveMaximum":3}`, shape: mismatch, overall: mismatch, filled: `3`},
		{name: "draft-07 陣列 items", data: `[1]`, schema: `{"$schema":"http://json-schema.org/draft-07/schema#","items":[{"type":"string"}]}`, shape: mismatch, overall: mismatch, filled: `[1]`},
		{name: "draft-07 不認得 prefixItems", data: `[1]`, schema: `{"$schema":"http://json-schema.org/draft-07/schema#","prefixItems":[{"type":"string"}]}`, shape: verified, filled: `[1]`},
		{name: "2019-09", data: `{"a":1}`, schema: `{"$schema":"https://json-schema.org/draft/2019-09/schema","dependentRequired":{"a":["b"]}}`, shape: mismatch, overall: mismatch, filled: `{"a":1}`},
		{name: "2020-12 format 只是註記", data: `"x"`, schema: `{"format":"email"}`, shape: verified, filled: `"x"`},
		{name: "文件內 $ref", data: `1`, schema: `{"$defs":{"s":{"type":"string"}},"$ref":"#/$defs/s"}`, shape: mismatch, overall: mismatch, filled: `1`},
		// 內建的標準 Schema 可引用，不需連線。
		{name: "引用 2020-12 標準 Schema", data: `{"type":"string"}`, schema: `{"$ref":"https://json-schema.org/draft/2020-12/schema"}`, shape: verified, filled: `{"type":"string"}`},
		{name: "引用 2020-12 標準 Schema 不符", data: `{"type":123}`, schema: `{"$ref":"https://json-schema.org/draft/2020-12/schema"}`, shape: mismatch, overall: mismatch, filled: `{"type":123}`},
		{name: "引用 draft-07 標準 Schema", data: `{"type":123}`, schema: `{"properties":{"type":{}},"allOf":[{"$ref":"http://json-schema.org/draft-07/schema#"}]}`, shape: mismatch, overall: mismatch, filled: `{"type":123}`},
		// pattern 採 Go 正規表示式。
		{name: "Go 正規表示式旗標", data: `"ABC"`, schema: `{"pattern":"(?i)^abc$"}`, shape: verified, filled: `"ABC"`},
		// 指數絕對值超過 4096 的數值不接受。
		{name: "指數 4096", data: `1e4096`, schema: `{"type":"number"}`, shape: verified, filled: `1e4096`},
		{name: "負指數 4096", data: `1e-4096`, schema: `{"type":"number"}`, shape: verified, filled: `1e-4096`},
		{name: "指數 4097", data: `1e4097`, schema: `{"type":"number"}`, shape: mismatch, overall: mismatch, filled: `1e4097`},
		{name: "負指數 4097", data: `-1E-4097`, schema: `{"type":"number"}`, shape: mismatch, overall: mismatch, filled: `-1E-4097`},
		{name: "深層的超大指數", data: `{"a":[1,1e+5000]}`, schema: `{}`, shape: mismatch, overall: mismatch, filled: `{"a":[1,1e+5000]}`},
		{name: "超大指數在 Text", text: `[1e999999999]`, schema: `{"type":"array"}`, shape: mismatch, overall: mismatch},
		{name: "字串中的指數不受限", data: `"1e9999"`, schema: `{"type":"string"}`, shape: verified, filled: `"1e9999"`},
		{name: "文件內嵌資源", data: `1`, schema: `{"$id":"https://schema.invalid/root","$defs":{"s":{"$id":"item","type":"string"}},"$ref":"item"}`, shape: mismatch, overall: mismatch, filled: `1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := finished(tc.data, tc.text)
			if tc.edit != nil {
				tc.edit(&in)
			}
			before := clone(in)
			got, err := rudy.VerifyOutput(in, []byte(tc.schema))
			switch tc.shape {
			case verified:
				if err != nil {
					t.Errorf("應通過：%v", err)
				}
			case mismatch:
				wantKind(t, err, rudy.VerificationFailed, rudy.ReasonOutputMismatch)
			default:
				wantKind(t, err, rudy.InvalidResponse, rudy.ReasonOutputInvalid)
			}
			overall := tc.overall
			if overall.Status == "" {
				overall = check(before.Verification.Status, before.Verification.Reason)
			}
			wantVerification(t, got.Verification, overall, tc.shape, before.Verification.Receipt)
			if tc.filled != "" && string(got.Data) != tc.filled {
				t.Errorf("Data = %q，應為 %q", got.Data, tc.filled)
			}
			if got.Status != rudy.StatusCompleted || string(got.RawOutput) != string(before.RawOutput) ||
				string(got.Receipt) != string(before.Receipt) || got.Task == nil || *got.Task != *before.Task {
				t.Errorf("不得改變狀態、原件、回條與紀錄：%+v", got)
			}
			if !reflect.DeepEqual(in, before) {
				t.Errorf("修改了傳入的結果：%+v", in)
			}
		})
	}
}

func clone(r rudy.Result) rudy.Result {
	task := *r.Task
	r.Task = &task
	r.Data, r.RawOutput, r.Receipt = append(json.RawMessage(nil), r.Data...), append([]byte(nil), r.RawOutput...), append([]byte(nil), r.Receipt...)
	return r
}

// 未完成的結果與空 Schema 原樣回傳。
func TestVerifyOutputSkips(t *testing.T) {
	t.Parallel()
	for _, status := range []rudy.Status{rudy.StatusNotSent, rudy.StatusRejected, rudy.StatusAccepted,
		rudy.StatusFailed, rudy.StatusCancelled, rudy.StatusUnknown} {
		in := finished("", "合成文字")
		in.Status = status
		got, err := rudy.VerifyOutput(in, []byte(schema))
		if err != nil || !reflect.DeepEqual(got, in) {
			t.Errorf("%s：%+v, %v", status, got, err)
		}
	}
	for _, empty := range []json.RawMessage{nil, {}} {
		in := finished("", `{"answer":42}`)
		got, err := rudy.VerifyOutput(in, empty)
		if err != nil || !reflect.DeepEqual(got, in) {
			t.Errorf("空 Schema：%+v, %v", got, err)
		}
	}
}

// 無法編譯、不認得方言或引用外部文件時為 InvalidRequest，不連線、不讀檔。
func TestVerifyOutputBadSchema(t *testing.T) {
	t.Parallel()
	tr := newTrap(t)
	file := filepath.Join(t.TempDir(), "external.json")
	if err := os.WriteFile(file, []byte(`{"type":"object"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	local := (&url.URL{Scheme: "file", Path: file}).String()
	for name, bad := range map[string]string{
		"不是 JSON": `{`, "null": `null`, "布林": `true`, "陣列": `[]`, "字串": `"object"`,
		"型別錯誤":                    `{"type":123}`,
		"錯誤樣式":                    `{"pattern":"("}`,
		"找不到內部參照":                 `{"$ref":"#/$defs/none"}`,
		"網路參照":                    `{"$ref":"` + tr.url() + `/s.json"}`,
		"檔案參照":                    `{"$ref":"` + local + `"}`,
		"相對參照":                    `{"$ref":"other.json"}`,
		"條件分支內的網路參照":              `{"if":{"$ref":"` + tr.url() + `/c.json"}}`,
		"單一詞彙 2020-12":            `{"$schema":"https://json-schema.org/draft/2020-12/meta/validation","type":"object"}`,
		"單一詞彙 2019-09":            `{"$schema":"https://json-schema.org/draft/2019-09/meta/core"}`,
		"json-schema.org 上不存在的文件": `{"$ref":"https://json-schema.org/synthetic/none"}`,
		"上限指數過大":                  `{"maximum":1e4097}`,
		"常數指數過小":                  `{"properties":{"a":{"const":1e-4097}}}`,
		"lookahead":               `{"pattern":"a(?=b)"}`,
		"屬性名稱的 lookahead":         `{"patternProperties":{"(?!a)":{}}}`,
		"不認得的方言":                  `{"$schema":"` + tr.url() + `/dialect","type":"object"}`,
		"本機方言":                    `{"$schema":"` + local + `"}`,
		"draft-07 網路參照":           `{"$schema":"http://json-schema.org/draft-07/schema#","properties":{"a":{"$ref":"` + tr.url() + `/d.json"}}}`,
		"合成結構標記 帶欄位名的錯誤":          `{"properties":{"合成欄位甲":{"type":"合成結構標記"}}}`,
	} {
		in := finished(output, "")
		got, err := rudy.VerifyOutput(in, []byte(bad))
		if !errors.Is(err, rudy.InvalidRequest) || !reflect.DeepEqual(got, in) {
			t.Errorf("%s：%+v, %v", name, got, err)
		}
		noSchemaText(t, err)
	}
	if tr.connections(t) != 0 {
		t.Error("不得連線取得 Schema")
	}
}

// noSchemaText 核對錯誤不含 Schema、資料或欄位路徑。
func noSchemaText(t *testing.T, err error) {
	t.Helper()
	var e *rudy.Error
	if !errors.As(err, &e) {
		t.Errorf("錯誤 %v 不是 *rudy.Error", err)
		return
	}
	for _, secret := range []string{"合成結構標記", "合成欄位甲", "合成資料值", "schema.json", ".json"} {
		if strings.Contains(err.Error()+e.Reason+e.SourceCode+e.TraceID, secret) {
			t.Errorf("錯誤洩漏 %q：%v %+v", secret, err, e)
		}
	}
}

func TestVerifyOutputErrorsHideContent(t *testing.T) {
	t.Parallel()
	for _, data := range []string{`{"合成欄位甲":"合成資料值"}`, `合成資料值`} {
		_, err := rudy.VerifyOutput(finished("", data), []byte(`{"title":"合成結構標記","properties":{"合成欄位甲":{"type":"integer"}}}`))
		if err == nil {
			t.Fatal("應失敗")
		}
		noSchemaText(t, err)
	}
}
