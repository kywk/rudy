package rudytest

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"strings"
	"sync"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/errordetails"
)

// task 是 Agent 與 Corgi 共用的任務。欄位由 Server.mu 保護。
type task struct {
	id      string
	context string
	reply   TaskReply
	state   sdk.TaskState // 消費端目前可見的狀態。
	polls   int           // 已回覆執行中的查件次數。
	settled bool          // 已到達最後狀態。
	*managed
}

// poll 推進一次查件。
func (t *task) poll() {
	switch {
	case t.settled:
	case t.polls < t.reply.Working:
		t.polls++
		t.state = sdk.TaskStateWorking
	default:
		t.settle()
	}
}

func (t *task) settle() {
	if t.settled {
		return
	}
	t.settled, t.state = true, sdk.TaskState(t.reply.State)
	if t.state == sdk.TaskStateCanceled {
		t.markCanceled()
	}
}

func (t *task) ended() bool { return t.settled && t.state.Terminal() }

func (t *task) cancel() bool {
	if t.ended() {
		return false
	}
	t.settled, t.state = true, sdk.TaskStateCanceled
	t.markCanceled()
	return true
}

// output 回傳最後狀態附帶的成果，沒有成果時為 nil。
func (t *task) output(state sdk.TaskState) *sdk.Artifact {
	if state != sdk.TaskState(t.reply.State) || t.managed != nil && state != sdk.TaskStateCompleted {
		return nil
	}
	artifact := &sdk.Artifact{ID: "result"}
	if t.reply.Text != "" {
		artifact.Parts = append(artifact.Parts, sdk.NewTextPart(t.reply.Text))
	}
	if t.reply.Data != nil {
		part := sdk.NewDataPart(dataMark)
		part.MediaType = "application/json"
		artifact.Parts = append(artifact.Parts, part)
	}
	if artifact.Parts == nil {
		return nil
	}
	return artifact
}

// summary 只有狀態與擴充資料，不含成果。
func (t *task) summary(x *exchange) *sdk.Task {
	return &sdk.Task{ID: sdk.TaskID(t.id), ContextID: t.context, Status: sdk.TaskStatus{State: t.state}, Metadata: t.metadata(x)}
}

func (t *task) view(x *exchange) *sdk.Task {
	out := t.summary(x)
	if artifact := t.output(t.state); t.settled && artifact != nil {
		out.Artifacts = []*sdk.Artifact{artifact}
	}
	return out
}

// dataMark 在編碼後換成成果原文，json.Marshal 會改寫 RawMessage 的空白與跳脫字元。
const dataMark = "\x00data"

func (t *task) encode(v any) []byte {
	return bytes.Replace(marshal(v), marshal(dataMark), t.reply.Data, 1)
}

// a2aError 對應兩種繫結的錯誤。reason 為空時沒有對應的 A2A 錯誤。
type a2aError struct {
	status         int
	name, reason   string
	code           int
	message, extra string // extra 為 Corgi 另加的原因。
}

var (
	errInvalidParams = a2aError{400, "INVALID_ARGUMENT", "INVALID_PARAMS", -32602, "invalid params", ""}
	errMissing       = a2aError{404, "NOT_FOUND", "TASK_NOT_FOUND", -32001, "task not found", ""}
	errNotCancelable = a2aError{400, "FAILED_PRECONDITION", "TASK_NOT_CANCELABLE", -32002, "task cannot be canceled", ""}
	errUnsupported   = a2aError{400, "FAILED_PRECONDITION", "UNSUPPORTED_OPERATION", -32004, "this operation is not supported", ""}
	errDenied        = a2aError{403, "PERMISSION_DENIED", "UNAUTHORIZED", -31403, "permission denied", ""}
)

// httpErrors 是傳輸層的錯誤，兩種繫結都以 HTTP 狀態碼表示。
var httpErrors = map[int]a2aError{
	401: {401, "UNAUTHENTICATED", "UNAUTHENTICATED", -31401, "unauthenticated", ""},
	403: errDenied,
	404: {404, "NOT_FOUND", "METHOD_NOT_FOUND", -32601, "method not found", ""},
	429: {429, "RESOURCE_EXHAUSTED", "", -32000, "rate limit exceeded", ""},
	503: {503, "UNAVAILABLE", "", -32000, "service unavailable", ""},
}

func (x *exchange) errorBody(e a2aError) []byte {
	var details []*errordetails.Typed
	if e.extra != "" {
		details = append(details, errordetails.NewFromStruct(object{"reason": e.extra}))
	}
	if e.reason != "" {
		details = append(details, errordetails.NewErrorInfo(e.reason, sdk.ProtocolDomain, nil))
	}
	if x.rpc != nil {
		fields := object{"code": e.code, "message": e.message}
		if details != nil {
			fields["data"] = details
		}
		return marshal(object{"jsonrpc": "2.0", "id": x.rpc, "error": fields})
	}
	fields := object{"code": e.status, "status": e.name, "message": e.message}
	if details != nil {
		fields["details"] = details
	}
	return marshal(object{"error": fields})
}

func (x *exchange) contentType() string {
	if x.rpc != nil {
		return "application/json"
	}
	return "application/a2a+json"
}

// reject 回覆操作本身的錯誤。與 a2a-go 相同，只接受事件串流的請求以事件回報。
func (x *exchange) reject(e a2aError) {
	body := x.errorBody(e)
	switch {
	case (x.op == Stream || x.op == Subscribe) && !acceptsJSON(x.Header):
		x.open()
		x.event("", body)
		x.finish("")
	case x.rpc != nil:
		x.reply(http.StatusOK, x.contentType(), body)
	default:
		x.reply(e.status, x.contentType(), body)
	}
}

func acceptsJSON(header http.Header) bool {
	for part := range strings.SplitSeq(strings.Join(header.Values("Accept"), ","), ",") {
		media, _, _ := mime.ParseMediaType(part)
		if media == "application/json" || media == "application/a2a+json" {
			return true
		}
	}
	return false
}

// wrap 加上 JSON-RPC 外層。直接串接，保留成果原文。
func (x *exchange) wrap(payload []byte) []byte {
	if x.rpc == nil {
		return payload
	}
	return bytes.Join([][]byte{[]byte(`{"jsonrpc":"2.0","id":`), x.rpc, []byte(`,"result":`), payload, []byte(`}`)}, nil)
}

func (x *exchange) result(payload []byte) {
	x.reply(http.StatusOK, x.contentType(), x.wrap(payload))
}

// follow 送出任務直到最後狀態。中斷時不執行到推進狀態的步驟，查件進度因此不變。
func (x *exchange) follow(mu sync.Locker, t *task, first *sdk.Task) {
	send := func(e sdk.Event) { x.event("", x.wrap(t.encode(sdk.StreamResponse{Event: e}))) }
	status := func(state sdk.TaskState, metadata object) {
		send(&sdk.TaskStatusUpdateEvent{TaskID: first.ID, ContextID: first.ContextID, Status: sdk.TaskStatus{State: state}, Metadata: metadata})
	}
	x.open()
	send(first)
	status(sdk.TaskStateWorking, nil)
	mu.Lock()
	final := sdk.TaskState(t.reply.State)
	if t.settled {
		final = t.state // 送出期間已由另一個請求取消或完成。
	}
	artifact := t.output(final)
	mu.Unlock()
	if artifact != nil {
		send(&sdk.TaskArtifactUpdateEvent{TaskID: first.ID, ContextID: first.ContextID, Artifact: artifact, LastChunk: true})
	}
	mu.Lock()
	t.settle()
	final, metadata := t.state, t.metadata(x)
	mu.Unlock()
	status(final, metadata)
	x.finish("")
}

// snapshot 以單一事件回覆不會再有進展的任務。
func (x *exchange) snapshot(body []byte) {
	x.open()
	x.event("", x.wrap(body))
	x.finish("")
}

// existing 處理對既有任務的操作，兩種服務共用。
func (x *exchange) existing(mu sync.Locker, t *task) {
	if t == nil {
		x.reject(errMissing)
		return
	}
	mu.Lock()
	switch x.op {
	case Get:
		t.poll()
	case Cancel:
		if !t.cancel() {
			mu.Unlock()
			x.reject(errNotCancelable)
			return
		}
	case Subscribe:
		ended, settled := t.ended(), t.settled
		if !settled {
			t.state = sdk.TaskStateWorking
		}
		view := t.view(x)
		mu.Unlock()
		switch {
		case ended:
			x.reject(errUnsupported)
		case settled:
			x.snapshot(t.encode(sdk.StreamResponse{Event: view}))
		default:
			x.follow(mu, t, view)
		}
		return
	}
	body := t.encode(t.view(x))
	mu.Unlock()
	x.result(body)
}

// restCall 辨識 HTTP+JSON 的操作，path 為端點之後的部分。
func (x *exchange) restCall(path string) {
	id, isTask := strings.CutPrefix(path, "/tasks/")
	name, action, _ := strings.Cut(id, ":")
	switch {
	case x.Method == http.MethodPost && path == "/message:send":
		x.op, x.params = Send, x.body
	case x.Method == http.MethodPost && path == "/message:stream":
		x.op, x.params = Stream, x.body
	case !isTask || name == "" || strings.Contains(id, "/"):
	case x.Method == http.MethodGet && action == "":
		x.op, x.target = Get, name
	case x.Method == http.MethodPost && action == "cancel":
		x.op, x.target = Cancel, name
	case (x.Method == http.MethodPost || x.Method == http.MethodGet) && action == "subscribe":
		x.op, x.target = Subscribe, name
	}
}

// rpcCall 辨識 JSON-RPC 的操作。
func (x *exchange) rpcCall() {
	x.rpc = json.RawMessage("null")
	var in struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(x.body, &in) != nil {
		return
	}
	if in.ID != nil {
		x.rpc = in.ID
	}
	op, known := map[string]Operation{"SendMessage": Send, "SendStreamingMessage": Stream, "GetTask": Get,
		"CancelTask": Cancel, "SubscribeToTask": Subscribe}[in.Method]
	if !known {
		return
	}
	var params struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(in.Params, &params)
	x.op, x.params, x.target = op, in.Params, params.ID
}

// message 解析送件內容。補件不在模擬範圍，以協定的不支援錯誤回覆。
func (x *exchange) message() (*sdk.SendMessageRequest, bool) {
	var req sdk.SendMessageRequest
	if json.Unmarshal(x.params, &req) != nil || req.Message == nil || req.Message.ID == "" ||
		req.Message.Role != sdk.MessageRoleUser || len(req.Message.Parts) == 0 {
		x.reject(errInvalidParams)
		return nil, false
	}
	if req.Message.TaskID != "" {
		x.reject(errUnsupported)
		return nil, false
	}
	return &req, true
}
