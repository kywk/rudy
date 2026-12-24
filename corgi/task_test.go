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

	"github.com/kywk/rudy"
	sdk "github.com/whippet/corgi/sdks/go"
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
		"部分":     {mixed, string(receipt), jwks, "", failed, ReasonReceiptPartial, mixed},
		"寬鬆部分":   {mixed, string(receipt), jwks, rudy.ReceiptIfPresent, unverified, ReasonReceiptPartial, mixed},
		"只有文字":   {`[{"parts":[{"text":"x"}]}]`, string(receipt), jwks, rudy.ReceiptIfPresent, failed, ReasonReceiptInvalid, `[{"parts":[{"text":"x"}]}]`},
		"格式不符":   {sole, `"x"`, jwks, "", failed, ReasonReceiptInvalid, data},
		"空值":     {sole, `null`, jwks, "", failed, ReasonReceiptMissing, data},
		"沒有公鑰":   {sole, string(receipt), `{"keys":[]}`, "", failed, ReasonReceiptInvalid, data},
		"公鑰無法解析": {sole, string(receipt), `[`, "", unverified, ReasonKeysUnavailable, data},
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
func TestFinish(t *testing.T) {
	const obtained = `,"artifacts":[{"parts":[{"data":1.0}]}]`
	for name, test := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"尚未完成": {200, task("WORKING", ""), rudy.InvalidResponse},
		"任務不符": {200, `{"id":"t2","status":{"state":"TASK_STATE_COMPLETED"}}`, rudy.InvalidResponse},
		"服務中斷": {503, `{}`, rudy.Unavailable},
	} {
		g, source := serve(t, func(_ int, w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				reply(200, task("COMPLETED", obtained))(w)
				return
			}
			reply(test.status, test.body)(w)
		})
		result, err := open(t, source).Cancel(t.Context(), recorded(source, "t1"))
		if !errors.Is(err, test.want) || errors.Is(err, rudy.UnknownOutcome) || result.Status != rudy.StatusCompleted || result.Task.Status != rudy.StatusCompleted ||
			string(result.RawOutput) != "1.0" || result.Verification.Status != rudy.Unverified || !*result.Task.Stop.CancelAccepted || len(g.seen) != 2 {
			t.Errorf("%s: %+v %v", name, result, err)
		}
	}
}

// TestRecoverReplies 核對矛盾的查回回覆都不當成查無。
func TestRecoverReplies(t *testing.T) {
	for name, test := range map[string]struct{ body, lookup, echo string }{
		"沒有回顯":  {`{"tasks":[]}`, "unknown", ""},
		"結果矛盾":  {`{"tasks":[]}`, "found", recoveryURI},
		"識別碼無效": {`{"tasks":[{"id":"../x"}]}`, "found", recoveryURI},
	} {
		_, source := serve(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("A2A-Extensions", test.echo)
			w.Header().Set("Corgi-Lookup", test.lookup)
			reply(200, test.body)(w)
		})
		result, err := open(t, source).Recover(t.Context(), recorded(source, ""))
		if result.Status != rudy.StatusUnknown || result.TaskID != "" || !errors.Is(err, rudy.InvalidResponse) || !errors.Is(err, rudy.UnknownOutcome) {
			t.Errorf("%s: %+v %v", name, result, err)
		}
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

// TestWaitCredential 確認等待期間每次查件重新取得憑證。
func TestWaitCredential(t *testing.T) {
	g, source := serve(t, func(n int, w http.ResponseWriter, _ *http.Request) {
		if n == 1 {
			reply(200, task("WORKING", ""))(w)
			return
		}
		reply(200, task("FAILED", ""))(w)
	})
	source.Runtime.Credentials = new(counting)
	result, err := open(t, source).Wait(t.Context(), recorded(source, "t1"))
	if err != nil || result.Status != rudy.StatusFailed || len(g.seen) != 2 || g.seen[1].Header.Get("Authorization") != "Bearer k2" {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestAccepts(t *testing.T) {
	for _, test := range []struct {
		modes []string
		want  bool
	}{{nil, true}, {[]string{"text/plain"}, false}, {[]string{"image/*"}, true}, {[]string{"application/octet-stream"}, true}} {
		if got := accepts(test.modes, []rudy.Attachment{{MediaType: "image/png"}}); got != test.want {
			t.Error(test.modes, got)
		}
	}
	if _, kind := inspect([]byte(`{"supportedInterfaces":[{"url":"u","protocolBinding":"HTTP+JSON","protocolVersion":"1.0"}],
		"capabilities":{"extensions":[{"uri":"`+sdk.UsageURI+`","required":true}]}}`), "u", false); kind != 0 {
		t.Error(kind)
	}
}
