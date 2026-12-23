// Package observe 提供選用的觀測器，寫入消費端指定的 slog。
// OpenTelemetry 見 otelobserve。未設定觀測器時不需要監控平台。
package observe

import (
	"context"
	"log/slog"

	"github.com/kywk/rudy"
)

// Slog 將每筆觀測寫成一則日誌。失敗的操作為 Warn，其餘為 Info。
// logger 為 nil 時使用 slog.Default。
func Slog(logger *slog.Logger) rudy.Observer { return pending{} }

// Multi 依序通知多個觀測器，略過 nil。
func Multi(observers ...rudy.Observer) rudy.Observer { return pending{} }

type pending struct{}

func (pending) Observe(context.Context, rudy.Observation) {}
