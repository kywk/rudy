package rudytest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
)

const (
	receiptURI       = "https://corgi.internal/ext/receipt/v1"
	recoveryURI      = "https://corgi.internal/ext/recovery/v1"
	stopURI          = "https://corgi.internal/ext/stop/v1"
	usageURI         = "https://corgi.internal/ext/usage/v1"
	extensionsHeader = "A2A-Extensions"
	messageIDHeader  = "Corgi-Message-Id"
	agentID          = "agent-1"
)

// managed 是 Corgi 任務另外保存的資料。直連 Agent 的任務為 nil。
type managed struct {
	project, messageID, input string
	attempt                   string
	receipt, usage            object
	canceledAt                int64
	stoppedAt, releasedAt     int64
}

func (m *managed) markCanceled() {
	if m != nil {
		m.canceledAt = time.Now().UnixMilli()
	}
}

// confirmStop 保留首次觀測的時間，重複呼叫只補上缺少的項目。
func (m *managed) confirmStop(released bool) {
	now := max(time.Now().UnixMilli(), m.canceledAt)
	if m.stoppedAt == 0 {
		m.stoppedAt = now
	}
	if released && m.releasedAt == 0 {
		m.releasedAt = now
	}
}

// metadata 依協商結果附上擴充資料，直連 Agent 沒有。
func (t *task) metadata(x *exchange) object {
	switch {
	case t.managed == nil:
	case t.state == sdk.TaskStateCompleted:
		out := object{}
		if x.receipt && t.managed.receipt != nil {
			out[receiptURI] = t.managed.receipt
		}
		if x.usage && t.managed.usage != nil {
			out[usageURI] = t.managed.usage
		}
		if len(out) != 0 {
			return out
		}
	case t.state == sdk.TaskStateCanceled && t.canceledAt != 0 && x.op != Cancel:
		stop := object{"taskId": t.id, "attemptId": t.attempt, "agentId": agentID, "canceledAtMs": t.canceledAt}
		if t.stoppedAt != 0 {
			stop["stoppedAtMs"] = t.stoppedAt
		}
		if t.releasedAt != 0 {
			stop["releasedAtMs"] = t.releasedAt
		}
		return object{stopURI: stop}
	}
	return nil
}

func encodeSegment(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func publicKeys(key ed25519.PrivateKey) []byte {
	return marshal(object{"keys": []object{{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig",
		"kid": keyID, "x": encodeSegment(key.Public().(ed25519.PublicKey))}}})
}

func (c *Corgi) signReceipt(t *task, state ReceiptState) object {
	if state == ReceiptMissing {
		return nil
	}
	output := t.reply.Data
	if state == ReceiptTampered {
		output = append(slices.Clone(output), " tampered"...)
	}
	digest := sha256.Sum256(output)
	receipt := object{"receiptId": "receipt-" + t.id, "taskId": t.id, "attemptId": t.attempt, "agentId": agentID,
		"outputSha256": hex.EncodeToString(digest[:]), "issuedAt": time.Now().UTC().Truncate(time.Microsecond)}
	signed := encodeSegment(marshal(object{"alg": "EdDSA", "kid": keyID})) + "." + encodeSegment(marshal(receipt))
	receipt["jws"] = signed + "." + encodeSegment(ed25519.Sign(c.key, []byte(signed)))
	return receipt
}

func (u *CorgiUsage) record(attempt string) object {
	if u == nil {
		return nil
	}
	out := object{"attemptId": attempt}
	for name, value := range map[string]string{"modelProfile": u.ModelProfile, "estimatedCost": u.EstimatedCost, "currency": u.Currency} {
		if value != "" {
			out[name] = value
		}
	}
	for name, value := range map[string]*int64{"inputTokens": u.InputTokens, "outputTokens": u.OutputTokens} {
		if value != nil {
			out[name] = *value
		}
	}
	return out
}

// negotiate 處理擴充標頭，查回的格式不符時回傳 false。
func (x *exchange) negotiate() (messageID string, ok bool) {
	recovery := 0
	for uri := range strings.SplitSeq(strings.Join(x.Header.Values(extensionsHeader), ","), ",") {
		switch strings.TrimSpace(uri) {
		case recoveryURI:
			recovery++
		case receiptURI:
			x.receipt = true
		case usageURI:
			x.usage = true
		}
	}
	ids := x.Header.Values(messageIDHeader)
	if recovery != 0 || len(ids) != 0 {
		if recovery != 1 || len(ids) != 1 || x.op != Lookup || x.URL.RawQuery != "pageSize=1" {
			return "", false
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(ids[0])
		if err != nil || len(raw) == 0 || !utf8.Valid(raw) || slices.Contains(raw, 0) {
			return "", false
		}
		messageID = string(raw)
	}
	if x.receipt {
		x.w.Header().Add(extensionsHeader, receiptURI)
	}
	if x.usage {
		x.w.Header().Add(extensionsHeader, usageURI)
	}
	return messageID, true
}

func (c *Corgi) dataPlane(x *exchange) {
	messageID, ok := x.negotiate()
	if !ok {
		c.fail(x, http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	state, paused := c.card, c.paused
	c.mu.Unlock()
	switch {
	case x.op == Card:
		if x.alias != alias || paused {
			c.fail(x, http.StatusNotFound)
			return
		}
		x.reply(http.StatusOK, "application/json", encodeCard(c.describe(x.project), state, c.key))
	case x.alias != alias:
		x.reject(errMissing)
	case x.op == Lookup:
		c.lookup(x, messageID)
	case x.op == Send, x.op == Stream:
		if paused {
			x.reject(errDenied)
			return
		}
		if req, ok := x.message(); ok {
			c.submit(x, req)
		}
	default:
		c.mu.Lock()
		found := findTask(c.tasks, x.target)
		if found != nil && found.project != x.project {
			found = nil
		}
		c.mu.Unlock()
		x.existing(&c.mu, found)
	}
}

// describe 只宣告模擬服務實作的介面與擴充。
func (c *Corgi) describe(project string) sdk.AgentCard {
	modes := []string{"application/json", "text/plain", "application/octet-stream"}
	return sdk.AgentCard{Name: alias, Version: "1", Description: alias,
		SupportedInterfaces: []*sdk.AgentInterface{sdk.NewAgentInterface(c.agentURL(project)+"/http/v1", sdk.TransportProtocolHTTPJSON)},
		Capabilities: sdk.AgentCapabilities{Streaming: true, Extensions: []sdk.AgentExtension{{URI: receiptURI}, {URI: usageURI},
			{URI: recoveryURI, Params: object{"lookupByMessageId": true, "retention": "taskLifetime"}}}},
		DefaultInputModes: modes, DefaultOutputModes: modes,
		Skills:               []sdk.AgentSkill{{ID: alias, Name: alias, Description: alias, Tags: []string{alias}}},
		SecuritySchemes:      sdk.NamedSecuritySchemes{"bearer": sdk.HTTPAuthSecurityScheme{Scheme: "bearer"}},
		SecurityRequirements: sdk.SecurityRequirementsOptions{{"bearer": {}}}}
}

// findMessage 須在持有 mu 時呼叫。
func (c *Corgi) findMessage(project, messageID string) *task {
	for _, t := range c.tasks {
		if t.project == project && t.messageID == messageID {
			return t
		}
	}
	return nil
}

func (c *Corgi) lookup(x *exchange, messageID string) {
	if messageID == "" {
		c.fail(x, http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	page, result := sdk.ListTasksResponse{Tasks: []*sdk.Task{}, PageSize: 1}, "unknown"
	if t := c.findMessage(x.project, messageID); t != nil {
		page.Tasks, page.TotalSize, result = append(page.Tasks, t.summary(x)), 1, "found"
	}
	c.mu.Unlock()
	x.w.Header().Add(extensionsHeader, recoveryURI)
	x.w.Header().Set("Corgi-Lookup", result)
	x.result(marshal(page))
}

// fingerprint 是防重比對的內容。與 Gateway 相同，不含訊息的中繼資料。
func fingerprint(m *sdk.Message) string {
	return string(canonical(marshal(object{"context": m.ContextID, "parts": m.Parts})))
}

// submit 建立或沿用任務。與 Gateway 相同，只有未要求立即返回時才在首次回覆附上結果。
func (c *Corgi) submit(x *exchange, req *sdk.SendMessageRequest) {
	input := fingerprint(req.Message)
	c.mu.Lock()
	t := c.findMessage(x.project, req.Message.ID)
	replayed := t != nil
	if replayed && t.input != input {
		c.mu.Unlock()
		conflict := errInvalidParams
		conflict.message, conflict.extra = "idempotency_conflict", "idempotency_conflict"
		x.reject(conflict)
		return
	}
	if !replayed {
		t = c.create(x.project, req.Message, input)
	}
	if x.op == Stream {
		view, ended := t.summary(x), t.settled
		if ended {
			view = t.view(x)
		}
		c.mu.Unlock()
		if ended {
			x.snapshot(t.encode(sdk.StreamResponse{Event: view}))
		} else {
			x.follow(&c.mu, t, view)
		}
		return
	}
	view := t.summary(x)
	if req.Config == nil || !req.Config.ReturnImmediately {
		if t.reply.Working <= t.polls {
			t.settle()
		} else if !t.settled {
			t.state = sdk.TaskStateWorking
		}
		view = t.view(x)
	}
	c.mu.Unlock()
	x.result(t.encode(sdk.StreamResponse{Event: view}))
}

// create 須在持有 mu 時呼叫。
func (c *Corgi) create(project string, m *sdk.Message, input string) *task {
	reply := CorgiReply{}.normalized()
	if len(c.replies) != 0 {
		reply, c.replies = c.replies[0], c.replies[1:]
	}
	id := strconv.Itoa(len(c.tasks) + 1)
	t := &task{id: "task-" + id, context: m.ContextID, reply: reply.TaskReply, state: sdk.TaskStateSubmitted,
		managed: &managed{project: project, messageID: m.ID, input: input, attempt: "attempt-" + id}}
	if t.context == "" {
		t.context = "context-" + id
	}
	t.managed.receipt = c.signReceipt(t, reply.Receipt)
	t.managed.usage = reply.Usage.record(t.attempt)
	c.tasks = append(c.tasks, t)
	return t
}
