package corgi

import (
	"context"
	"encoding/json"
	"mime"
	"slices"
	"strings"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/validation"
	sdk "github.com/whippet/corgi/sdks/go"
)

// submission 是已核對目標、尚未送出的工作。
type submission struct {
	req    rudy.Request
	target rudy.Target
	agent  sdk.Agent
	body   sdk.Object
}

// refused 說明在本機拒絕的原因。
func refused(kind rudy.ErrorKind, reason string) error {
	return &rudy.Error{Kind: kind, Reason: reason}
}

// validate 在取得憑證與連線前核對請求。
func validate(req rudy.Request) error {
	if err := a2a.Validate(req); err != nil {
		return err
	}
	if strings.ContainsRune(req.MessageID, 0) {
		return refused(rudy.InvalidRequest, "message ID contains NUL")
	}
	if len(req.Metadata) != 0 {
		return refused(rudy.UnsupportedCapability, "message metadata is not delivered")
	}
	return nil
}

// prepare 重新核對目標並編碼請求。失敗時尚未送件。
func (c *Client) prepare(ctx context.Context, req rudy.Request, streaming bool) (submission, error) {
	resolved, err := c.resolve(ctx)
	if err != nil {
		return submission{}, err
	}
	if streaming && !resolved.Card.Streaming {
		return submission{}, refused(rudy.UnsupportedCapability, "agent does not support streaming")
	}
	if !accepts(resolved.Card.InputModes, req.Attachments) {
		return submission{}, refused(rudy.UnsupportedCapability, "attachment type is not supported")
	}
	fields, err := a2a.EncodeSend(req)
	if err != nil {
		return submission{}, err
	}
	if err := checkInput(resolved.Agent.InputSchema, fields["message"]); err != nil {
		return submission{}, err
	}
	body := make(sdk.Object, len(fields))
	for name, value := range fields {
		body[name] = value
	}
	return submission{req, resolved.Target, published(resolved.Target), body}, nil
}

// checkInput 以業務契約驗證 Gateway 將交給 Agent 的任務輸入。Gateway 只公布契約，不驗證。
func checkInput(contract, message json.RawMessage) error {
	if contract == nil {
		return nil
	}
	schema, err := validation.Compile(contract)
	if err != nil {
		return refused(rudy.UnsupportedCapability, "business contract cannot be compiled")
	}
	var in struct {
		Parts json.RawMessage `json:"parts"`
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(message, &in) != nil || json.Unmarshal(in.Parts, &parts) != nil {
		return rudy.InvalidRequest
	}
	input := slices.Concat([]byte(`{"parts":`), in.Parts, []byte(`}`))
	if len(parts) == 1 {
		if data, ok := parts[0]["data"]; ok {
			input = data
		} else {
			input = slices.Concat([]byte(`{"text":`), parts[0]["text"], []byte(`}`))
		}
	}
	if schema.Check(input) != nil {
		return &rudy.Error{Kind: rudy.InvalidRequest, SourceCode: CodeInputMismatch, Reason: "input does not match business contract"}
	}
	return nil
}

// accepts 的類型規則同直連 Agent，另以 application/octet-stream 表示接受任何類型。
func accepts(modes []string, attachments []rudy.Attachment) bool {
	return slices.ContainsFunc(modes, func(mode string) bool {
		mode, _, _ = mime.ParseMediaType(mode)
		return mode == "application/octet-stream"
	}) || a2a.Card{InputModes: modes}.Accepts(attachments)
}

func (c *Client) record(s submission, id string, status rudy.Status) rudy.TaskRecord {
	return rudy.TaskRecord{RequestID: s.req.RequestID, SourceID: c.source.ID, SourceVersion: c.source.Version,
		Target: s.target, MessageID: s.req.MessageID, TaskID: id, Status: status}
}

func (c *Client) send(ctx context.Context, req rudy.Request) (rudy.Result, error) {
	result := a2a.NewResult(rudy.StatusNotSent)
	if err := validate(req); err != nil {
		return result, err
	}
	ctx, err := c.authorize(ctx)
	if err != nil {
		return result, err
	}
	s, err := c.prepare(ctx, req, false)
	if err != nil {
		return result, err
	}
	var raw json.RawMessage
	ex, err := c.call(ctx, retry.Send, func(ctx context.Context) (err error) {
		raw, err = c.api.SendMessageRaw(ctx, s.agent, s.body)
		return err
	})
	if err != nil {
		return c.settle(a2a.NewResult(ex.delivery()), err, s)
	}
	result, ok := a2a.DecodeReply(raw)
	if result.TaskID == "" {
		// 受管送件一律回覆任務，立即訊息也不採用。
		return c.settle(a2a.NewResult(rudy.StatusUnknown), ex.fail(rudy.InvalidResponse), s)
	}
	if !ok {
		err = ex.fail(rudy.InvalidResponse)
	}
	result, err = c.settle(result, err, s)
	if result.Status == rudy.StatusCompleted {
		return c.finish(ctx, result)
	}
	return result, err
}

// settle 整理送件結果並附上任務紀錄。未送件時沒有紀錄。
func (c *Client) settle(result rudy.Result, err error, s submission) (rudy.Result, error) {
	if result.Status == rudy.StatusNotSent {
		return result, err
	}
	record := c.record(s, result.TaskID, result.Status)
	if result.Status == rudy.StatusUnknown {
		_, err = retry.LostResponse(record, err)
	}
	result, _ = present(result)
	result.Task = &record
	return result, err
}

// finish 在得知任務結束後查件一次，以取得最後成果並驗證。
// 查件失敗或尚未顯示相同狀態時，保留已確認的結果。
func (c *Client) finish(ctx context.Context, known rudy.Result) (rudy.Result, error) {
	result, out, err := c.query(ctx, *known.Task)
	if err != nil {
		return known, err
	}
	if result.Status != known.Status {
		return known, failure(rudy.InvalidResponse, "")
	}
	return c.verifyReceipt(ctx, result, out), nil
}
