package corgi

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/kywk/corgi/sdks/go"
	"github.com/kywk/rudy"
)

func recorded(source rudy.Source, id string) rudy.TaskRecord {
	return rudy.TaskRecord{SourceID: source.ID, MessageID: "m1", TaskID: id, Status: rudy.StatusAccepted, Target: rudy.Target{Kind: rudy.SourceCorgi,
		Protocol: rudy.A2AHTTPJSON, Endpoint: agentBase(source.Endpoint, "p1", "a") + interfacePath, Gateway: source.Endpoint, ProjectID: "p1", Alias: "a"}}
}

func task(state, rest string) string {
	return `{"id":"t1","status":{"state":"TASK_STATE_` + state + `"}` + rest + `}`
}

func TestStopEvidence(t *testing.T) {
	const ids = `"taskId":"t1","attemptId":"x","agentId":"n",`
	future := time.Now().Add(time.Hour).UnixMilli()
	for evidence, want := range map[string]string{
		ids + `"other":1`:                                                " - -",
		ids + `"canceledAtMs":1`:                                         "n - -",
		ids + `"canceledAtMs":1,"stoppedAtMs":1`:                         "n true -",
		ids + `"canceledAtMs":1,"stoppedAtMs":2,"releasedAtMs":2`:        "n true true",
		ids + `"canceledAtMs":1,"releasedAtMs":2`:                        " - -",
		ids + `"stoppedAtMs":2`:                                          " - -",
		ids + `"canceledAtMs":3,"stoppedAtMs":2`:                         " - -",
		ids + `"canceledAtMs":0`:                                         " - -",
		ids + `"canceledAtMs":1.5`:                                       " - -",
		ids + `"canceledAtMs":"1"`:                                       " - -",
		ids + fmt.Sprintf(`"canceledAtMs":1,"stoppedAtMs":%d`, future):   " - -",
		`"taskId":"t2","attemptId":"x","agentId":"n","canceledAtMs":1`:   " - -",
		`"taskId":"t1","attemptId":" ","agentId":"n","canceledAtMs":1`:   " - -",
		`"taskId":"t1","attemptId":"x","canceledAtMs":1,"stoppedAtMs":2`: " - -",
		`"taskId":"t1","attemptId":"x","agentId":"n","canceledAtMs":1,"stoppedAtMs":2,"releasedAtMs":1e999`: " - -",
	} {
		metadata := map[string]json.RawMessage{sdk.StopURI: json.RawMessage(`{` + evidence + `}`)}
		record := rudy.TaskRecord{TaskID: "t1", Status: rudy.StatusCancelled}
		confirm(&record, metadata)
		show := func(b *bool) string {
			if b == nil {
				return "-"
			}
			return fmt.Sprint(*b)
		}
		if got := record.Target.AgentID + " " + show(record.Stop.ProcessStopped) + " " + show(record.Stop.ResourcesReleased); got != want {
			t.Errorf("%s: %q, want %q", evidence, got, want)
		}
		other := rudy.TaskRecord{TaskID: "t1", Status: rudy.StatusCancelled, Target: rudy.Target{AgentID: "other"}}
		if confirm(&other, metadata); other.Stop != (rudy.StopEvidence{}) || other.Target.AgentID != "other" {
			t.Errorf("%s: %+v", evidence, other)
		}
	}
}

// TestReceipts 涵蓋模擬服務無法產生的成果組合。
func TestReceipts(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const data = `{ "n" : 9007199254740993 }`
	enc := base64.RawURLEncoding.EncodeToString
	claims := map[string]any{"receiptId": "r", "taskId": "t1", "attemptId": "x", "agentId": "n", "issuedAt": "now", "outputSha256": fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
	raw, _ := json.Marshal(claims)
	signed := enc([]byte(`{"alg":"EdDSA","kid":"k"}`)) + "." + enc(raw)
	claims["jws"] = signed + "." + enc(ed25519.Sign(private, []byte(signed)))
	receipt, _ := json.Marshal(claims)
	jwks := `{"keys":[{"kid":"k","kty":"OKP","crv":"Ed25519","x":"` + enc(public) + `"}]}`
	const sole, failed, unverified = `[{"parts":[{"data":` + data + `}]}]`, rudy.VerificationFailedStatus, rudy.Unverified
	mixed := `[{"parts":[{"text":"x"}]},{"parts":[{"data":` + data + `}]}]`
	for name, test := range map[string]struct {
		artifacts, receipt, keys string
		policy                   rudy.ReceiptPolicy
		status                   rudy.VerificationStatus
		reason, output           string
	}{
		"符合":     {sole, string(receipt), jwks, "", rudy.Verified, "", data},
		"部分":     {mixed, string(receipt), jwks, "", failed, rudy.ReasonReceiptPartial, mixed},
		"寬鬆部分":   {mixed, string(receipt), jwks, rudy.ReceiptIfPresent, unverified, rudy.ReasonReceiptPartial, mixed},
		"只有文字":   {`[{"parts":[{"text":"x"}]}]`, string(receipt), jwks, rudy.ReceiptIfPresent, failed, rudy.ReasonReceiptInvalid, `[{"parts":[{"text":"x"}]}]`},
		"格式不符":   {sole, `"x"`, jwks, "", failed, rudy.ReasonReceiptInvalid, data},
		"空值":     {sole, `null`, jwks, "", failed, rudy.ReasonReceiptMissing, data},
		"沒有公鑰":   {sole, string(receipt), `{"keys":[]}`, "", failed, rudy.ReasonReceiptInvalid, data},
		"公鑰無法解析": {sole, string(receipt), `[`, "", unverified, rudy.ReasonKeysUnavailable, data},
	} {
		_, source := serve(t, func(_ int, w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "jwks.json") {
				reply(200, test.keys)(w)
				return
			}
			reply(200, task("COMPLETED", `,"artifacts":`+test.artifacts+`,"metadata":{"`+sdk.ReceiptURI+`":`+test.receipt+`}`))(w)
		})
		source.ReceiptPolicy = test.policy
		result, err := open(t, source).Get(t.Context(), recorded(source, "t1"))
		v, agent := result.Verification, ""
		if test.status == rudy.Verified {
			agent = "n"
		}
		if err != nil || v.Status != test.status || v.Reason != test.reason || v.Receipt != (rudy.CheckResult{Status: v.Status, Reason: v.Reason}) ||
			string(result.RawOutput) != test.output || result.Task.Target.AgentID != agent {
			t.Errorf("%s: %+v %v", name, result, err)
		}
	}
}

// TestFinish 核對得知完成後的查件，內容不一致時保留已確認的結果。
// TestRecoverID 確認查回的識別碼不能放入路徑時不採用。
func TestRecoverID(t *testing.T) {
	g, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("A2A-Extensions", recoveryURI)
		w.Header().Set("Corgi-Lookup", "found")
		reply(200, `{"tasks":[{"id":"../x"}]}`)(w)
	})
	result, err := open(t, source).Recover(t.Context(), recorded(source, ""))
	if result.Status != rudy.StatusUnknown || result.TaskID != "" || !errors.Is(err, rudy.InvalidResponse) || !errors.Is(err, rudy.UnknownOutcome) || len(g.seen) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
}

// TestUnfinishedUsage 確認來源在未完成的任務夾帶用量時不採用。
func TestUnfinishedUsage(t *testing.T) {
	_, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		reply(200, task("FAILED", `,"metadata":{"`+sdk.UsageURI+`":{"inputTokens":1,"outputTokens":1,"estimatedCost":"1","currency":"USD"}}`))(w)
	})
	result, err := open(t, source).Get(t.Context(), recorded(source, "t1"))
	if err != nil || result.Status != rudy.StatusFailed || result.Usage.InputTokens.Value != nil || result.Usage.Cost.Value != nil {
		t.Fatalf("%+v %v", result, err)
	}
}

// TestRequiredUsage 確認名片要求 usage/v1 時仍可使用。
func TestRequiredUsage(t *testing.T) {
	if _, kind := inspect([]byte(`{"supportedInterfaces":[{"url":"u","protocolBinding":"HTTP+JSON","protocolVersion":"1.0"}],
		"capabilities":{"extensions":[{"uri":"`+sdk.UsageURI+`","required":true}]}}`), "u", false); kind != 0 {
		t.Error(kind)
	}
}

// TestEvents 以重新訂閱涵蓋模擬服務無法產生的串流內容。
func TestEvents(t *testing.T) {
	const working = `{"statusUpdate":{"taskId":"t1","status":{"state":"TASK_STATE_WORKING"}}}`
	for name, test := range map[string]struct {
		media, body string
		raws        []string
		want        error
	}{
		"多行與心跳":  {"", ": ping\r\n\r\ndata: {\"other\":\r\ndata: 1}\r\n\r\n", []string{"{\"other\":\n1}"}, rudy.Unavailable},
		"缺少空行":   {"", "data: " + working + "\n\ndata: " + working + "\n", []string{working}, rudy.Unavailable},
		"格式錯誤":   {"", "data: {\n\n", nil, rudy.InvalidResponse},
		"其他任務":   {"", "data: " + strings.Replace(working, "t1", "t2", 1) + "\n\n", nil, rudy.InvalidResponse},
		"不是事件串流": {"application/json", `{}`, nil, rudy.InvalidResponse},
	} {
		g, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			if test.media != "" {
				w.Header().Set("Content-Type", test.media)
			}
			io.WriteString(w, test.body)
		})
		var raws []string
		result, err := open(t, source).Subscribe(t.Context(), recorded(source, "t1"), func(_ context.Context, event rudy.Event) error {
			raws = append(raws, string(event.Raw))
			return nil
		})
		if !errors.Is(err, test.want) || errors.Is(err, rudy.UnknownOutcome) || strings.Join(raws, "|") != strings.Join(test.raws, "|") ||
			result.Status != rudy.StatusAccepted || result.Task == nil || len(g.seen) != 1 {
			t.Errorf("%s: %q %+v %v", name, raws, result, err)
		}
	}
}

// TestIdle 確認心跳延長閒置期限，處理事件的時間不計入。
func TestIdle(t *testing.T) {
	const idle = 400 * time.Millisecond
	_, source := serve(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // 讀完本文，伺服器才會偵測到斷線。
		w.Header().Set("Content-Type", "text/event-stream")
		for range 5 {
			io.WriteString(w, ": ping\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(idle / 4)
		}
		io.WriteString(w, "data: {\"other\":1}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	source.Timeouts.StreamIdle = idle
	seen := 0
	_, err := open(t, source).Subscribe(t.Context(), recorded(source, "t1"), func(context.Context, rudy.Event) error {
		seen++
		time.Sleep(idle * 3 / 2)
		return nil
	})
	if seen != 1 || !errors.Is(err, rudy.Timeout) {
		t.Fatal(seen, err)
	}
}

// TestCheckInput 核對驗證內容與 Gateway 交給 Agent 的任務輸入相同。
func TestCheckInput(t *testing.T) {
	for _, test := range []struct{ contract, message, code string }{
		{``, `{}`, ""},
		{`{"const":9007199254740993}`, `{"parts":[{"data":9007199254740993}]}`, ""},
		{`{"type":"null"}`, `{"parts":[{"data":null}]}`, ""},
		{`{"const":{"text":"a"}}`, `{"parts":[{"text":"a"}]}`, ""},
		{`{"const":{"parts":[{"text":"a"},{"data":1}]}}`, `{"parts":[{"text":"a"},{"data":1}]}`, ""},
		{`false`, `{"parts":[{"data":1}]}`, CodeInputMismatch},
	} {
		var contract json.RawMessage
		if test.contract != "" {
			contract = json.RawMessage(test.contract)
		}
		err := checkInput(contract, json.RawMessage(test.message))
		var detail *rudy.Error
		if test.code == "" && err != nil || test.code != "" && (!errors.As(err, &detail) || detail.Kind != rudy.InvalidRequest || detail.SourceCode != test.code) {
			t.Errorf("%s: %v", test.contract, err)
		}
	}
	if err := checkInput(json.RawMessage(`{"$ref":"other.json"}`), json.RawMessage(`{"parts":[{"data":1}]}`)); !errors.Is(err, rudy.UnsupportedCapability) {
		t.Error(err)
	}
}
