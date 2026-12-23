package rudytest_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
	"github.com/kywk/rudy/rudytest"
)

func newModel(t *testing.T, source rudy.Source) *model.Client {
	t.Helper()
	client, err := model.New(source)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func modelRequest() model.Request {
	return model.Request{Request: rudy.Request{Input: rudy.Input{Text: "合成輸入"}}}
}

var modelProtocols = []rudy.Protocol{rudy.ChatCompletions, rudy.Responses}

// 一般與串流推論須得到相同內容，文字與工具參數以多段送達。
func TestModelReplies(t *testing.T) {
	replies := []rudytest.ModelReply{
		{Text: "合成回覆", InputTokens: new(int64(3)), OutputTokens: new(int64(2))},
		{Text: "單", OutputTokens: new(int64(0))},
		{Refusal: "不提供"},
		{Text: "先查", ToolCalls: []model.ToolCall{{ID: "call-1", Name: "find", Arguments: `{"q":"貓"}`}, {ID: "call-2", Name: "now", Arguments: "{}"}}},
		{},
	}
	for _, protocol := range modelProtocols {
		t.Run(string(protocol), func(t *testing.T) {
			server := rudytest.NewModel(t, protocol)
			client := newModel(t, server.Source())
			for _, want := range replies {
				server.Reply(want, want)
				plain, err := client.Generate(t.Context(), modelRequest())
				if err != nil {
					t.Fatal(err)
				}
				text, arguments := 0, 0
				streamed, err := client.Stream(t.Context(), modelRequest(), func(_ context.Context, e rudy.Event) error {
					if e.Kind == rudy.EventTextDelta {
						text++
					}
					if e.ToolCall != nil && e.ToolCall.Arguments != "" {
						arguments++
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				for _, got := range []model.Response{plain, streamed} {
					if got.Status != rudy.StatusCompleted || got.Text != want.Text || got.Refusal != want.Refusal || !reflect.DeepEqual(got.ToolCalls, want.ToolCalls) ||
						!reflect.DeepEqual(got.Usage.InputTokens.Value, want.InputTokens) || !reflect.DeepEqual(got.Usage.OutputTokens.Value, want.OutputTokens) ||
						(got.Usage.TotalTokens.Value != nil) != (want.InputTokens != nil && want.OutputTokens != nil) || got.FinishReason != plain.FinishReason {
						t.Fatalf("got %+v, want %+v", got, want)
					}
				}
				if len([]rune(want.Text)) > 1 && text < 2 || len(want.ToolCalls) != 0 && arguments != 4 {
					t.Fatalf("%d text and %d argument deltas", text, arguments)
				}
			}
			if got, err := client.Generate(t.Context(), modelRequest()); err != nil || got.Text != "ok" || got.Usage.InputTokens.Value != nil {
				t.Fatalf("%+v, %v", got, err)
			}
			if models, err := client.Discover(t.Context()); err != nil || len(models) != 1 || models[0].ID != server.Source().Model {
				t.Fatal(models, err)
			}
		})
	}
}

func TestModelFaults(t *testing.T) {
	for _, protocol := range modelProtocols {
		server := rudytest.NewModel(t, protocol)
		source := server.Source()
		source.Timeouts.Inference = 300 * time.Millisecond
		client := newModel(t, source)
		cases := []struct {
			fault  rudytest.Fault
			kind   rudy.ErrorKind
			status rudy.Status
		}{
			{rudytest.RateLimited(1500 * time.Millisecond), rudy.RateLimited, rudy.StatusRejected},
			{rudytest.Unavailable(), rudy.Unavailable, rudy.StatusUnknown},
			{rudytest.Unauthorized(), rudy.AuthenticationFailed, rudy.StatusRejected},
			{rudytest.Forbidden(), rudy.PermissionDenied, rudy.StatusRejected},
			{rudytest.Disconnect(), rudy.Unavailable, rudy.StatusUnknown},
			{rudytest.Stall(), rudy.Timeout, rudy.StatusUnknown},
			{rudytest.Malformed(), rudy.InvalidResponse, rudy.StatusUnknown},
		}
		server.Reply(rudytest.ModelReply{Text: "保留"})
		for _, c := range cases {
			server.Fail(rudytest.Inference, c.fault, c.fault)
			plain, err := client.Generate(t.Context(), modelRequest())
			if !errors.Is(err, c.kind) || plain.Status != c.status {
				t.Errorf("%s %v: %v, %v", protocol, c.kind, plain.Status, err)
			}
			var detail *rudy.Error
			if c.kind == rudy.RateLimited && (!errors.As(err, &detail) || detail.RetryAfter == nil || *detail.RetryAfter != 2*time.Second) {
				t.Errorf("retry after: %+v", detail)
			}
			if streamed, err := client.Stream(t.Context(), modelRequest(), nil); !errors.Is(err, c.kind) || streamed.Status != c.status {
				t.Errorf("%s stream %v: %v, %v", protocol, c.kind, streamed.Status, err)
			}
		}
		// 未處理的請求不可消耗排定的回覆，遺失回應的請求則會。
		if got, err := client.Generate(t.Context(), modelRequest()); err != nil || got.Text != "保留" {
			t.Fatal(got.Text, err)
		}
		server.Reply(rudytest.ModelReply{Text: "遺失"})
		server.Fail(rudytest.Inference, rudytest.LoseResponse())
		if _, err := client.Generate(t.Context(), modelRequest()); !errors.Is(err, rudy.UnknownOutcome) {
			t.Fatal(err)
		}
		if got, err := client.Generate(t.Context(), modelRequest()); err != nil || got.Text != "ok" {
			t.Fatal(got.Text, err)
		}
	}
}

// 中斷前收到的事件數須等於指定數量，事件送完也不可有正常結尾。
func TestModelInterrupt(t *testing.T) {
	for _, protocol := range modelProtocols {
		server := rudytest.NewModel(t, protocol)
		client := newModel(t, server.Source())
		for _, limit := range []int{-1, 0, 2} {
			server.Fail(rudytest.Inference, rudytest.Interrupt(limit))
			events := 0
			_, err := client.Stream(t.Context(), modelRequest(), func(context.Context, rudy.Event) error { events++; return nil })
			if !errors.Is(err, rudy.UnknownOutcome) || events != max(limit, 0) {
				t.Errorf("%s %d: %d events, %v", protocol, limit, events, err)
			}
		}
		server.Fail(rudytest.Inference, rudytest.Interrupt(100))
		if body, err := post(server.Source(), "/chat/completions", `{"model":"m","stream":true}`, nil); protocol == rudy.ChatCompletions && (err == nil || !strings.Contains(body, `"stop"`) || strings.Contains(body, "[DONE]")) {
			t.Error(body, err)
		}
	}
}

func TestServerControls(t *testing.T) {
	server := rudytest.NewModel(t, rudy.ChatCompletions)
	client := newModel(t, server.Source())
	server.Fail(rudytest.Models, rudytest.Forbidden())
	server.Revoke()
	if err := client.CheckConnection(t.Context()); !errors.Is(err, rudy.AuthenticationFailed) {
		t.Fatal(err)
	}
	server.Restore()
	if err := client.CheckConnection(t.Context()); !errors.Is(err, rudy.PermissionDenied) {
		t.Fatal(err)
	}
	if err := client.CheckConnection(t.Context()); err != nil {
		t.Fatal(err)
	}
	if body, err := post(server.Source(), "/other?q=%2F", "x", nil); err != nil || !strings.Contains(body, "not_found") {
		t.Fatal(body, err)
	}
	requests := server.Requests(rudytest.Other)
	if server.Count(rudytest.Models) != 3 || len(requests) != 1 || requests[0].Path != "/v1/other?q=%2F" || string(requests[0].Body) != "x" || requests[0].Method != http.MethodPost {
		t.Fatalf("%+v", requests)
	}
	requests[0].Body[0] = 'y'
	requests[0].Header.Set("Authorization", "changed")
	source := server.Source()
	source.Capabilities[0], source.Network.PrivateHTTPEndpoints[0] = "", ""
	if again := server.Requests()[3]; string(again.Body) != "x" || again.Header.Get("Authorization") == "changed" || server.Source().Validate() != nil {
		t.Fatal("callers share state with the server")
	}
}
