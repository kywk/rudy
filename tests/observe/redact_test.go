// A19：植入的辨識字不得出現在觀測、日誌、span、指標與 Rudy 錯誤訊息。
package observe_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
	"github.com/kywk/rudy/observe"
)

type sinks struct {
	observer rudy.Observer
	seen     *capture
	text     *bytes.Buffer
	json     *bytes.Buffer
	tel      telemetry
}

func newSinks(t *testing.T) sinks {
	t.Helper()
	s := sinks{seen: &capture{}, text: &bytes.Buffer{}, json: &bytes.Buffer{}, tel: newTelemetry(t)}
	options := &slog.HandlerOptions{Level: slog.LevelDebug, AddSource: false}
	s.observer = observe.Multi(s.seen,
		observe.Slog(slog.New(slog.NewTextHandler(s.text, options))),
		observe.Slog(slog.New(slog.NewJSONHandler(s.json, options))),
		s.tel.observer)
	return s
}

// dump 把四種輸出攤成文字。
func (s sinks) dump(t *testing.T) map[string]string {
	t.Helper()
	var observations, spans strings.Builder
	for _, entry := range s.seen.all() {
		observations.Write(marshal(entry.o))
		fmt.Fprintf(&observations, "%+v\n", entry.o)
	}
	for _, span := range s.tel.spans.Ended() {
		fmt.Fprintf(&spans, "%s %q %+v\n", span.Name(), span.Status().Description, attrMap(span.Attributes()))
		for _, event := range span.Events() {
			fmt.Fprintf(&spans, "%s %+v\n", event.Name, attrMap(event.Attributes))
		}
		for _, link := range span.Links() {
			fmt.Fprintf(&spans, "%+v\n", attrMap(link.Attributes))
		}
		state := span.SpanContext().TraceState()
		spans.WriteString(state.String())
	}
	var data metricdata.ResourceMetrics
	if err := s.tel.reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	var metrics strings.Builder
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			fmt.Fprintf(&metrics, "%s %s %s", m.Name, m.Description, m.Unit)
		}
	}
	for name, in := range collect(t, s.tel.reader) {
		for _, p := range in.points {
			fmt.Fprintf(&metrics, "%s %+v\n", name, p.attrs)
		}
	}
	return map[string]string{
		"觀測": observations.String(), "span": spans.String(), "指標": metrics.String(),
		"文字日誌": s.text.String(), "JSON 日誌": s.json.String(),
	}
}

func assertClean(t *testing.T, s sinks, source rudy.Source) {
	t.Helper()
	host := strings.TrimPrefix(strings.SplitN(source.Endpoint, "/"+secretPath, 2)[0], "http://")
	needles := []string{secretPrefix, strings.ToUpper(secretPrefix), host, base64.StdEncoding.EncodeToString([]byte(secretAttachment))}
	for name, text := range s.dump(t) {
		if text == "" {
			t.Errorf("%s 沒有任何輸出", name)
		}
		for _, needle := range needles {
			if strings.Contains(text, needle) {
				t.Errorf("%s 帶出 %q：%s", name, needle, text)
			}
		}
	}
}

// assertRudyMessages 走訪錯誤鏈，Rudy 自己的錯誤訊息不得帶出內容。
func assertRudyMessages(t *testing.T, err error) {
	t.Helper()
	var walk func(error)
	walk = func(err error) {
		if err == nil {
			return
		}
		if d, ok := err.(*rudy.Error); ok && strings.Contains(d.Error()+d.Reason, secretPrefix) {
			t.Errorf("Rudy 錯誤帶出內容：%q %q", d.Error(), d.Reason)
		}
		switch w := err.(type) {
		case interface{ Unwrap() error }:
			walk(w.Unwrap())
		case interface{ Unwrap() []error }:
			for _, child := range w.Unwrap() {
				walk(child)
			}
		}
	}
	walk(err)
}

func TestRedactionSuccess(t *testing.T) {
	t.Parallel()
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		s := newSinks(t)
		var source rudy.Source
		if c.protocol != "" {
			f := newModelFake(t)
			f.tool = true
			source = f.source(c.protocol, s.observer)
		} else {
			source = newAgentFake(t).source(s.observer)
		}
		res, err := c.run(testContext(t), source)
		if err != nil {
			t.Fatal(err)
		}
		// 確認植入的內容確實走過這次操作。
		if c.usage != "" && !strings.Contains(res.dump, secretArgs) {
			t.Error("結果未包含工具參數")
		}
		assertClean(t, s, source)
	})
}

// 來源錯誤本文、錯誤代碼、追蹤識別碼與憑證解析錯誤。
func TestRedactionSourceErrors(t *testing.T) {
	t.Parallel()
	eachCase(t, allCases(), func(t *testing.T, c opCase) {
		for _, mode := range []string{"403", "500", "無法解析", "解析器錯誤"} {
			s := newSinks(t)
			var source rudy.Source
			respond := func(w http.ResponseWriter, status int) bool {
				w.Header().Set("X-Request-Id", secretTrace)
				if mode == "無法解析" {
					writeJSON(w, 200, []byte("<html>"+secretEcho))
					return true
				}
				modelError(w, status, secretCode)
				return true
			}
			status := 500
			if mode == "403" {
				status = 403
			}
			if c.protocol != "" {
				f := newModelFake(t)
				f.hook = func(w http.ResponseWriter, _ *http.Request, _ int) bool { return respond(w, status) }
				source = f.source(c.protocol, s.observer)
			} else {
				f := newAgentFake(t)
				f.hook = func(call *call) bool {
					if mode == "無法解析" {
						return respond(call.w, status)
					}
					call.w.Header().Set("X-Request-Id", secretTrace)
					call.fail(status)
					return true
				}
				source = f.source(s.observer)
			}
			source.MaxReadRetries = new(0)
			if mode == "解析器錯誤" {
				source.Runtime.Credentials = resolverFunc(func() (string, error) { return secretKey, errors.New(secretCallback + secretKey) })
			}
			_, err := c.run(testContext(t), source)
			if err == nil {
				t.Fatalf("%s：預期失敗", mode)
			}
			assertRudyMessages(t, err)
			if strings.Contains(err.Error(), secretPrefix) {
				t.Errorf("%s：錯誤訊息帶出內容：%v", mode, err)
			}
			assertClean(t, s, source)
		}
	})
}

// 回呼錯誤訊息不得進入觀測；回傳給呼叫端的仍是原錯誤。
func TestRedactionCallbackErrors(t *testing.T) {
	t.Parallel()
	fail := func(context.Context, rudy.Event) error {
		return fmt.Errorf("%s: %w", secretCallback, rudy.InvalidRequest)
	}
	cases := map[string]func(t *testing.T, s sinks) (rudy.Source, error){
		"model stream": func(t *testing.T, s sinks) (rudy.Source, error) {
			source := newModelFake(t).source(rudy.Responses, s.observer)
			_, err := newModel(source).Stream(testContext(t), modelRequest(), model.EventFunc(fail))
			return source, err
		},
		"agent stream": func(t *testing.T, s sinks) (rudy.Source, error) {
			source := newAgentFake(t).source(s.observer)
			_, err := newAgent(source).Stream(testContext(t), agentRequest(), rudy.RunOptions{OnEvent: fail})
			return source, err
		},
		"OnTask": func(t *testing.T, s sinks) (rudy.Source, error) {
			source := newAgentFake(t).source(s.observer)
			_, err := newAgent(source).Stream(testContext(t), agentRequest(), rudy.RunOptions{
				OnTask: func(context.Context, rudy.TaskRecord) error { return errors.New(secretCallback) }})
			return source, err
		},
		"subscribe": func(t *testing.T, s sinks) (rudy.Source, error) {
			source := newAgentFake(t).source(s.observer)
			_, err := newAgent(source).Subscribe(testContext(t), savedRecord(source), fail)
			return source, err
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSinks(t)
			source, err := run(t, s)
			if err == nil || !strings.Contains(err.Error(), secretCallback) {
				t.Fatalf("回呼錯誤應原樣交回呼叫端：%v", err)
			}
			assertRudyMessages(t, err)
			assertClean(t, s, source)
		})
	}
}

// 失敗與成功路徑都不得繞過觀測器寫預設日誌。不使用 t.Parallel：會替換全域預設 logger。
func TestNothingLeaksToDefaultLogger(t *testing.T) {
	previous, output, flags := slog.Default(), log.Writer(), log.Flags()
	defer func() {
		slog.SetDefault(previous)
		log.SetOutput(output)
		log.SetFlags(flags)
	}()
	var buf syncBuffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	for _, c := range allCases() {
		for _, fail := range []bool{false, true} {
			var got capture
			e := c.env(t, &got)
			if fail {
				e.source.Runtime.Credentials = resolverFunc(func() (string, error) { return "", errors.New(secretCallback) })
			}
			c.run(testContext(t), e.source)
		}
	}
	if text := buf.String(); strings.Contains(text, secretPrefix) {
		t.Errorf("預設日誌帶出內容：%s", text)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
