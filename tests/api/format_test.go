package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

func ptr[T any](v T) *T { return &v }

// 樣本填滿每個欄位，鍵名或格式改變時才會與檔案不同。
var (
	source = rudy.Source{
		ID: "source", Version: "1", Kind: rudy.SourceCorgi, Endpoint: "https://gateway.invalid", Protocol: rudy.A2AHTTPJSON,
		Model: "model", Capabilities: []rudy.Capability{rudy.CapabilityStreaming},
		Corgi:         &rudy.CorgiConfig{ProjectID: "project", ParentProjectID: "parent", ExternalProjectID: "external", Alias: "alias"},
		CardTrust:     rudy.CardTrust{URL: "https://gateway.invalid/card", SigningKeyRef: "key-ref", Digest: "sha256:00"},
		CredentialRef: "credential-ref", APIKeyHeader: "X-Sample", ReceiptPolicy: rudy.ReceiptRequired,
		Network: rudy.NetworkPolicy{Allowlist: []string{"10.0.0.0/8"}, PrivateHTTPEndpoints: []string{"http://10.0.0.1"}, PinnedAddress: "10.0.0.2",
			ProxyURL: "https://proxy.invalid", Headers: http.Header{"X-Site": {"sample"}}, MaxResponseBytes: 1024},
		Timeouts: rudy.Timeouts{Connect: time.Second, Discover: 2 * time.Second, Query: 3 * time.Second, Inference: 4 * time.Second,
			Send: 5 * time.Second, StreamIdle: 6 * time.Second, Wait: 1500 * time.Millisecond},
		MaxReadRetries: ptr(2),
	}
	record = rudy.TaskRecord{
		RequestID: "request", SourceID: "source", SourceVersion: "1", MessageID: "message", TaskID: "task", Status: rudy.StatusCancelled,
		Target: rudy.Target{Kind: rudy.SourceCorgi, Protocol: rudy.A2AHTTPJSON, Endpoint: "https://gateway.invalid/v1/projects/project/agents/alias/http/v1",
			Tenant: "tenant", Gateway: "https://gateway.invalid", ProjectID: "project", Alias: "alias", AgentID: "agent"},
		Stop: rudy.StopEvidence{CancelAccepted: ptr(true), ProcessStopped: ptr(false), ResourcesReleased: ptr(true)},
	}
	result = rudy.Result{
		Status: rudy.StatusCompleted, Text: "text", Data: json.RawMessage(`{"a":1}`), RawOutput: []byte(`{"a": 1}`), TaskID: "task", Task: &record,
		Verification: rudy.Verification{Status: rudy.VerificationFailedStatus, Reason: "reason",
			Schema: rudy.CheckResult{Status: rudy.Verified, Reason: "schema"}, Receipt: rudy.CheckResult{Status: rudy.Unverified, Reason: "receipt"}},
		Usage: rudy.Usage{InputTokens: rudy.Measurement[int64]{Value: ptr(int64(1)), Source: rudy.Reported}, OutputTokens: rudy.Measurement[int64]{Value: ptr(int64(2)), Source: rudy.Estimated},
			TotalTokens: rudy.Measurement[int64]{Source: rudy.Unknown}, Cost: rudy.Measurement[rudy.Money]{Value: &rudy.Money{Amount: "0.10", Currency: "USD"}, Source: rudy.Reported}},
		Receipt: []byte(`{"r":1}`), Metadata: map[string]json.RawMessage{"a2a.state": json.RawMessage(`"TASK_STATE_COMPLETED"`)},
	}
)

// v0.1 檔案由 v0.1.0～v0.1.2 的程式寫出，不可修改。
func TestJSONFormat(t *testing.T) {
	// v0.1.0 沒有 PinnedAddress。
	oldest := source
	oldest.Network.PinnedAddress = ""
	check(t, "source.json", source, true)
	check(t, "source-v0.1.0.json", oldest, false)
	check(t, "record.json", record, true)
	check(t, "result.json", result, true)
}

// check 核對檔案可還原為 want，未知鍵可略過。current 表示目前的編碼須與檔案逐位元組相同。
func check[T any](t *testing.T, name string, want T, current bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.TrimSpace(raw)
	if current {
		if got, err := json.Marshal(want); err != nil || !bytes.Equal(got, raw) {
			t.Errorf("%s 的編碼改變：%v\n%s\n%s", name, err, got, raw)
		}
	}
	// 每個物件都加入未知鍵。Metadata、Headers 的鍵與 Data 的內容由使用者定義，不在此列。
	newer := raw
	for _, field := range []string{`{"ID":`, `{"RequestID":`, `{"Kind":`, `{"CancelAccepted":`, `{"Allowlist":`, `{"Connect":`, `{"URL":`, `{"ProjectID":`, `{"Status":`, `{"InputTokens":`, `{"Value":`, `{"Amount":`} {
		newer = bytes.ReplaceAll(newer, []byte(field), []byte(`{"Future":{"x":[1]},`+strings.TrimPrefix(field, "{")))
	}
	if bytes.Equal(newer, raw) {
		t.Fatalf("%s 沒有加入未知鍵", name)
	}
	for label, in := range map[string][]byte{"原樣": raw, "含未知鍵": newer} {
		var got T
		if err := json.Unmarshal(in, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s %s無法還原：%v\n%+v", name, label, err, got)
		}
	}
}

// 能編譯即表示可比較。經 JSON 還原後，停止證據為指標，因此只有 Target 相等。
func TestComparable(t *testing.T) {
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var restored rudy.TaskRecord
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if copied := record; copied != record || restored.Target != record.Target || restored == record {
		t.Errorf("%+v", restored)
	}
	record, restored := record, restored
	record.Stop, restored.Stop = rudy.StopEvidence{}, rudy.StopEvidence{}
	if restored != record {
		t.Errorf("沒有停止證據時應相等：%+v", restored)
	}
}
