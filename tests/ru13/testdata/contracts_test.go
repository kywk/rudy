package source_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	corgi "github.com/whippet/corgi/sdks/go"
)

const agentPath = "/v1/projects/p/agents/notes"

func syntheticGateway(t *testing.T, handler http.HandlerFunc) (*corgi.Client, corgi.Agent) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := corgi.NewClient(server.URL, "synthetic")
	client.HTTPClient = server.Client()
	return client, corgi.Agent{Alias: "notes", CardURL: server.URL + agentPath + "/.well-known/agent-card.json"}
}

func TestUnsignedRecovery(t *testing.T) {
	var cards atomic.Int32
	client, agent := syntheticGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != agentPath+"/.well-known/agent-card.json" {
			t.Errorf("非預期請求 %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		cards.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"capabilities":{"extensions":[{
			"uri":"https://corgi.internal/ext/recovery/v1",
			"params":{"lookupByMessageId":true,"retention":"taskLifetime"}
		}]}}`)
	})
	// 未設定金鑰時不驗證名片，Rudy 接入時一律設定。
	client.CardKeys = &corgi.JWKS{Keys: []corgi.JWK{{Kid: "synthetic", Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}}}
	ok, err := client.SupportsRecovery(t.Context(), agent)
	if cards.Load() != 1 || ok || !errors.Is(err, corgi.ErrUnverifiedCard) {
		t.Fatalf("同源未簽名名片不可授予 recovery，GET=%d recovery=%t err=%v", cards.Load(), ok, err)
	}
	// 處理函式會拒絕名片以外的路徑，確認驗證失敗後沒有送出查件。
	if _, err := client.GetTaskByMessageID(t.Context(), agent, "m1"); cards.Load() != 2 || !errors.Is(err, corgi.ErrUnverifiedCard) {
		t.Fatalf("未簽名名片不可查件，GET=%d err=%v", cards.Load(), err)
	}
}

func TestSendRetryAfter(t *testing.T) {
	var posts atomic.Int32
	client, agent := syntheticGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != agentPath+"/http/v1/message:send" {
			t.Errorf("非預期請求 %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		posts.Add(1)
		w.Header().Set("Content-Type", "application/problem+json")
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"title":"Too Many Requests"}`)
	})
	_, err := client.SendMessage(t.Context(), agent, corgi.Object{"message": corgi.Object{"messageId": "m1"}})
	var problem *corgi.ProblemDetail
	if posts.Load() != 1 || !errors.As(err, &problem) || problem.Status != http.StatusTooManyRequests {
		t.Fatalf("預期只送一次並取得 429，POST=%d err=%v", posts.Load(), err)
	}
	if problem.RetryAfter != 10*time.Second {
		t.Fatalf("Retry-After 應為 10 秒，取得 %v", problem.RetryAfter)
	}
}

// 送新件前需要可用狀態，介面與業務契約也不可在解析時遺失。
func TestAgentFields(t *testing.T) {
	client, _ := syntheticGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != agentPath {
			t.Errorf("非預期請求 %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"alias":"notes","kind":"managed","status":"paused","a2aHttpUrl":"h","a2aJsonRpcUrl":"j",
			"businessContractSchema":{"const":9007199254740993},"resources":[{"kind":"skill","slug":"s","name":"S","revision":3}]}`)
	})
	a, err := client.GetAgent(t.Context(), "p", "notes")
	if err != nil {
		t.Fatal(err)
	}
	if a.Kind != "managed" || a.Status != "paused" || a.A2AHTTPURL != "h" || a.A2AJSONRPCURL != "j" ||
		string(a.BusinessContractSchema) != `{"const":9007199254740993}` ||
		len(a.Resources) != 1 || a.Resources[0] != (corgi.AgentResource{Kind: "skill", Slug: "s", Name: "S", Revision: 3}) {
		t.Fatalf("探索欄位遺失：%+v", a)
	}
}

// 回條摘要對應成果的原始位元組，三條路徑都不可改變數值。
func TestOutputBytes(t *testing.T) {
	const data = `{"quantity":9007199254740993,"ratio":1.00}`
	const task = `{"id":"job","artifacts":[{"parts":[{"data":` + data + `}]}]}`
	client, agent := syntheticGateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case agentPath + "/http/v1/tasks/job":
			_, _ = io.WriteString(w, task)
		case agentPath + "/http/v1/message:send":
			_, _ = io.WriteString(w, `{"task":`+task+`}`)
		case agentPath + "/http/v1/message:stream":
			_, _ = io.WriteString(w, "data: {\"task\":"+task+"}\n\n")
		default:
			t.Errorf("非預期請求 %s", r.URL.Path)
		}
	})
	body := corgi.Object{"message": corgi.Object{"messageId": "m1"}}
	for name, call := range map[string]func() (json.RawMessage, error){
		"send": func() (json.RawMessage, error) { return client.SendMessageRaw(t.Context(), agent, body) },
		"get":  func() (json.RawMessage, error) { return client.GetTaskRaw(t.Context(), agent, "job") },
		"stream": func() (json.RawMessage, error) {
			stream, err := client.StreamMessage(t.Context(), agent, body)
			if err != nil {
				return nil, err
			}
			defer stream.Close()
			return stream.NextRaw()
		},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := call()
			if err != nil {
				t.Fatal(err)
			}
			if output, err := corgi.OutputData(raw); err != nil || len(output) != 1 || string(output[0]) != data {
				t.Errorf("成果原文改變：%s err=%v", output, err)
			}
		})
	}
}
