// OpenTelemetry span 與指標，以記憶體內讀取器核對（A19 的屬性範圍另見 redact_test.go）。
package observe_test

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/observe/otelobserve"
)

const instrumentation = "github.com/kywk/rudy"

type telemetry struct {
	observer rudy.Observer
	spans    *tracetest.SpanRecorder
	traces   *sdktrace.TracerProvider
	reader   *sdkmetric.ManualReader
}

func newTelemetry(t *testing.T) telemetry {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	reader := sdkmetric.NewManualReader()
	observer, err := otelobserve.New(traces, sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return telemetry{observer, spans, traces, reader}
}

func (tel telemetry) span(t *testing.T, o rudy.Observation) sdktrace.ReadOnlySpan {
	t.Helper()
	tel.observer.Observe(t.Context(), o)
	ended := tel.spans.Ended()
	if len(ended) == 0 || len(ended) != len(tel.spans.Started()) {
		t.Fatalf("span 開始 %d 結束 %d", len(tel.spans.Started()), len(ended))
	}
	return ended[len(ended)-1]
}

func attrMap(kvs []attribute.KeyValue) map[string]any {
	m := map[string]any{}
	for _, kv := range kvs {
		m[string(kv.Key)] = kv.Value.AsInterface()
	}
	return m
}

func assertMap(t *testing.T, label string, got, want map[string]any) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Errorf("%s 屬性\n得到 %v\n預期 %v", label, got, want)
	}
}

func TestSpanComplete(t *testing.T) {
	t.Parallel()
	tel := newTelemetry(t)
	before := time.Now()
	span := tel.span(t, complete())
	after := time.Now()
	if span.Name() != "rudy.generate" || span.SpanKind() != trace.SpanKindClient {
		t.Errorf("name=%q kind=%v", span.Name(), span.SpanKind())
	}
	if scope := span.InstrumentationScope().Name; scope != instrumentation {
		t.Errorf("scope = %q", scope)
	}
	if end := span.EndTime(); end.Before(before) || end.After(after) {
		t.Errorf("結束時間 %v 不在觀測當下", end)
	}
	if d := span.EndTime().Sub(span.StartTime()); (d - 1500*time.Millisecond).Abs() > time.Millisecond {
		t.Errorf("span 長度 %v", d)
	}
	if s := span.Status(); s.Code != codes.Error || s.Description != rudy.RateLimited.Error() {
		t.Errorf("status = %+v", s)
	}
	if len(span.Events()) != 0 {
		t.Errorf("不記錄事件：%v", span.Events())
	}
	assertMap(t, "span", attrMap(span.Attributes()), map[string]any{
		"rudy.operation": "generate", "rudy.source.id": "source-1", "rudy.source.kind": "model", "rudy.retries": int64(2),
		"rudy.request.id": "req-1", "rudy.task.id": "task-1", "rudy.status": "unknown",
		"rudy.error.kind": rudy.RateLimited.Error(), "rudy.outcome_unknown": true, "rudy.verification": "unverified",
		"rudy.usage.input_tokens": int64(11), "rudy.usage.input_tokens.source": "reported",
		"rudy.usage.output_tokens": int64(7), "rudy.usage.output_tokens.source": "estimated",
		"rudy.usage.total_tokens": int64(0), "rudy.usage.total_tokens.source": "reported",
		"rudy.usage.cost.amount": "0.000125", "rudy.usage.cost.currency": "USD", "rudy.usage.cost.source": "estimated",
	})
}

func TestSpanMinimalAndStatus(t *testing.T) {
	t.Parallel()
	base := map[string]any{"rudy.operation": "discover", "rudy.source.id": "source-1", "rudy.source.kind": "agent", "rudy.retries": int64(0)}
	tel := newTelemetry(t)
	span := tel.span(t, minimal())
	assertMap(t, "span", attrMap(span.Attributes()), base)
	if span.Status().Code == codes.Error {
		t.Error("成功不應為 Error")
	}
	o := minimal()
	o.Failed = true
	span = tel.span(t, o)
	if s := span.Status(); s.Code != codes.Error || s.Description != "" {
		t.Errorf("無分類的失敗 status = %+v", s)
	}
	if len(span.Events()) != 0 {
		t.Errorf("不記錄事件：%v", span.Events())
	}
}

func TestSpanParent(t *testing.T) {
	t.Parallel()
	tel := newTelemetry(t)
	ctx, parent := tel.traces.Tracer("test").Start(t.Context(), "caller")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, c := range []context.Context{ctx, cancelled} {
		tel.observer.Observe(c, minimal())
	}
	ended := tel.spans.Ended()
	if len(ended) != 2 {
		t.Fatalf("span %d 個", len(ended))
	}
	for _, span := range ended {
		if span.Parent().SpanID() != parent.SpanContext().SpanID() || span.SpanContext().TraceID() != parent.SpanContext().TraceID() {
			t.Error("父層未取自收到的 context")
		}
	}
}

// 不合法的用量視為未知，只剩合法的 total。
func TestOtelInvalidUsage(t *testing.T) {
	t.Parallel()
	for _, bad := range invalidUsages() {
		tel := newTelemetry(t)
		o := complete()
		o.Usage = bad.usage
		got := attrMap(tel.span(t, o).Attributes())
		for key := range got {
			switch key {
			case "rudy.operation", "rudy.source.id", "rudy.source.kind", "rudy.retries", "rudy.request.id", "rudy.task.id",
				"rudy.status", "rudy.error.kind", "rudy.outcome_unknown", "rudy.verification",
				"rudy.usage.total_tokens", "rudy.usage.total_tokens.source":
			default:
				t.Errorf("%s：不應輸出 %s=%v", bad.name, key, got[key])
			}
		}
		if got["rudy.usage.total_tokens"] != int64(9) {
			t.Errorf("%s：缺少合法的總數", bad.name)
		}
		if points := collect(t, tel.reader)["rudy.usage.tokens"]; len(points.points) != 0 {
			t.Errorf("%s：Token 指標 %v", bad.name, points.points)
		}
	}
}

type point struct {
	attrs map[string]any
	value float64
	count uint64
}

type instrument struct {
	unit, kind string
	points     []point
}

func collect(t *testing.T, reader *sdkmetric.ManualReader) map[string]instrument {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	out := map[string]instrument{}
	for _, scope := range data.ScopeMetrics {
		if scope.Scope.Name != instrumentation {
			t.Errorf("meter scope = %q", scope.Scope.Name)
		}
		for _, m := range scope.Metrics {
			in := instrument{unit: m.Unit}
			switch d := m.Data.(type) {
			case metricdata.Histogram[float64]:
				in.kind = "float64 histogram"
				for _, p := range d.DataPoints {
					in.points = append(in.points, point{attrMap(p.Attributes.ToSlice()), p.Sum, p.Count})
				}
			case metricdata.Sum[int64]:
				in.kind = "int64 sum"
				if d.IsMonotonic {
					in.kind = "int64 counter"
				}
				for _, p := range d.DataPoints {
					in.points = append(in.points, point{attrs: attrMap(p.Attributes.ToSlice()), value: float64(p.Value)})
				}
			default:
				in.kind = "其他"
			}
			out[m.Name] = in
		}
	}
	return out
}

func (in instrument) find(t *testing.T, label string, want map[string]any) point {
	t.Helper()
	for _, p := range in.points {
		if maps.Equal(p.attrs, want) {
			return p
		}
	}
	var got []map[string]any
	for _, p := range in.points {
		got = append(got, p.attrs)
	}
	t.Errorf("%s 沒有屬性為 %v 的資料點，實際 %v", label, want, got)
	return point{}
}

func common() map[string]any {
	return map[string]any{"rudy.operation": "generate", "rudy.source.id": "source-1", "rudy.source.kind": "model"}
}

func with(base map[string]any, extra ...any) map[string]any {
	m := maps.Clone(base)
	for i := 0; i < len(extra); i += 2 {
		m[extra[i].(string)] = extra[i+1]
	}
	return m
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	tel := newTelemetry(t)
	tel.observer.Observe(t.Context(), complete())
	tel.observer.Observe(t.Context(), complete())
	got := collect(t, tel.reader)
	if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, []string{"rudy.operation.duration", "rudy.operation.retries", "rudy.usage.tokens"}) {
		t.Fatalf("儀器 %v", names)
	}
	for name, want := range map[string][2]string{
		"rudy.operation.duration": {"s", "float64 histogram"},
		"rudy.operation.retries":  {"{retry}", "int64 counter"},
		"rudy.usage.tokens":       {"{token}", "int64 counter"},
	} {
		if in := got[name]; in.unit != want[0] || in.kind != want[1] {
			t.Errorf("%s 單位 %q 型別 %q", name, in.unit, in.kind)
		}
	}
	duration := got["rudy.operation.duration"]
	p := duration.find(t, "duration", with(common(), "rudy.status", "unknown", "rudy.error.kind", rudy.RateLimited.Error(),
		"rudy.outcome_unknown", true, "rudy.verification", "unverified", "rudy.failed", true))
	if p.count != 2 || p.value != 3 || len(duration.points) != 1 {
		t.Errorf("duration count=%d sum=%v 資料點 %d", p.count, p.value, len(duration.points))
	}
	retries := got["rudy.operation.retries"]
	if p := retries.find(t, "retries", common()); p.value != 4 || len(retries.points) != 1 {
		t.Errorf("retries = %v", retries.points)
	}
	tokens := got["rudy.usage.tokens"]
	input := tokens.find(t, "tokens", with(common(), "rudy.token.type", "input", "rudy.usage.source", "reported"))
	output := tokens.find(t, "tokens", with(common(), "rudy.token.type", "output", "rudy.usage.source", "estimated"))
	if input.value != 22 || output.value != 14 || len(tokens.points) != 2 {
		t.Errorf("tokens = %v", tokens.points)
	}
}

// 成功、無重試、用量未知：只有耗時，且屬性只有必要的。
func TestMetricsMinimal(t *testing.T) {
	t.Parallel()
	tel := newTelemetry(t)
	tel.observer.Observe(t.Context(), minimal())
	got := collect(t, tel.reader)
	want := map[string]any{"rudy.operation": "discover", "rudy.source.id": "source-1", "rudy.source.kind": "agent", "rudy.failed": false}
	if p := got["rudy.operation.duration"].find(t, "duration", want); p.count != 1 || (p.value-0.025) > 1e-9 || (0.025-p.value) > 1e-9 {
		t.Errorf("duration %+v", p)
	}
	for _, name := range []string{"rudy.operation.retries", "rudy.usage.tokens"} {
		if len(got[name].points) != 0 {
			t.Errorf("%s 不應有資料點：%v", name, got[name].points)
		}
	}
}

// Token 指標只計直連模型。
func TestTokenMetricsOnlyForModels(t *testing.T) {
	t.Parallel()
	for _, kind := range []rudy.SourceKind{rudy.SourceAgent, rudy.SourceCorgi} {
		tel := newTelemetry(t)
		o := complete()
		o.Kind = kind
		span := tel.span(t, o)
		if attrMap(span.Attributes())["rudy.usage.input_tokens"] != int64(11) {
			t.Errorf("%s：span 仍應帶用量", kind)
		}
		if points := collect(t, tel.reader)["rudy.usage.tokens"].points; len(points) != 0 {
			t.Errorf("%s：%v", kind, points)
		}
	}
}

func TestNilProviders(t *testing.T) {
	t.Parallel()
	spans := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	reader := sdkmetric.NewManualReader()
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	for name, build := range map[string]func() (rudy.Observer, error){
		"只有追蹤": func() (rudy.Observer, error) { return otelobserve.New(traces, nil) },
		"只有指標": func() (rudy.Observer, error) { return otelobserve.New(nil, meters) },
		"皆無":   func() (rudy.Observer, error) { return otelobserve.New(nil, nil) },
	} {
		observer, err := build()
		if err != nil || observer == nil {
			t.Fatalf("%s：%v %v", name, observer, err)
		}
		observer.Observe(t.Context(), complete())
	}
	if n := len(spans.Ended()); n != 1 {
		t.Errorf("span %d 個", n)
	}
	if p := collect(t, reader)["rudy.operation.duration"].points; len(p) != 1 || p[0].count != 1 {
		t.Errorf("duration %v", p)
	}
}

// 不使用 t.Parallel：會設定全域提供者。
func TestGlobalProvidersAreNotUsed(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	reader := sdkmetric.NewManualReader()
	defer func() {
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetMeterProvider(metricnoop.NewMeterProvider())
	}()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	observer, err := otelobserve.New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	observer.Observe(context.Background(), complete())
	if len(spans.Started()) != 0 || len(collect(t, reader)) != 0 {
		t.Error("採用了全域提供者")
	}
}

// 實際操作接上 OpenTelemetry：重試、用量與父層。
func TestOtelFromOperation(t *testing.T) {
	t.Parallel()
	tel := newTelemetry(t)
	f := newModelFake(t)
	source := f.source(rudy.ChatCompletions, tel.observer)
	ctx, parent := tel.traces.Tracer("test").Start(testContext(t), "caller")
	if _, err := newModel(source).Generate(ctx, modelRequest()); err != nil {
		t.Fatal(err)
	}
	ended := tel.spans.Ended()
	if len(ended) != 1 || ended[0].Name() != "rudy.generate" || ended[0].Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("span %d 個", len(ended))
	}
	tokens := collect(t, tel.reader)["rudy.usage.tokens"]
	if len(tokens.points) != 2 || tokens.points[0].value+tokens.points[1].value != 18 {
		t.Errorf("tokens = %v", tokens.points)
	}
}
