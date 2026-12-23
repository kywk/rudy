// Package otelobserve 將觀測轉為 OpenTelemetry 追蹤與指標。
// 只使用 OpenTelemetry 介面，提供者與匯出器由消費端設定。
package otelobserve

import (
	"errors"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/kywk/rudy"
)

// New 建立觀測器。提供者為 nil 時停用該項，不採用全域提供者。
func New(traces trace.TracerProvider, metrics metric.MeterProvider) (rudy.Observer, error) {
	return nil, errors.New("otelobserve: not implemented")
}
