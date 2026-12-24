package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/telemetry"
	"github.com/kywk/rudy/model"
)

// tasks 是外部 Agent 與 Corgi 共用的任務操作。
type tasks interface {
	Send(context.Context, rudy.Request) (rudy.Result, error)
	Stream(context.Context, rudy.Request, rudy.RunOptions) (rudy.Result, error)
	Get(context.Context, rudy.TaskRecord) (rudy.Result, error)
	Wait(context.Context, rudy.TaskRecord) (rudy.Result, error)
}

// run 選擇管道並核對成果。ctx 供回呼使用，op 標示內部的操作。
func run(ctx context.Context, op *telemetry.Operation, source rudy.Source, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	result := a2a.NewResult(rudy.StatusNotSent)
	var client tasks
	var err error
	policy := source.ReceiptPolicy
	switch source.Kind {
	case rudy.SourceAgent:
		client, err = agent.New(source)
	case rudy.SourceCorgi:
		client, err = corgi.New(source)
		if policy == "" {
			policy = rudy.ReceiptRequired
		}
	default:
		// 其他種類由 model.New 回報 InvalidConfig。
		return infer(ctx, op, source, req, opts.OnEvent)
	}
	if err != nil {
		return result, err
	}
	if opts.OnEvent != nil {
		result, err = follow(ctx, op, client, source.Timeouts, req, opts)
	} else {
		result, err = await(ctx, op, client, req, opts.OnTask)
	}
	return accept(result, err, req, policy)
}

// infer 送出一次推論。拒答與工具要求沒有可採用的成果，不執行工具。
func infer(ctx context.Context, op *telemetry.Operation, source rudy.Source, req rudy.Request, onEvent func(context.Context, rudy.Event) error) (rudy.Result, error) {
	client, err := model.New(source)
	if err != nil {
		return a2a.NewResult(rudy.StatusNotSent), err
	}
	var reply model.Response
	if onEvent == nil {
		reply, err = client.Generate(op.Nest(), model.Request{Request: req})
	} else {
		reply, err = client.Stream(op.Nest(), model.Request{Request: req}, func(_ context.Context, event rudy.Event) error {
			return onEvent(ctx, event)
		})
	}
	result := reply.Result
	if err != nil || result.Status != rudy.StatusCompleted {
		return result, err
	}
	switch {
	case reply.Refusal != "":
		// 字串一定可以編碼。
		reason, _ := json.Marshal(reply.Refusal)
		if result.Metadata = maps.Clone(result.Metadata); result.Metadata == nil {
			result.Metadata = make(map[string]json.RawMessage)
		}
		result.Metadata["model.refusal"] = reason
		return result, unusable("refusal")
	case len(reply.ToolCalls) != 0:
		return result, unusable("tool_calls")
	}
	return result, nil
}

func unusable(code string) error {
	return &rudy.Error{Kind: rudy.InvalidResponse, SourceCode: code, Reason: "model returned no output"}
}

// await 送件後等待。取得任務識別碼即先保存，送件附帶錯誤時也一樣。
func await(ctx context.Context, op *telemetry.Operation, client tasks, req rudy.Request, onTask func(context.Context, rudy.TaskRecord) error) (rudy.Result, error) {
	result, err := client.Send(op.Nest(), req)
	if result.TaskID != "" && onTask != nil {
		if err := onTask(ctx, *result.Task); err != nil {
			return result, err
		}
	}
	if err != nil || result.Status != rudy.StatusAccepted {
		return complete(op.Nest(), client, result, err)
	}
	return client.Wait(op.Nest(), *result.Task)
}

// complete 在外部 Agent 送件即完成卻沒有成果時查件一次，不重送。Corgi 已自行查件。
// 因沒有成果而未通過的結構驗證不採用，由 accept 以補查後的成果重新驗證。
func complete(ctx context.Context, client tasks, result rudy.Result, err error) (rudy.Result, error) {
	verified := &result.Verification
	if err != nil && verified.Schema.Status != rudy.VerificationFailedStatus || !omitted(result) {
		return result, err
	}
	verified.Status, verified.Reason, verified.Schema = verified.Receipt.Status, verified.Receipt.Reason, rudy.CheckResult{Status: rudy.Unverified}
	latest, err := client.Get(ctx, *result.Task)
	if err != nil {
		return result, err
	}
	if latest.Status != rudy.StatusCompleted {
		return result, &rudy.Error{Kind: rudy.InvalidResponse, Reason: "task is no longer completed"}
	}
	return latest, nil
}

// omitted 判斷外部 Agent 已完成的任務是否缺少成果，或成果為 null、空陣列。立即訊息沒有任務。
func omitted(result rudy.Result) bool {
	if result.Status != rudy.StatusCompleted || result.TaskID == "" || result.Task.Target.Kind != rudy.SourceAgent {
		return false
	}
	// RawOutput 是可解析的成果陣列原文，null 已視為沒有成果。
	rest := bytes.TrimLeft(result.RawOutput, "[ \t\r\n")
	return len(rest) == 0 || rest[0] == ']'
}

// follow 訂閱事件。取得任務後中斷時改以查件等待，兩者共用等待期限。
func follow(ctx context.Context, op *telemetry.Operation, client tasks, timeouts rudy.Timeouts, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	live, cancel := retry.Policy{Timeouts: timeouts}.WaitContext(op.Nest())
	defer cancel()
	// 回呼可能自行回傳 Rudy 的錯誤分類，須與來源中斷分開。
	failed := false
	note := func(err error) error {
		failed = failed || err != nil
		return err
	}
	wrapped := rudy.RunOptions{OnEvent: func(_ context.Context, event rudy.Event) error { return note(opts.OnEvent(ctx, event)) }}
	if opts.OnTask != nil {
		wrapped.OnTask = func(_ context.Context, record rudy.TaskRecord) error { return note(opts.OnTask(ctx, record)) }
	}
	result, err := client.Stream(live, req, wrapped)
	interrupted := errors.Is(err, rudy.Unavailable) || errors.Is(err, rudy.Timeout)
	if failed || !interrupted || result.TaskID == "" || result.Status != rudy.StatusAccepted || live.Err() != nil {
		return complete(live, client, result, err)
	}
	return client.Wait(live, *result.Task)
}

// accept 核對已完成的成果，回傳第一項錯誤，各項驗證結果都保留。
func accept(result rudy.Result, err error, req rudy.Request, policy rudy.ReceiptPolicy) (rudy.Result, error) {
	// 送件時已驗證結構的錯誤仍須排在回條之後，其他錯誤不再核對。
	if result.Status != rudy.StatusCompleted || err != nil && result.Verification.Schema.Status != rudy.VerificationFailedStatus {
		return result, err
	}
	if result.Verification.Schema.Status == rudy.Unverified {
		result, err = rudy.VerifyOutput(result, req.OutputSchema)
	}
	if receipt := result.Verification.Receipt; !acceptable(receipt, policy) {
		return result, &rudy.Error{Kind: rudy.VerificationFailed, SourceCode: receipt.Reason, Reason: "receipt does not satisfy policy"}
	}
	return result, err
}

func acceptable(receipt rudy.CheckResult, policy rudy.ReceiptPolicy) bool {
	switch {
	case policy == rudy.ReceiptDisabled || receipt.Status == rudy.Verified:
		return true
	case policy == rudy.ReceiptRequired:
		return false
	}
	return receipt.Status == rudy.Unverified && (receipt.Reason == rudy.ReasonReceiptMissing || receipt.Reason == rudy.ReasonReceiptPartial)
}
