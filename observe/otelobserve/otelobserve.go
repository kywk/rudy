// Package otelobserve 將觀測轉為 OpenTelemetry 追蹤與指標。
// 只使用 OpenTelemetry 介面，提供者與匯出器由消費端設定。
package otelobserve

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/telemetry"
)

const scope = "github.com/kywk/rudy"

type observer struct {
	tracer trace.Tracer // nil 表示停用追蹤。
	meters *meters      // nil 表示停用指標。
}

type meters struct {
	duration metric.Float64Histogram
	retries  metric.Int64Counter
	tokens   metric.Int64Counter
}

// New 建立觀測器。提供者為 nil 時停用該項，不採用全域提供者。
func New(traces trace.TracerProvider, metrics metric.MeterProvider) (rudy.Observer, error) {
	var o observer
	if traces != nil {
		o.tracer = traces.Tracer(scope)
	}
	if metrics != nil {
		m := metrics.Meter(scope)
		duration, err1 := m.Float64Histogram("rudy.operation.duration", metric.WithUnit("s"),
			// OpenTelemetry 的預設分桶以毫秒設計，不適合以秒計時的推論與任務。
			metric.WithExplicitBucketBoundaries(0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1800))
		retries, err2 := m.Int64Counter("rudy.operation.retries", metric.WithUnit("{retry}"))
		tokens, err3 := m.Int64Counter("rudy.usage.tokens", metric.WithUnit("{token}"))
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, err
		}
		o.meters = &meters{duration, retries, tokens}
	}
	return o, nil
}

func (o observer) Observe(ctx context.Context, seen rudy.Observation) {
	seen.Usage = telemetry.Usage(seen.Usage)
	if o.tracer != nil {
		ctx = o.span(ctx, seen)
	}
	if o.meters != nil {
		o.meters.record(ctx, seen)
	}
}

// span 補記已結束的操作，回傳含該 span 的 context，供指標關聯。
func (o observer) span(ctx context.Context, seen rudy.Observation) context.Context {
	attrs := append(source(seen), attribute.Int("rudy.retries", seen.Retries))
	attrs = text(attrs, "rudy.request.id", seen.RequestID)
	attrs = text(attrs, "rudy.task.id", seen.TaskID)
	attrs = append(attrs, outcome(seen)...)
	attrs = append(attrs, usage(seen.Usage)...)

	end := time.Now()
	ctx, span := o.tracer.Start(ctx, "rudy."+seen.Operation, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithTimestamp(end.Add(-seen.Duration)), trace.WithAttributes(attrs...))
	if seen.Failed {
		span.SetStatus(codes.Error, kindName(seen.ErrorKind))
	}
	span.End(trace.WithTimestamp(end))
	return ctx
}

func (m *meters) record(ctx context.Context, seen rudy.Observation) {
	common := metric.WithAttributes(source(seen)...)
	m.duration.Record(ctx, seen.Duration.Seconds(), common,
		metric.WithAttributes(append(outcome(seen), attribute.Bool("rudy.failed", seen.Failed))...))
	if seen.Retries > 0 {
		m.retries.Add(ctx, int64(seen.Retries), common)
	}
	// 同一 Agent 任務可能多次查件而重複回報用量，只有模型用量可直接累計。
	if seen.Kind != rudy.SourceModel {
		return
	}
	tokens := func(kind string, n rudy.Measurement[int64]) {
		if n.Value != nil {
			m.tokens.Add(ctx, *n.Value, common, metric.WithAttributes(
				attribute.String("rudy.token.type", kind), attribute.String("rudy.usage.source", string(n.Source))))
		}
	}
	tokens("input", seen.Usage.InputTokens)
	tokens("output", seen.Usage.OutputTokens)
}

// source 是追蹤與指標共同的屬性，不含請求或任務識別碼，避免指標序列無限增加。
func source(seen rudy.Observation) []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String("rudy.operation", seen.Operation),
		attribute.String("rudy.source.id", seen.SourceID), attribute.String("rudy.source.kind", string(seen.Kind))}
}

func outcome(seen rudy.Observation) []attribute.KeyValue {
	attrs := text(nil, "rudy.status", string(seen.Status))
	attrs = text(attrs, "rudy.error.kind", kindName(seen.ErrorKind))
	if seen.OutcomeUnknown {
		attrs = append(attrs, attribute.Bool("rudy.outcome_unknown", true))
	}
	return text(attrs, "rudy.verification", string(seen.Verification))
}

func usage(u rudy.Usage) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	tokens := func(key string, m rudy.Measurement[int64]) {
		if m.Value != nil {
			attrs = append(attrs, attribute.Int64(key, *m.Value), attribute.String(key+".source", string(m.Source)))
		}
	}
	tokens("rudy.usage.input_tokens", u.InputTokens)
	tokens("rudy.usage.output_tokens", u.OutputTokens)
	tokens("rudy.usage.total_tokens", u.TotalTokens)
	if cost := u.Cost.Value; cost != nil {
		attrs = append(attrs, attribute.String("rudy.usage.cost.amount", cost.Amount),
			attribute.String("rudy.usage.cost.currency", cost.Currency), attribute.String("rudy.usage.cost.source", string(u.Cost.Source)))
	}
	return attrs
}

func text(attrs []attribute.KeyValue, key, value string) []attribute.KeyValue {
	if value == "" {
		return attrs
	}
	return append(attrs, attribute.String(key, value))
}

func kindName(kind rudy.ErrorKind) string {
	if kind == 0 {
		return ""
	}
	return kind.Error()
}
