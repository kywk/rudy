package probe

import (
	"context"
	"net/http"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
	schema "github.com/santhosh-tekuri/jsonschema/v6"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestModel(t *testing.T) {
	ctx := context.Background()
	f := &fixture{t: t, path: "/deploy/v1/chat/completions", code: 429, payload: `{"error":{"message":"busy"}}`}
	opts := []option.RequestOption{
		option.WithHTTPClient(&http.Client{Transport: f}),
		option.WithBaseURL("https://probe.invalid/deploy/v1/"),
		option.WithAPIKey("synthetic"),
	}
	// 直接建立 service，避免 NewClient 從環境讀取憑證與自訂標頭。
	chat := openai.NewChatCompletionService(opts...)
	req := openai.ChatCompletionNewParams{Model: "mock", Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("probe")}}
	if _, err := chat.New(ctx, req); err == nil {
		t.Fatal("expected 429")
	}
	f.count(3)

	opts = append(opts, option.WithMaxRetries(0))
	chat = openai.NewChatCompletionService(opts...)
	if _, err := chat.New(ctx, req); err == nil {
		t.Fatal("expected 429")
	}
	f.count(1)
	f.code, f.payload = 200, `{"id":"a", "choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}],"usage":{"total_tokens":5}}`
	c, err := chat.New(ctx, req)
	if err != nil || c.RawJSON() != f.payload || len(c.Choices) != 1 || c.Choices[0].Message.Content != "ok" || c.Usage.TotalTokens != 5 {
		t.Fatalf("chat: %v", err)
	}
	f.count(1)
	f.brokenSSE, f.payload = true, `{"choices":[{"index":0,"delta":{"content":"a"}}]}`
	stream := chat.NewStreaming(ctx, req)
	defer stream.Close()
	if !stream.Next() || len(stream.Current().Choices) != 1 || stream.Current().Choices[0].Delta.Content != "a" || stream.Next() || stream.Err() == nil {
		t.Fatal("chat stream")
	}
	f.count(1)

	response := responses.NewResponseService(opts...)
	input := responses.ResponseNewParams{Model: "mock", Input: responses.ResponseNewParamsInputUnion{OfString: openai.String("probe")}}
	f.path, f.brokenSSE, f.code, f.payload = "/deploy/v1/responses", false, 503, `{"error":{"message":"busy"}}`
	if _, err := response.New(ctx, input); err == nil {
		t.Fatal("expected 503")
	}
	f.count(1)
	f.code, f.payload = 200, `{"id":"b", "output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"total_tokens":5}}`
	r, err := response.New(ctx, input)
	if err != nil || r.RawJSON() != f.payload || r.OutputText() != "ok" || r.Usage.TotalTokens != 5 {
		t.Fatalf("responses: %v", err)
	}
	f.count(1)
	f.brokenSSE, f.payload = true, `{"type":"response.output_text.delta","delta":"a"}`
	events := response.NewStreaming(ctx, input)
	defer events.Close()
	if !events.Next() || events.Current().Delta != "a" || events.Next() || events.Err() == nil {
		t.Fatal("response stream")
	}
	f.count(1)
}

func TestValidationAndTrace(t *testing.T) {
	var provider trace.TracerProvider = noop.NewTracerProvider()
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}})
	ctx, span := provider.Tracer("probe").Start(trace.ContextWithSpanContext(context.Background(), parent), "validate")
	defer span.End()
	if !trace.SpanContextFromContext(ctx).Equal(parent) || span.IsRecording() {
		t.Fatal("not a noop span")
	}
	compiler := schema.NewCompiler()
	const id = "https://probe.invalid/schema"
	if err := compiler.AddResource(id, map[string]any{"type": "object", "required": []any{"ok"}}); err != nil {
		t.Fatal(err)
	}
	s, err := compiler.Compile(id)
	if err != nil {
		t.Fatal(err)
	}
	if s.Validate(map[string]any{"ok": true}) != nil || s.Validate(map[string]any{}) == nil {
		t.Fatal("schema verdict")
	}
}
