package rudytest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"strconv"
	"strings"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/kywk/rudy"
)

// CardState 決定名片的簽章狀態。
type CardState int

const (
	CardSigned   CardState = iota // 預設，簽章有效。
	CardUnsigned                  // 沒有簽章。
	CardTampered                  // 簽章後內容遭修改。
)

// Agent 模擬 A2A 1.0 Agent。兩種繫結共用相同行為。
type Agent struct {
	*Server
	protocol rudy.Protocol
	key      ed25519.PrivateKey
	card     CardState
	replies  []TaskReply
	tasks    []*task
	messages int
}

// TaskReply 決定一次送件的結果。零值為立即完成、文字 ok 的任務。
type TaskReply struct {
	Message string          // 非空時立即回覆訊息，不建立任務，忽略其他欄位。
	Working int             // 送件之後，前幾次查件仍為執行中。
	State   string          // 最後的 A2A 狀態，空值為 TASK_STATE_COMPLETED。
	Text    string          // 成果文字。
	Data    json.RawMessage // 成果 JSON，Agent 原樣送出。
}

// normalized 補上預設值，並與呼叫端的資料分開。
func (r TaskReply) normalized() TaskReply {
	r.State, r.Data = cmp.Or(r.State, string(sdk.TaskStateCompleted)), bytes.Clone(r.Data)
	if r.State == string(sdk.TaskStateCompleted) && r.Text == "" && r.Data == nil {
		r.Text = "ok"
	}
	return r
}

const (
	agentPath  = "/a2a"
	cardPath   = "/.well-known/agent-card.json"
	cardKeyRef = "rudytest-card-key"
	keyID      = "rudytest-key"
)

// NewAgent 啟動模擬 Agent，protocol 為 A2AHTTPJSON 或 A2AJSONRPC。
func NewAgent(tb testing.TB, protocol rudy.Protocol) *Agent {
	tb.Helper()
	if protocol != rudy.A2AHTTPJSON && protocol != rudy.A2AJSONRPC {
		tb.Fatalf("rudytest: unsupported agent protocol %q", protocol)
	}
	a := &Agent{Server: newServer(tb), protocol: protocol, key: newKey(tb)}
	a.run(a, func() rudy.Source {
		source := a.newSource(rudy.SourceAgent, agentPath)
		source.Protocol = protocol
		source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, a.base+cardPath)
		return source
	})
	return a
}

// SignedSource 同 Source，另要求名片簽章有效。
func (a *Agent) SignedSource() rudy.Source {
	source := a.Source()
	source.CardTrust.SigningKeyRef = cardKeyRef
	der, err := x509.MarshalPKIXPublicKey(a.key.Public())
	if err != nil {
		panic(err)
	}
	source.Runtime.Credentials = rudy.MemoryResolver{credentialRef: credential,
		cardKeyRef: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}
	return source
}

// SetCard 改變之後取得的名片。
func (a *Agent) SetCard(state CardState) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.card = state
}

// Reply 排定之後各次送件的結果，用完後採零值。
func (a *Agent) Reply(replies ...TaskReply) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range replies {
		a.replies = append(a.replies, r.normalized())
	}
}

// TaskIDs 依建立順序回傳任務識別碼，含回應遺失的任務。
func (a *Agent) TaskIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return taskIDs(a.tasks)
}

func taskIDs(tasks []*task) []string {
	var ids []string
	for _, t := range tasks {
		ids = append(ids, t.id)
	}
	return ids
}

func (a *Agent) classify(x *exchange) {
	path, inside := strings.CutPrefix(x.URL.Path, agentPath)
	switch {
	case x.Method == http.MethodGet && x.URL.Path == cardPath:
		x.op = Card
	case !inside:
	case a.protocol == rudy.A2AHTTPJSON:
		x.restCall(path)
	case x.Method == http.MethodPost && path == "":
		x.rpcCall()
	}
}

func (a *Agent) fail(x *exchange, status int) {
	x.reply(status, x.contentType(), x.errorBody(httpErrors[status]))
}

func (a *Agent) serve(x *exchange) {
	switch x.op {
	case Card:
		a.mu.Lock()
		state := a.card
		a.mu.Unlock()
		x.reply(http.StatusOK, "application/json", encodeCard(a.describe(), state, a.key))
	case Send, Stream:
		if _, ok := x.message(); ok {
			a.accept(x)
		}
	case Get, Cancel, Subscribe:
		a.mu.Lock()
		found := findTask(a.tasks, x.target)
		a.mu.Unlock()
		x.existing(&a.mu, found)
	default:
		a.fail(x, http.StatusNotFound)
	}
}

func findTask(tasks []*task, id string) *task {
	for _, t := range tasks {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (a *Agent) describe() sdk.AgentCard {
	binding := sdk.TransportProtocolHTTPJSON
	if a.protocol == rudy.A2AJSONRPC {
		binding = sdk.TransportProtocolJSONRPC
	}
	modes := []string{"text/plain", "application/json"}
	return sdk.AgentCard{Name: "rudytest-agent", Version: "1", Description: "rudytest agent",
		SupportedInterfaces: []*sdk.AgentInterface{sdk.NewAgentInterface(a.base+agentPath, binding)},
		Capabilities:        sdk.AgentCapabilities{Streaming: true}, DefaultInputModes: modes, DefaultOutputModes: modes,
		Skills: []sdk.AgentSkill{{ID: "echo", Name: "echo", Description: "synthetic replies", Tags: []string{"test"}}}}
}

// accept 建立任務或立即回覆訊息。每次送件都是新的工作，與訊息識別碼無關。
func (a *Agent) accept(x *exchange) {
	a.mu.Lock()
	reply := TaskReply{}.normalized()
	if len(a.replies) != 0 {
		reply, a.replies = a.replies[0], a.replies[1:]
	}
	if reply.Message != "" {
		a.messages++
		message := &sdk.Message{ID: "message-" + strconv.Itoa(a.messages), Role: sdk.MessageRoleAgent, Parts: sdk.ContentParts{sdk.NewTextPart(reply.Message)}}
		a.mu.Unlock()
		body := marshal(sdk.StreamResponse{Event: message})
		if x.op == Stream {
			x.snapshot(body)
		} else {
			x.result(body)
		}
		return
	}
	id := strconv.Itoa(len(a.tasks) + 1)
	t := &task{id: "task-" + id, context: "context-" + id, reply: reply, state: sdk.TaskStateSubmitted}
	a.tasks = append(a.tasks, t)
	if x.op == Send {
		t.state = sdk.TaskStateWorking
		if reply.Working <= 0 {
			t.settle()
		}
	}
	view := t.view(x)
	a.mu.Unlock()
	if x.op == Stream {
		x.follow(&a.mu, t, view)
		return
	}
	x.result(t.encode(sdk.StreamResponse{Event: view}))
}

func newKey(tb testing.TB) ed25519.PrivateKey {
	tb.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatalf("rudytest: generate key: %v", err)
	}
	return key
}

// encodeCard 產生名片。相同內容與狀態的位元組固定，可用於摘要核對。
func encodeCard(card sdk.AgentCard, state CardState, key ed25519.PrivateKey) []byte {
	raw := marshal(card)
	if state == CardUnsigned {
		return raw
	}
	signer, err := a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: key, KeyID: keyID})
	if err != nil {
		panic(err)
	}
	signature, err := signer.Sign(context.Background(), raw)
	if err != nil {
		panic(err)
	}
	card.Signatures = []sdk.AgentCardSignature{*signature}
	if state == CardTampered {
		card.Description += " (tampered)"
	}
	return marshal(card)
}
