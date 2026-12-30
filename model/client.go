package model

import (
	"context"
	"errors"
	"slices"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/openai"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/telemetry"
	"github.com/kywk/rudy/internal/transport"
)

// Client 綁定單一模型來源，可並行使用。
type Client struct {
	source rudy.Source
	policy retry.Policy
	api    *openai.Client
}

// New 只檢查設定，不連線、不取得憑證。來源種類不是模型時回報 InvalidConfig。
func New(source rudy.Source) (*Client, error) {
	if source.Kind != rudy.SourceModel {
		return nil, &rudy.Error{Kind: rudy.InvalidConfig, Reason: "Kind must be model"}
	}
	client, err := transport.New(source)
	if err != nil {
		return nil, err
	}
	source.Capabilities = slices.Clone(source.Capabilities)
	return &Client{source, retry.Policy{Timeouts: source.Timeouts, MaxReadRetries: source.MaxReadRetries}, openai.New(source.Endpoint, client)}, nil
}

// Capabilities 回傳消費端在來源設定宣告的能力，不連線。
func (c *Client) Capabilities() []rudy.Capability { return slices.Clone(c.source.Capabilities) }

// CheckConnection 以模型清單核對連線與身分，不推論。
// 端點沒有模型清單時回報 UnsupportedCapability，不改用試跑。
func (c *Client) CheckConnection(ctx context.Context) error {
	op := telemetry.Start(ctx, c.source, "check_connection")
	_, err := c.discover(op.Context)
	op.End("", rudy.Result{}, err)
	return err
}

// Discover 列出端點公布的模型，不推論。
func (c *Client) Discover(ctx context.Context) ([]Info, error) {
	op := telemetry.Start(ctx, c.source, "discover")
	infos, err := c.discover(op.Context)
	op.End("", rudy.Result{}, err)
	return infos, err
}

func (c *Client) discover(ctx context.Context) ([]Info, error) {
	var infos []Info
	err := c.policy.Do(ctx, retry.Discover, func(ctx context.Context) error {
		models, err := c.api.Models(ctx)
		for _, m := range models {
			infos = append(infos, Info(m))
		}
		return err
	})
	return infos, err
}

// Probe 送出一次實際推論，可能產生費用。只在呼叫端明確要求時使用。
func (c *Client) Probe(ctx context.Context) (Response, error) {
	op := telemetry.Start(ctx, c.source, "probe")
	reply, err := c.generate(op.Context, Request{Request: rudy.Request{Input: rudy.Input{Text: "ping"}}})
	op.End("", reply.Result, err)
	return reply, err
}

// Generate 送出一次推論並等待完整回覆，不自動重送。
// 取得錯誤時仍須檢查 Status 與已取得的內容。
func (c *Client) Generate(ctx context.Context, req Request) (Response, error) {
	op := telemetry.Start(ctx, c.source, "generate")
	reply, err := c.generate(op.Context, req)
	reply, err = verify(reply, err, req)
	op.End(req.RequestID, reply.Result, err)
	return reply, err
}

// verify 驗證結構化成果。拒答與工具要求沒有成果可驗證。
func verify(reply Response, err error, req Request) (Response, error) {
	if err == nil && reply.Refusal == "" && len(reply.ToolCalls) == 0 {
		reply.Result, err = rudy.VerifyOutput(reply.Result, req.OutputSchema)
	}
	return reply, err
}

func (c *Client) generate(ctx context.Context, req Request) (Response, error) {
	reply := openai.NewReply(rudy.StatusNotSent)
	in, err := c.prepare(req)
	if err != nil {
		return response(reply), err
	}
	err = c.policy.Do(ctx, retry.Inference, func(ctx context.Context) (err error) {
		reply, err = c.api.Generate(ctx, c.source.Protocol, in)
		return err
	})
	if reply.Status == rudy.StatusUnknown {
		// 只借用 LostResponse 補上 UnknownOutcome，模型沒有可查回的任務紀錄。
		_, err = retry.LostResponse(rudy.TaskRecord{}, err)
	}
	return response(reply), err
}

// Stream 送出一次串流推論，逐段呼叫 onEvent，結束後回傳重組的完整回覆，不自動重送。
// onEvent 為 nil 時只重組結果。取得錯誤時仍須檢查 Status 與已收到的內容，
// 未確認完成的工具參數可能不完整，不可執行。
func (c *Client) Stream(ctx context.Context, req Request, onEvent EventFunc) (Response, error) {
	op := telemetry.Start(ctx, c.source, "stream")
	reply, err := c.stream(op.Context, req, onEvent)
	reply, err = verify(reply, err, req)
	op.End(req.RequestID, reply.Result, err)
	return reply, err
}

func (c *Client) stream(ctx context.Context, req Request, onEvent EventFunc) (Response, error) {
	reply := openai.NewReply(rudy.StatusNotSent)
	in, err := c.prepare(req, rudy.CapabilityStreaming)
	if err != nil {
		return response(reply), err
	}
	var failed error
	emit := func(ctx context.Context, event rudy.Event) error {
		if onEvent == nil {
			return nil
		}
		event.RequestID = req.RequestID
		failed = onEvent(ctx, event)
		return failed
	}
	err = c.policy.Do(ctx, retry.Inference, func(ctx context.Context) (err error) {
		reply, err = c.api.Stream(ctx, c.policy, c.source.Protocol, in, emit)
		return err
	})
	if reply.Status == rudy.StatusUnknown {
		_, err = retry.LostResponse(rudy.TaskRecord{}, err)
	}
	if failed != nil {
		// 錯誤分類會去除原始錯誤，回呼的錯誤須在分類後才合併。
		err = errors.Join(failed, err)
	}
	return response(reply), err
}
