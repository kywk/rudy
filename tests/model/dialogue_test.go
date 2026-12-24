package model_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

// 使用者訊息可接在 Input、模型回覆或工具結果之後，兩種協定都保留原順序，且不需要 tools 能力。
func TestDialogueOrder(t *testing.T) {
	type entry struct{ Role, Type, Content, Output string }
	for _, protocol := range []rudy.Protocol{rudy.ChatCompletions, rudy.Responses} {
		t.Run(string(protocol), func(t *testing.T) {
			var body []byte
			var hits int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits++
				body, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
			}))
			defer server.Close()
			send := func(turns []model.Turn, capabilities ...rudy.Capability) []string {
				t.Helper()
				client, err := model.New(rudy.Source{ID: "s", Version: "1", Kind: rudy.SourceModel, Protocol: protocol, Endpoint: server.URL, Model: "m",
					Capabilities: capabilities, Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{server.URL}}})
				if err != nil {
					t.Fatal(err)
				}
				before := hits
				if _, err := client.Generate(t.Context(), model.Request{Request: rudy.Request{Input: rudy.Input{Text: "u1"}}, Turns: turns}); err != nil {
					t.Fatal(err)
				}
				if hits != before+1 {
					t.Fatalf("推論 %d 次", hits-before)
				}
				var wire struct{ Messages, Input json.RawMessage }
				if err := json.Unmarshal(body, &wire); err != nil {
					t.Fatal(err)
				}
				var items []json.RawMessage
				if json.Unmarshal(append(wire.Messages, wire.Input...), &items) != nil {
					t.Fatalf("無法讀取訊息：%s", body)
				}
				var order []string
				for _, raw := range items {
					var e entry
					var parts struct{ Content []struct{ Text string } }
					json.Unmarshal(raw, &e)
					if json.Unmarshal(raw, &parts) == nil && len(parts.Content) == 1 {
						e.Content = parts.Content[0].Text
					}
					order = append(order, e.Role+e.Type+":"+e.Content+e.Output)
				}
				return order
			}

			got := send([]model.Turn{{Input: "u2"}, {Text: "a1", Input: "u3"}, {Text: "a2"}, {Input: "u4"}})
			if want := []string{"user:u1", "user:u2", "assistant:a1", "user:u3", "assistant:a2", "user:u4"}; !slices.Equal(got, want) {
				t.Errorf("對話順序 %q，應為 %q", got, want)
			}

			got = send([]model.Turn{{Calls: []model.ToolCall{{ID: "c", Name: "f", Arguments: "{}"}}, Results: []model.ToolResult{{CallID: "c", Output: "out"}}, Input: "u2"}}, rudy.CapabilityTools)
			want := []string{"user:u1", "assistant:", "tool:out", "user:u2"}
			if protocol == rudy.Responses {
				want = []string{"user:u1", "function_call:", "function_call_output:out", "user:u2"}
			}
			if !slices.Equal(got, want) {
				t.Errorf("工具順序 %q，應為 %q", got, want)
			}
		})
	}
}
