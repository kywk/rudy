package probe

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

func TestBindings(t *testing.T) {
	if a2a.Version != "1.0" {
		t.Fatal(a2a.Version)
	}
	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolHTTPJSON, a2a.TransportProtocolJSONRPC} {
		t.Run(string(binding), func(t *testing.T) {
			ctx := context.Background()
			f := &fixture{t: t, path: "/message:send", code: 503, payload: `{"error":"busy"}`}
			endpoint := "https://probe.invalid"
			if binding == a2a.TransportProtocolJSONRPC {
				f.path = "/rpc"
				endpoint += f.path
			}
			transport := &http.Client{Transport: f}
			client, err := a2aclient.NewFromEndpoints(ctx, []*a2a.AgentInterface{a2a.NewAgentInterface(endpoint, binding)},
				a2aclient.WithDefaultsDisabled(), a2aclient.WithRESTTransport(transport), a2aclient.WithJSONRPCTransport(transport))
			if err != nil {
				t.Fatal(err)
			}
			req := &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("probe"))}
			if _, err := client.SendMessage(ctx, req); err == nil {
				t.Fatal("expected 503")
			}
			f.count(1)
			const data = `{"z":1.00, "a":2}`
			f.code, f.payload = 200, `{"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"data":`+data+`}]}}`
			result, err := client.SendMessage(ctx, req)
			msg, ok := result.(*a2a.Message)
			if err != nil || !ok || msg.ID != "m" || len(msg.Parts) != 1 {
				t.Fatalf("message: %v", err)
			}
			encoded, err := json.Marshal(msg.Parts[0].Data())
			if err != nil || string(encoded) != `{"a":2,"z":1}` {
				t.Fatalf("re-encoded: %s %v", encoded, err)
			}
			f.count(1)
			f.payload = `{"task":{"id":"t","contextId":"c","status":{"state":"TASK_STATE_WORKING"}}}`
			result, err = client.SendMessage(ctx, req)
			task, ok := result.(*a2a.Task)
			if err != nil || !ok || task.ID != "t" {
				t.Fatalf("task: %v", err)
			}
			f.count(1)
			if binding == a2a.TransportProtocolHTTPJSON {
				f.path = "/message:stream"
			}
			f.brokenSSE = true
			var id a2a.TaskID
			var interrupted bool
			for event, err := range client.SendStreamingMessage(ctx, req) {
				if err != nil {
					interrupted = true
					break
				}
				task, ok := event.(*a2a.Task)
				if !ok {
					t.Fatal("unexpected stream event")
				}
				id = task.ID
			}
			if id != "t" || !interrupted {
				t.Fatalf("id=%q, interrupted=%v", id, interrupted)
			}
			f.count(1)
		})
	}
}
