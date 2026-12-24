// Package telemetry 組裝公開操作的觀測。只取用識別碼、狀態、分類與用量，
// 不接觸請求內容、輸出或錯誤訊息。
package telemetry

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
)

// Operation 是進行中的一次公開操作。內部步驟須使用 Context，重試才會計入。
type Operation struct {
	Context context.Context

	caller   context.Context
	observer rudy.Observer
	seen     rudy.Observation
	start    time.Time
	retries  *int
}

type nestedKey struct{}

// Nest 回傳供下一層公開操作使用的 context。該操作不另外觀測，重試計入 op。
// 只可交給 Rudy 自己的操作，不可交給回呼。
func (op *Operation) Nest() context.Context {
	return context.WithValue(op.Context, nestedKey{}, op.retries)
}

// Start 在公開方法的開頭呼叫。沒有觀測器時仍另立計數，避免計入外層的操作。
func Start(ctx context.Context, source rudy.Source, name string) *Operation {
	if retries, _ := ctx.Value(nestedKey{}).(*int); retries != nil {
		// 標示只對這一層有效，憑證解析器等由內部呼叫的程式仍可各自觀測。
		return &Operation{Context: context.WithValue(ctx, nestedKey{}, (*int)(nil)), caller: ctx, retries: retries}
	}
	op := &Operation{caller: ctx, observer: source.Runtime.Observer, start: time.Now(),
		seen: rudy.Observation{SourceID: source.ID, Kind: source.Kind, Operation: name}}
	op.Context, op.retries = retry.Track(ctx)
	return op
}

// End 在回傳前呼叫，不可用 defer，否則回呼 panic 時也會觀測。
// 不涉及推論或任務的操作傳入空白結果。
func (op *Operation) End(requestID string, result rudy.Result, err error) {
	if op.observer == nil {
		return
	}
	o := op.seen
	o.RequestID, o.TaskID = requestID, result.TaskID
	o.Duration = time.Since(op.start)
	o.Status, o.Verification = result.Status, result.Verification.Status
	o.Failed, o.ErrorKind, o.OutcomeUnknown = err != nil, classify(err), errors.Is(err, rudy.UnknownOutcome)
	o.Retries = *op.retries
	o.Usage = Usage(result.Usage)
	op.observer.Observe(context.WithoutCancel(op.caller), o)
}

// classify 取主要分類。合併的錯誤可能先遇到 UnknownOutcome，須再找其他分類。
func classify(err error) rudy.ErrorKind {
	var detail *rudy.Error
	if errors.As(err, &detail) && detail.Kind != 0 && detail.Kind != rudy.UnknownOutcome {
		return detail.Kind
	}
	for kind := rudy.InvalidConfig; kind <= rudy.UnknownOutcome; kind++ {
		if errors.Is(err, kind) {
			return kind
		}
	}
	return 0
}

var (
	decimal  = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
	currency = regexp.MustCompile(`^[A-Z]{3}$`)
)

// Usage 將不可採用的項目改為未知。回傳複本，觀測器無法改動操作結果。
func Usage(u rudy.Usage) rudy.Usage {
	count := func(n int64) bool { return n >= 0 }
	return rudy.Usage{
		InputTokens:  known(u.InputTokens, count),
		OutputTokens: known(u.OutputTokens, count),
		TotalTokens:  known(u.TotalTokens, count),
		Cost: known(u.Cost, func(m rudy.Money) bool {
			return decimal.MatchString(m.Amount) && currency.MatchString(m.Currency)
		}),
	}
}

func known[T any](m rudy.Measurement[T], valid func(T) bool) rudy.Measurement[T] {
	if m.Value == nil || m.Source != rudy.Reported && m.Source != rudy.Estimated || !valid(*m.Value) {
		return rudy.Measurement[T]{Source: rudy.Unknown}
	}
	value := *m.Value
	return rudy.Measurement[T]{Value: &value, Source: m.Source}
}
