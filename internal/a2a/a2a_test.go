package a2a

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/kywk/rudy"
)

func TestSendRequest(t *testing.T) {
	got, err := json.Marshal(sendRequest("t", rudy.Request{
		MessageID: "m", Instruction: "rule", Input: rudy.Input{JSON: json.RawMessage(`{"z":12345678901234567890,"a":1.0}`)},
		OutputSchema: json.RawMessage(`{}`), Attachments: []rudy.Attachment{{Name: "a.csv", MediaType: "text/csv", Data: []byte("b")}},
		Metadata: map[string]json.RawMessage{"k": json.RawMessage(`1e2`)},
	}))
	want := `{"tenant":"t","configuration":{"acceptedOutputModes":["application/json"],"returnImmediately":true},` +
		`"message":{"messageId":"m","metadata":{"k":1e2},"parts":[{"text":"rule"},{"data":{"z":12345678901234567890,"a":1.0}},` +
		`{"raw":"Yg==","filename":"a.csv","mediaType":"text/csv"}],"role":"ROLE_USER"}}`
	if err != nil || string(got) != want {
		t.Fatalf("%s, %v", got, err)
	}
}

// 取得任務識別碼後，內容格式錯誤不得遺失任務。
func TestDecodeKeepsConfirmedTask(t *testing.T) {
	const done = `"status":{"state":"TASK_STATE_COMPLETED"}`
	for name, test := range map[string]struct {
		in, id     string
		status     rudy.Status
		text, data string
		ok         bool
	}{
		"原文":      {`{"task":{"id":"1",` + done + `,"artifacts":[{"parts":[{"text":"a"},{"text":"b"}]},{"parts":[{"data": {"n": 1.0} }]},{"parts":[{"text":"c"}]}]}}`, "1", rudy.StatusCompleted, "ab\nc", `{"n": 1.0}`, true},
		"多個資料":    {`{"task":{"id":"1",` + done + `,"artifacts":[{"parts":[{"data":1},{"data":2}]}]}}`, "1", rudy.StatusCompleted, "", "", true},
		"null 資料": {`{"message":{"role":"ROLE_AGENT","parts":[{"data":null}]}}`, "", rudy.StatusCompleted, "", "null", true},
		"成果型別錯誤":  {`{"task":{"id":"1",` + done + `,"artifacts":{}}}`, "1", rudy.StatusCompleted, "", "", false},
		"片段不明":    {`{"task":{"id":"1",` + done + `,"artifacts":[{"parts":[{"text":"a"},{"new":1}]}]}}`, "1", rudy.StatusCompleted, "a", "", false},
		"狀態型別錯誤":  {`{"task":{"id":"1","status":{"state":3}}}`, "1", rudy.StatusAccepted, "", "", false},
		"缺少狀態":    {`{"task":{"id":"1"}}`, "1", rudy.StatusAccepted, "", "", false},
		"缺少識別碼":   {`{"task":{` + done + `}}`, "", rudy.StatusUnknown, "", "", false},
		"兩種內容":    {`{"task":{"id":"1",` + done + `},"message":{"role":"ROLE_AGENT","parts":[{"text":"a"}]}}`, "", rudy.StatusUnknown, "", "", false},
		"空白訊息":    {`{"message":{"role":"ROLE_AGENT","parts":[]}}`, "", rudy.StatusUnknown, "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := decodeReply([]byte(test.in))
			if ok != test.ok || got.TaskID != test.id || got.Status != test.status || got.Text != test.text || string(got.Data) != test.data {
				t.Fatalf("%v %+v", ok, got)
			}
		})
	}
}

// 狀態碼決定送件結果，具名原因只影響分類。
func TestFaultSources(t *testing.T) {
	rpc := func(code string) string { return `{"jsonrpc":"2.0","id":null,"error":{"code":` + code + `}}` }
	const rest = `{"error":{"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","domain":"a2a-protocol.org","reason":"TASK_NOT_FOUND"}]}}`
	for name, test := range map[string]struct {
		protocol rudy.Protocol
		http     int
		body     string
		status   rudy.Status
		kind     rudy.ErrorKind
		code     string
	}{
		"HTTP 錯誤帶 JSON-RPC 原因": {rudy.A2AJSONRPC, 500, rpc("-32602"), rudy.StatusUnknown, rudy.InvalidRequest, "INVALID_PARAMS"},
		"內部錯誤不覆蓋狀態碼":           {rudy.A2AJSONRPC, 429, rpc("-32603"), rudy.StatusRejected, rudy.RateLimited, "INTERNAL_ERROR"},
		"未驗證":                  {rudy.A2AJSONRPC, 200, rpc("-31401"), rudy.StatusRejected, rudy.AuthenticationFailed, "UNAUTHENTICATED"},
		"來源回覆無效":               {rudy.A2AJSONRPC, 200, rpc("-32006"), rudy.StatusUnknown, rudy.InvalidResponse, "INVALID_AGENT_RESPONSE"},
		"未列代碼":                 {rudy.A2AJSONRPC, 200, rpc("-32050"), rudy.StatusUnknown, rudy.Unavailable, ""},
		"結果與錯誤並存":              {rudy.A2AJSONRPC, 200, `{"jsonrpc":"2.0","result":{},"error":{"code":-32602}}`, rudy.StatusUnknown, rudy.InvalidResponse, ""},
		"代碼重複只依狀態碼":            {rudy.A2AJSONRPC, 500, `{"jsonrpc":"2.0","error":{"code":-32603,"Code":-32602}}`, rudy.StatusUnknown, rudy.Unavailable, ""},
		"REST 原因":              {rudy.A2AHTTPJSON, 503, rest, rudy.StatusUnknown, rudy.InvalidRequest, "TASK_NOT_FOUND"},
	} {
		t.Run(name, func(t *testing.T) {
			ex := &exchange{sent: true, status: test.http, header: http.Header{"Retry-After": {"3"}}, body: []byte(test.body)}
			_, status, err := ex.payload(context.Background(), test.protocol)
			var detail *rudy.Error
			if !errors.As(err, &detail) || status != test.status || detail.Kind != test.kind || detail.SourceCode != test.code || detail.RetryAfter == nil {
				t.Fatalf("%s %+v", status, detail)
			}
		})
	}
}

func TestChooseStaysOnEndpoint(t *testing.T) {
	const endpoint = "https://agent.example/a/b"
	for name, test := range map[string]struct {
		in     cardInterface
		tenant string
		err    error
	}{
		"主機大小寫與斜線":    {cardInterface{URL: "https://AGENT.example/a/b/", Binding: "HTTP+JSON", Version: "1.0", Tenant: "o/t"}, "o/t", nil},
		"租戶離開路徑":      {cardInterface{URL: endpoint, Binding: "HTTP+JSON", Version: "1.0", Tenant: ".."}, "", rudy.EndpointDenied},
		"查詢字串":        {cardInterface{URL: endpoint + "?x=1", Binding: "JSONRPC", Version: "1.0"}, "", rudy.EndpointDenied},
		"舊版":          {cardInterface{URL: endpoint, Binding: "JSONRPC", Version: "0.3"}, "", rudy.UnsupportedCapability},
		"JSON-RPC 租戶": {cardInterface{URL: endpoint, Binding: "JSONRPC", Version: "1.0", Tenant: ".."}, "..", nil},
	} {
		t.Run(name, func(t *testing.T) {
			c := NewCards(rudy.Source{Endpoint: endpoint}, http.DefaultClient)
			if _, tenant, err := c.choose([]cardInterface{test.in}); tenant != test.tenant || !errors.Is(err, test.err) {
				t.Fatal(tenant, err)
			}
		})
	}
}

func TestVerifyIgnoresKeyHints(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	agreement, _ := ecdh.X25519().GenerateKey(rand.Reader)
	encode := func(key any) []byte {
		der, err := x509.MarshalPKIXPublicKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	}
	const card = `{"name":"a"}`
	sign := func(kid string) signature {
		signer, err := a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: key, KeyID: kid, JWKSURL: "https://evil.example/keys"})
		if err != nil {
			t.Fatal(err)
		}
		s, err := signer.Sign(context.Background(), []byte(card))
		if err != nil {
			t.Fatal(err)
		}
		return signature{s.Protected, s.Signature}
	}
	both := string(bytes.Join([][]byte{encode(&other.PublicKey), encode(pub)}, nil))
	for name, test := range map[string]struct {
		pem, card string
		sig       signature
		want      error
	}{
		"第二把金鑰":  {both, card, sign("unknown"), nil},
		"缺少 kid": {both, card, sign(""), rudy.VerificationFailed},
		"名片遭竄改":  {both, `{"name":"b"}`, sign("k"), rudy.VerificationFailed},
		"其他金鑰":   {string(encode(&other.PublicKey)), card, sign("k"), rudy.VerificationFailed},
		"不可簽章":   {both + string(encode(agreement.PublicKey())), card, sign("k"), rudy.InvalidConfig},
		"殘缺內容":   {both + "-----BEGIN", card, sign("k"), rudy.InvalidConfig},
		"取不到":    {"", card, sign("k"), rudy.AuthenticationFailed},
	} {
		t.Run(name, func(t *testing.T) {
			c := &Cards{source: rudy.Source{CardTrust: rudy.CardTrust{SigningKeyRef: "k"}, Runtime: rudy.Runtime{Credentials: rudy.MemoryResolver{"k": test.pem}}}}
			if err := c.verify(context.Background(), []byte(test.card), []signature{test.sig}); !errors.Is(err, test.want) {
				t.Fatal(err)
			}
		})
	}
}
