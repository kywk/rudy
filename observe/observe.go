// Package observe 提供選用的觀測器，寫入消費端指定的 slog。
// OpenTelemetry 見 otelobserve。未設定觀測器時不需要監控平台。
package observe

import (
	"context"
	"log/slog"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/telemetry"
)

// Slog 將每筆觀測寫成一則日誌。失敗的操作為 Warn，其餘為 Info。
// logger 為 nil 時使用 slog.Default。
func Slog(logger *slog.Logger) rudy.Observer { return logObserver{logger} }

type logObserver struct{ logger *slog.Logger }

func (l logObserver) Observe(ctx context.Context, o rudy.Observation) {
	logger, level := l.logger, slog.LevelInfo
	if logger == nil {
		logger = slog.Default()
	}
	if o.Failed {
		level = slog.LevelWarn
	}
	attrs := []slog.Attr{
		slog.String("operation", o.Operation),
		slog.String("source_id", o.SourceID),
		slog.String("source_kind", string(o.Kind)),
		slog.Duration("duration", o.Duration),
		slog.Bool("failed", o.Failed),
		slog.Int("retries", o.Retries),
	}
	text := func(key, value string) {
		if value != "" {
			attrs = append(attrs, slog.String(key, value))
		}
	}
	text("request_id", o.RequestID)
	text("task_id", o.TaskID)
	text("status", string(o.Status))
	if o.ErrorKind != 0 {
		text("error_kind", o.ErrorKind.Error())
	}
	if o.OutcomeUnknown {
		attrs = append(attrs, slog.Bool("outcome_unknown", true))
	}
	text("verification", string(o.Verification))
	if usage := usageAttrs(telemetry.Usage(o.Usage)); len(usage) != 0 {
		attrs = append(attrs, slog.GroupAttrs("usage", usage...))
	}
	logger.LogAttrs(ctx, level, "rudy operation", attrs...)
}

func usageAttrs(u rudy.Usage) []slog.Attr {
	var attrs []slog.Attr
	tokens := func(key string, m rudy.Measurement[int64]) {
		if m.Value != nil {
			attrs = append(attrs, slog.Int64(key, *m.Value), slog.String(key+"_source", string(m.Source)))
		}
	}
	tokens("input_tokens", u.InputTokens)
	tokens("output_tokens", u.OutputTokens)
	tokens("total_tokens", u.TotalTokens)
	if cost := u.Cost.Value; cost != nil {
		attrs = append(attrs, slog.String("cost_amount", cost.Amount), slog.String("cost_currency", cost.Currency),
			slog.String("cost_source", string(u.Cost.Source)))
	}
	return attrs
}

// Multi 依序通知多個觀測器，略過 nil。
func Multi(observers ...rudy.Observer) rudy.Observer {
	var m multi
	for _, o := range observers {
		if o != nil {
			m = append(m, o)
		}
	}
	return m
}

type multi []rudy.Observer

func (m multi) Observe(ctx context.Context, o rudy.Observation) {
	for _, observer := range m {
		observer.Observe(ctx, o)
	}
}
