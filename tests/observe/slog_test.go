// slog 觀測器與 Multi。
package observe_test

import (
	"context"
	"log"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/observe"
)

type logLine struct {
	level slog.Level
	msg   string
	attrs map[string]slog.Value // 群組以句點串接。
	value any
}

type logSink struct {
	mu    sync.Mutex
	lines []logLine
}

type logHandler struct {
	sink   *logSink
	prefix string
	attrs  []slog.Attr
}

func (h logHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h logHandler) WithAttrs(a []slog.Attr) slog.Handler {
	for _, attr := range a {
		h.attrs = append(slices.Clip(h.attrs), slog.Attr{Key: h.prefix + attr.Key, Value: attr.Value})
	}
	return h
}

func (h logHandler) WithGroup(name string) slog.Handler {
	h.prefix += name + "."
	return h
}

func flatten(into map[string]slog.Value, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, child := range v.Group() {
			flatten(into, prefix, child)
		}
		return // 空群組依 slog 慣例忽略。
	}
	if a.Key != "" {
		if _, dup := into[prefix+a.Key]; dup {
			into["重複:"+prefix+a.Key] = v
		}
		into[prefix+a.Key] = v
	}
}

func (h logHandler) Handle(ctx context.Context, r slog.Record) error {
	line := logLine{level: r.Level, msg: r.Message, attrs: map[string]slog.Value{}, value: ctx.Value(ctxKey{})}
	for _, a := range h.attrs {
		flatten(line.attrs, "", a)
	}
	r.Attrs(func(a slog.Attr) bool { flatten(line.attrs, h.prefix, a); return true })
	h.sink.mu.Lock()
	defer h.sink.mu.Unlock()
	h.sink.lines = append(h.sink.lines, line)
	return nil
}

func logOne(t *testing.T, o rudy.Observation) logLine {
	t.Helper()
	sink := &logSink{}
	observe.Slog(slog.New(logHandler{sink: sink})).Observe(context.WithValue(t.Context(), ctxKey{}, "caller-value"), o)
	if len(sink.lines) != 1 {
		t.Fatalf("日誌 %d 則", len(sink.lines))
	}
	line := sink.lines[0]
	if line.msg != "rudy operation" || line.value != "caller-value" {
		t.Errorf("msg=%q context=%v", line.msg, line.value)
	}
	return line
}

func tokenValue(v int64) rudy.Measurement[int64] {
	return rudy.Measurement[int64]{Value: &v, Source: rudy.Reported}
}

func costValue(amount, currency string, source rudy.Provenance) rudy.Measurement[rudy.Money] {
	return rudy.Measurement[rudy.Money]{Value: &rudy.Money{Amount: amount, Currency: currency}, Source: source}
}

func unknownUsage() rudy.Usage {
	return rudy.Usage{
		InputTokens: rudy.Measurement[int64]{Source: rudy.Unknown}, OutputTokens: rudy.Measurement[int64]{Source: rudy.Unknown},
		TotalTokens: rudy.Measurement[int64]{Source: rudy.Unknown}, Cost: rudy.Measurement[rudy.Money]{Source: rudy.Unknown},
	}
}

func minimal() rudy.Observation {
	return rudy.Observation{Operation: "discover", SourceID: "source-1", Kind: rudy.SourceAgent, Duration: 25 * time.Millisecond, Usage: unknownUsage()}
}

func complete() rudy.Observation {
	return rudy.Observation{
		RequestID: "req-1", TaskID: "task-1", SourceID: "source-1", Kind: rudy.SourceModel, Operation: "generate",
		Duration: 1500 * time.Millisecond, Status: rudy.StatusUnknown, Failed: true, ErrorKind: rudy.RateLimited,
		OutcomeUnknown: true, Verification: rudy.Unverified, Retries: 2,
		Usage: rudy.Usage{
			InputTokens:  tokenValue(11),
			OutputTokens: rudy.Measurement[int64]{Value: new(int64(7)), Source: rudy.Estimated},
			TotalTokens:  tokenValue(0), Cost: costValue("0.000125", "USD", rudy.Estimated),
		},
	}
}

func assertAttrs(t *testing.T, got map[string]slog.Value, want map[string]any) {
	t.Helper()
	if g, w := slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)); !slices.Equal(g, w) {
		t.Errorf("屬性名稱\n得到 %v\n預期 %v", g, w)
	}
	for key, w := range want {
		v, ok := got[key]
		if !ok {
			continue
		}
		var g any
		switch w.(type) {
		case string:
			g = v.String()
		case bool:
			g = v.Any()
		case int64:
			if v.Kind() == slog.KindUint64 {
				g = int64(v.Uint64())
			} else {
				g = v.Any()
			}
		default:
			g = v.Any()
		}
		if g != w {
			t.Errorf("%s = %#v（%v），預期 %#v", key, g, v.Kind(), w)
		}
	}
}

func TestSlogComplete(t *testing.T) {
	t.Parallel()
	line := logOne(t, complete())
	if line.level != slog.LevelWarn {
		t.Errorf("level = %v", line.level)
	}
	assertAttrs(t, line.attrs, map[string]any{
		"operation": "generate", "source_id": "source-1", "source_kind": "model", "duration": 1500 * time.Millisecond,
		"failed": true, "retries": int64(2), "request_id": "req-1", "task_id": "task-1", "status": "unknown",
		"error_kind": rudy.RateLimited.Error(), "outcome_unknown": true, "verification": "unverified",
		"usage.input_tokens": int64(11), "usage.input_tokens_source": "reported",
		"usage.output_tokens": int64(7), "usage.output_tokens_source": "estimated",
		"usage.total_tokens": int64(0), "usage.total_tokens_source": "reported",
		"usage.cost_amount": "0.000125", "usage.cost_currency": "USD", "usage.cost_source": "estimated",
	})
}

func TestSlogMinimal(t *testing.T) {
	t.Parallel()
	base := map[string]any{"operation": "discover", "source_id": "source-1", "source_kind": "agent", "duration": 25 * time.Millisecond, "failed": false, "retries": int64(0)}
	for name, usage := range map[string]rudy.Usage{"unknown": unknownUsage(), "零值": {}} {
		o := minimal()
		o.Usage = usage
		line := logOne(t, o)
		if line.level != slog.LevelInfo {
			t.Errorf("%s：level = %v", name, line.level)
		}
		assertAttrs(t, line.attrs, base)
	}
	// 失敗但沒有分類。
	o := minimal()
	o.Failed = true
	line := logOne(t, o)
	if line.level != slog.LevelWarn {
		t.Errorf("level = %v", line.level)
	}
	base["failed"] = true
	assertAttrs(t, line.attrs, base)
}

type badUsage struct {
	name  string
	usage rudy.Usage
}

// invalidUsages 每一例只有 TotalTokens=9 合法，其餘欄位都應視為未知。
func invalidUsages() []badUsage {
	var out []badUsage
	add := func(name string, edit func(u *rudy.Usage)) {
		u := unknownUsage()
		u.TotalTokens = tokenValue(9)
		edit(&u)
		out = append(out, badUsage{name, u})
	}
	for _, source := range []rudy.Provenance{"", rudy.Unknown, "bogus", "Reported"} {
		add("Token 來源 "+string(source), func(u *rudy.Usage) {
			u.InputTokens = rudy.Measurement[int64]{Value: new(int64(3)), Source: source}
			u.OutputTokens = rudy.Measurement[int64]{Value: new(int64(4)), Source: source}
		})
		add("成本來源 "+string(source), func(u *rudy.Usage) { u.Cost = costValue("1", "USD", source) })
	}
	add("沒有值", func(u *rudy.Usage) {
		u.InputTokens = rudy.Measurement[int64]{Source: rudy.Reported}
		u.OutputTokens = rudy.Measurement[int64]{Source: rudy.Estimated}
		u.Cost = rudy.Measurement[rudy.Money]{Source: rudy.Reported}
	})
	add("負的 Token", func(u *rudy.Usage) { u.InputTokens, u.OutputTokens = tokenValue(-1), tokenValue(-9) })
	for _, amount := range []string{"", "abc", "NaN", "Inf", "0x1F", "1/2", "1,000", "1.2.3", " 1", "1 USD"} {
		add("金額 "+amount, func(u *rudy.Usage) { u.Cost = costValue(amount, "USD", rudy.Reported) })
	}
	for _, currency := range []string{"", "usd", "US", "USDX", "U1D", "Usd", "ＵＳＤ", "US "} {
		add("幣別 "+currency, func(u *rudy.Usage) { u.Cost = costValue("1.5", currency, rudy.Reported) })
	}
	return out
}

func TestSlogInvalidUsage(t *testing.T) {
	t.Parallel()
	for _, bad := range invalidUsages() {
		o := minimal()
		o.Usage = bad.usage
		attrs := logOne(t, o).attrs
		var got []string
		for key := range attrs {
			if strings.HasPrefix(key, "usage") {
				got = append(got, key)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, []string{"usage.total_tokens", "usage.total_tokens_source"}) {
			t.Errorf("%s：%v", bad.name, got)
		}
	}
}

// 不同幣別與合法的十進位金額各自照原樣輸出，不換算。
func TestSlogCurrencies(t *testing.T) {
	t.Parallel()
	for _, money := range []rudy.Money{
		{Amount: "0", Currency: "USD"}, {Amount: "12.50", Currency: "TWD"}, {Amount: "1200", Currency: "JPY"},
		{Amount: "123456789012345678.000000001", Currency: "EUR"},
	} {
		o := minimal()
		o.Usage.Cost = costValue(money.Amount, money.Currency, rudy.Reported)
		attrs := logOne(t, o).attrs
		if attrs["usage.cost_amount"].String() != money.Amount || attrs["usage.cost_currency"].String() != money.Currency {
			t.Errorf("%+v → %v", money, attrs)
		}
	}
}

func TestSlogDoesNotChangeObservation(t *testing.T) {
	t.Parallel()
	o := minimal()
	o.Usage.InputTokens = tokenValue(-1)
	o.Usage.Cost = costValue("abc", "usd", rudy.Reported)
	before := usageString(o.Usage)
	logOne(t, o)
	if after := usageString(o.Usage); after != before {
		t.Errorf("觀測器改寫了呼叫端的值：%s", after)
	}
}

// 不使用 t.Parallel：會替換全域預設 logger。
func TestSlogNilUsesDefault(t *testing.T) {
	previous, output, flags := slog.Default(), log.Writer(), log.Flags()
	defer func() {
		slog.SetDefault(previous)
		log.SetOutput(output)
		log.SetFlags(flags)
	}()
	observer := observe.Slog(nil)
	sink := &logSink{}
	slog.SetDefault(slog.New(logHandler{sink: sink}))
	observer.Observe(context.Background(), minimal())
	if len(sink.lines) != 1 {
		t.Errorf("日誌 %d 則", len(sink.lines))
	}
}

func TestSlogFromOperation(t *testing.T) {
	t.Parallel()
	sink := &logSink{}
	f := newModelFake(t)
	source := f.source(rudy.Responses, observe.Slog(slog.New(logHandler{sink: sink})))
	ctx := context.WithValue(testContext(t), ctxKey{}, "caller-value")
	if _, err := newModel(source).Generate(ctx, modelRequest()); err != nil {
		t.Fatal(err)
	}
	if len(sink.lines) != 1 || sink.lines[0].value != "caller-value" || sink.lines[0].level != slog.LevelInfo {
		t.Fatalf("%+v", sink.lines)
	}
	a := sink.lines[0].attrs
	if a["operation"].String() != "generate" || a["usage.total_tokens"].String() != "18" || a["status"].String() != "completed" {
		t.Errorf("%v", a)
	}
}

func TestMulti(t *testing.T) {
	t.Parallel()
	var order []string
	var values []any
	mark := func(name string) rudy.Observer {
		return observerFunc(func(ctx context.Context, o rudy.Observation) {
			order = append(order, name+":"+o.Operation)
			values = append(values, ctx.Value(ctxKey{}))
		})
	}
	ctx := context.WithValue(t.Context(), ctxKey{}, 7)
	observe.Multi(nil, mark("a"), nil, observe.Multi(mark("b"), mark("c")), mark("d"), nil).Observe(ctx, minimal())
	if want := []string{"a:discover", "b:discover", "c:discover", "d:discover"}; !slices.Equal(order, want) {
		t.Errorf("%v", order)
	}
	if !slices.Equal(values, []any{7, 7, 7, 7}) {
		t.Errorf("%v", values)
	}
	for _, empty := range []rudy.Observer{observe.Multi(), observe.Multi(nil), observe.Multi(nil, nil)} {
		if empty == nil {
			t.Fatal("回傳 nil")
		}
		empty.Observe(ctx, minimal())
	}
}

func TestMultiCopiesList(t *testing.T) {
	t.Parallel()
	var a, b capture
	list := []rudy.Observer{&a}
	multi := observe.Multi(list...)
	list[0] = &b // 呼叫端事後改動切片，不影響已建立的觀測器。
	multi.Observe(t.Context(), minimal())
	if len(a.all()) != 1 || len(b.all()) != 0 {
		t.Errorf("a=%d b=%d", len(a.all()), len(b.all()))
	}
}
