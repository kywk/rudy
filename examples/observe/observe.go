// Package observe 示範同時以 slog 與 OpenTelemetry 觀測 Rudy，以及如何停用。
// 日誌、追蹤與指標的提供者由消費端建立，匯出器與關閉程序也由消費端管理。
package observe

import (
	"log/slog"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/observe"
	"github.com/kywk/rudy/observe/otelobserve"
)

// Enable 回傳加上觀測器的來源設定，須在 model.New 或 agent.New 之前呼叫。
// traces 或 metrics 為 nil 時只停用該項，日誌仍會寫入。
func Enable(source rudy.Source, logger *slog.Logger, traces trace.TracerProvider, metrics metric.MeterProvider) (rudy.Source, error) {
	otel, err := otelobserve.New(traces, metrics)
	if err != nil {
		return source, err
	}
	source.Runtime.Observer = observe.Multi(observe.Slog(logger), otel)
	return source, nil
}

// Disable 停用全部觀測。未設定 Observer 時本來就是停用，不需要呼叫。
// 只引用 rudy、model 或 agent 的程式不會連結 OpenTelemetry。
func Disable(source rudy.Source) rudy.Source {
	source.Runtime.Observer = nil
	return source
}
