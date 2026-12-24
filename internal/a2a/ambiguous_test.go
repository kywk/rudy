package a2a

import (
	"encoding/json"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

const (
	working   = `"state":"TASK_STATE_WORKING"`
	completed = `"state":"TASK_STATE_COMPLETED"`
)

// 欄位重複或只有大小寫不同時，該部分不採用，已確認的識別碼與狀態仍保留。
func TestDecodeRejectsAmbiguousFields(t *testing.T) {
	task := func(more string) string { return `{"task":{"id":"t",` + more + `}}` }
	message := func(fields string) string { return `{"message":{"role":"ROLE_AGENT",` + fields + `}}` }
	const a, b = `[{"text":"a"}]`, `[{"text":"b"}]`
	for name, test := range map[string]struct {
		in, id string
		status rudy.Status
	}{
		"外層任務":     {`{"task":{"id":"t","status":{` + working + `}},"TASK":{"id":"u","status":{` + completed + `}}}`, "", rudy.StatusUnknown},
		"外層空值":     {`{"task":{"id":"t","status":{` + working + `}},"Message":null,"message":null}`, "", rudy.StatusUnknown},
		"訊息片段":     {message(`"parts":` + a + `,"PARTS":` + b), "", rudy.StatusUnknown},
		"訊息片段重複":   {message(`"parts":` + a + `,"parts":` + a), "", rudy.StatusUnknown},
		"跳脫字元":     {message(`"parts":` + a + `,"\u0070arts":` + b), "", rudy.StatusUnknown},
		"特殊大小寫":    {message(`"parts":` + a + `,"partſ":` + b), "", rudy.StatusUnknown},
		"角色":       {message(`"Role":"ROLE_USER","parts":` + a), "", rudy.StatusUnknown},
		"片段內容":     {message(`"parts":[{"text":"a","Text":"b"}]`), "", rudy.StatusUnknown},
		"片段資料":     {message(`"parts":[{"data":1,"DATA":2}]`), "", rudy.StatusUnknown},
		"metadata": {message(`"parts":` + a + `,"metadata":{},"Metadata":{}`), "", rudy.StatusUnknown},
		"任務識別碼":    {task(`"ID":"u","status":{` + completed + `}`), "", rudy.StatusUnknown},
		"任務狀態":     {task(`"status":{` + working + `},"Status":{` + completed + `}`), "", rudy.StatusUnknown},
		"狀態值":      {task(`"status":{` + working + `,"STATE":"TASK_STATE_COMPLETED"}`), "t", rudy.StatusAccepted},
		"狀態訊息":     {task(`"status":{` + completed + `,"message":{"parts":` + a + `,"Parts":` + b + `}}`), "t", rudy.StatusCompleted},
		"有成果的狀態訊息": {task(`"status":{` + completed + `,"message":{"parts":` + a + `,"Parts":` + b + `}},"artifacts":[]`), "t", rudy.StatusCompleted},
		"成果片段":     {task(`"status":{` + completed + `},"artifacts":[{"parts":` + a + `,"PARTS":` + b + `}]`), "t", rudy.StatusCompleted},
		"歷史訊息":     {task(`"status":{` + completed + `},"history":[{"parts":` + a + `,"PARTS":` + b + `}]`), "t", rudy.StatusCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := decodeReply([]byte(test.in))
			if ok || got.TaskID != test.id || got.Status != test.status || got.Text != "" || got.Data != nil || strings.Contains(string(got.RawOutput), "text") {
				t.Fatalf("%v %+v", ok, got)
			}
		})
	}
}

// 業務資料與 metadata 的內容由消費端定義，名稱只有大小寫不同也原樣交付。
func TestDecodeKeepsBusinessNames(t *testing.T) {
	const data, metadata = `{"id":1,"ID":2,"parts":[{"text":1,"TEXT":2}],"id":3}`, `{"k":{"a":1,"A":2},"K":3}`
	const artifact = `{"artifactId":"a","metadata":` + metadata + `,"parts":[{"data":` + data + `,"metadata":` + metadata + `}]}`
	for name, in := range map[string]string{
		"訊息": `{"message":{"role":"ROLE_AGENT","metadata":` + metadata + `,"parts":[{"data":` + data + `}]}}`,
		"任務": `{"task":{"id":"t","metadata":` + metadata + `,"status":{` + completed + `},"artifacts":[` + artifact + `],"vendor":` + data + `}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := decodeReply([]byte(in))
			if !ok || string(got.Data) != data || string(got.Metadata["k"]) != `{"a":1,"A":2}` || string(got.Metadata["K"]) != "3" {
				t.Fatalf("%v %+v", ok, got)
			}
		})
	}
	a := assembly{base: NewResult(rudy.StatusUnknown)}
	if _, ok := a.apply([]byte(`{"artifactUpdate":{"taskId":"t","artifact":` + artifact + `}}`)); !ok || string(a.Result().Data) != data {
		t.Fatalf("%v %+v", ok, a.Result())
	}
}

// 立即回覆須明確來自 Agent。
func TestDecodeRequiresAgentRole(t *testing.T) {
	for _, role := range []string{``, `"role":"ROLE_USER",`, `"role":"agent",`, `"role":"ROLE_UNSPECIFIED",`, `"role":null,`, `"role":2,`} {
		raw := []byte(`{"message":{` + role + `"parts":[{"text":"a"}]}}`)
		if got, ok := decodeReply(raw); ok || got.Status != rudy.StatusUnknown || got.Text != "" || got.RawOutput != nil {
			t.Errorf("%s：%v %+v", role, ok, got)
		}
		a := assembly{base: NewResult(rudy.StatusUnknown)}
		if _, ok := a.apply(raw); ok || a.Done() || a.Result().Status != rudy.StatusUnknown {
			t.Errorf("串流 %s：%v %+v", role, ok, a.Result())
		}
	}
}

// 有歧義的事件不得交付，也不得改變先前確認的狀態與成果。
func TestAssemblyRejectsAmbiguousEvents(t *testing.T) {
	const first = `{"artifactUpdate":{"taskId":"t","artifact":{"artifactId":"a","parts":[{"text":"x"}]}}}`
	for name, event := range map[string]string{
		"事件種類":  `{"statusUpdate":{"taskId":"t","status":{` + working + `}},"StatusUpdate":{"taskId":"t","status":{` + completed + `}}}`,
		"任務識別碼": `{"statusUpdate":{"taskId":"u","TaskID":"t","status":{` + completed + `}}}`,
		"狀態":    `{"statusUpdate":{"taskId":"t","status":{` + working + `},"STATUS":{` + completed + `}}}`,
		"狀態值":   `{"statusUpdate":{"taskId":"t","status":{` + working + `,"State":"TASK_STATE_COMPLETED"}}}`,
		"任務狀態值": `{"task":{"id":"t","status":{` + working + `,"State":"TASK_STATE_COMPLETED"}}}`,
		"成果":    `{"artifactUpdate":{"taskId":"t","artifact":{"artifactId":"a","parts":[{"text":"y"}]},"Artifact":{"artifactId":"a","parts":[{"text":"z"}]}}}`,
		"接續":    `{"artifactUpdate":{"taskId":"t","append":false,"APPEND":true,"artifact":{"artifactId":"a","parts":[{"text":"y"}]}}}`,
		"成果識別碼": `{"artifactUpdate":{"taskId":"t","artifact":{"artifactId":"b","ArtifactId":"a","parts":[{"text":"y"}]}}}`,
		"片段":    `{"artifactUpdate":{"taskId":"t","artifact":{"artifactId":"a","parts":[{"text":"y","TEXT":"z"}]}}}`,
		"過程訊息":  `{"message":{"taskId":"u","taskid":"t","role":"ROLE_AGENT","parts":[{"text":"y"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			a := assembly{base: NewResult(rudy.StatusUnknown)}
			if _, ok := a.apply([]byte(first)); !ok {
				t.Fatal("首筆事件未採用")
			}
			_, ok := a.apply([]byte(event))
			if got := a.Result(); ok || a.Done() || got.TaskID != "t" || got.Status != rudy.StatusAccepted || got.Text != "x" {
				t.Fatalf("%v %v %+v", ok, a.Done(), got)
			}
		})
	}
	// 只有狀態訊息有歧義時，狀態仍已確認。
	a := assembly{base: NewResult(rudy.StatusUnknown)}
	_, ok := a.apply([]byte(`{"statusUpdate":{"taskId":"t","status":{` + completed + `,"message":{"parts":[],"PARTS":[]}}}}`))
	if got := a.Result(); ok || !a.Done() || got.Status != rudy.StatusCompleted {
		t.Fatalf("%v %+v", ok, got)
	}
}

// 有歧義的錯誤物件不能證明來源未執行，否則呼叫端可能重送。
func TestAmbiguousFaultStaysUnknown(t *testing.T) {
	const info = `"@type":"type.googleapis.com/google.rpc.ErrorInfo","domain":"a2a-protocol.org"`
	ex := &exchange{sent: true, status: http.StatusOK, header: http.Header{}}
	check := func(name string, status rudy.Status, err error) {
		t.Helper()
		if detail, ok := err.(*rudy.Error); !ok || status != rudy.StatusUnknown || detail.Kind != rudy.InvalidResponse {
			t.Errorf("%s：%s %v", name, status, err)
		}
	}
	for _, body := range []string{
		`{"jsonrpc":"2.0","error":{"code":-32603,"CODE":-32602}}`,
		`{"jsonrpc":"2.0","error":null,"Error":{"code":-32602}}`,
		`{"jsonrpc":"2.0","result":{"id":"t"},"RESULT":{"id":"u"}}`,
	} {
		_, status, err := ex.rpcResult([]byte(body))
		check(body, status, err)
	}
	for _, body := range []string{
		`{"error":{"details":[{` + info + `,"reason":"OTHER","Reason":"TASK_NOT_FOUND"}]}}`,
		`{"error":{"details":[],"Details":[{` + info + `,"reason":"TASK_NOT_FOUND"}]}}`,
		`{"error":{},"ERROR":{"details":[{` + info + `,"reason":"TASK_NOT_FOUND"}]}}`,
	} {
		status, err := ex.restFault([]byte(body))
		check(body, status, err)
		if reason := restReason([]byte(body)); reason != "" {
			t.Errorf("%s：採用原因 %s", body, reason)
		}
	}
}

// 重複欄位的比對規則須涵蓋 encoding/json 視為相同的所有名稱。
func TestFoldMatchesDecoder(t *testing.T) {
	for _, name := range []string{"taskId", "TASKID", "tasKid", "taſkId", "task_id", "tаskId"} {
		var in struct {
			TaskID *int `json:"taskId"`
		}
		raw, _ := json.Marshal(map[string]int{name: 1})
		if err := json.Unmarshal(raw, &in); err != nil || (in.TaskID != nil) != (fold(name) == fold("taskId")) {
			t.Errorf("%s：%v %v", name, in.TaskID != nil, err)
		}
	}
	// 跳脫的引號與字串中的括號不影響層級。
	for raw, want := range map[string]bool{
		`{"a\\":"}{\"","b":"]","A":1}`:             true,
		`{"a\\":"\\","A\\":"{"}`:                   false,
		`{"parts":[{"text":"},{"},{"text":"\\"}]}`: true,
		`{"a":"\",\"a","b":1}`:                     true,
		`{"data":{"parts":[{"a":1,"A":2}]}}`:       true,
		`{"parts":[[{"text":"","TEXT":""}]]}`:      false,
		`{"a":1`:                                   true,
		`}]"`:                                      true,
	} {
		if Unambiguous([]byte(raw)) != want {
			t.Errorf("%s 應為 %v", raw, want)
		}
	}
	if deep := strings.Repeat("[", 100) + strings.Repeat("]", 100); !Unambiguous([]byte(deep)) || !Unambiguous(nil) {
		t.Error("沒有重複欄位卻被拒絕")
	}
}

// 深層巢狀的回覆只增加線性成本，不可拖過呼叫端的期限。
func TestDeepReplyStaysLinear(t *testing.T) {
	const depth = 9000
	raw := []byte(`{"task":{"id":"t","status":{` + completed + `},"history":` + strings.Repeat("[", depth) + `"` + strings.Repeat("x", 1<<20) + `"` + strings.Repeat("]", depth) + `}}`)
	start := time.Now()
	if got, ok := decodeReply(raw); !ok || got.Status != rudy.StatusCompleted {
		t.Fatalf("%v %+v", ok, got)
	}
	if spent := time.Since(start); spent > 2*time.Second {
		t.Fatalf("耗時 %v", spent)
	}
}

// 深度限制涵蓋業務資料，且在配置更深的層級前就停止。剛好等於上限仍可解析。
func TestDeepReplyStopsEarly(t *testing.T) {
	nest := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	artifacts := func(n int) string {
		return `{"task":{"id":"t","status":{` + completed + `},"artifacts":[{"parts":[{"data":` + nest(n) + `}]}]}}`
	}
	// data 之外另有六層。
	if got, ok := decodeReply([]byte(artifacts(maxDepth - 6))); !ok || len(got.Data) != 2*(maxDepth-6) {
		t.Fatalf("等於上限：%v %d", ok, len(got.Data))
	}
	for name, in := range map[string]string{
		"多一層":      artifacts(maxDepth - 5),
		"未結束":      strings.Repeat("[", 10<<20),
		"物件":       strings.Repeat(`{"a":`, 2<<20),
		"data":     artifacts(5 << 20),
		"metadata": `{"task":{"id":"t","metadata":{"k":` + nest(5<<20) + `}}}`,
	} {
		raw := []byte(in)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got, ok := decodeReply(raw)
		runtime.ReadMemStats(&after)
		if ok || got.Status != rudy.StatusUnknown || got.TaskID != "" {
			t.Errorf("%s：%v %s %q", name, ok, got.Status, got.TaskID)
		}
		if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 {
			t.Errorf("%s：%d 位元組配置了 %d 位元組", name, len(raw), used)
		}
	}
	if Unambiguous([]byte(nest(maxDepth+1))) || !Unambiguous([]byte(nest(maxDepth))) || !tooDeep([]byte(nest(maxDepth+1))) || tooDeep([]byte(nest(maxDepth))) {
		t.Error("上限判斷不符")
	}
}

func BenchmarkDecodeReply(b *testing.B) {
	raw := []byte(`{"task":{"id":"t","status":{` + completed + `},"artifacts":[` + strings.Repeat(`{"artifactId":"a","parts":[{"text":"abcdefgh"}]},`, 20000) + `{"parts":[{"data":{}}]}]}}`)
	b.SetBytes(int64(len(raw)))
	for b.Loop() {
		decodeReply(raw)
	}
}
