package agent_test

import (
	"testing"

	"github.com/kywk/rudy"
)

// v0.1.1：a2a.contextId 與 a2a.timestamp 只取自任務欄位，遠端 metadata 不得冒充。
func TestTaskContextMetadata(t *testing.T) {
	const spoof = `"metadata":{"a2a.contextId":"spoofed","a2a.timestamp":"spoofed","keep":1}`
	task := func(state string, provided bool) string {
		if !provided {
			return `{"id":"` + taskID + `","status":{"state":"` + state + `"},` + spoof + `}`
		}
		return `{"id":"` + taskID + `","contextId":"c\u002d1","status":{"state":"` + state + `","timestamp":"2026-01-01T00:00:00Z"},` + spoof + `}`
	}
	check := func(t *testing.T, op string, res rudy.Result, err error, provided bool) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		want := map[string]string{"a2a.contextId": "", "a2a.timestamp": ""}
		if provided {
			want = map[string]string{"a2a.contextId": `"c\u002d1"`, "a2a.timestamp": `"2026-01-01T00:00:00Z"`}
		}
		for key, value := range want {
			if raw, ok := res.Metadata[key]; string(raw) != value || ok != (value != "") {
				t.Errorf("%s: %s=%s，應為 %q", op, key, raw, value)
			}
		}
		if string(res.Metadata["keep"]) != "1" {
			t.Errorf("%s: 其他 metadata 遺失 %v", op, res.Metadata)
		}
	}
	each(t, func(t *testing.T, b binding) {
		for name, provided := range map[string]bool{"provided": true, "absent": false} {
			t.Run(name, func(t *testing.T) {
				f := newFake(t, b)
				f.editCard(func(doc map[string]any) { doc["capabilities"] = map[string]any{"streaming": true} })
				f.on(func(c *call) {
					switch c.op {
					case opSend:
						c.ok(`{"task":` + task("TASK_STATE_WORKING", provided) + `}`)
					case opGet:
						c.ok(task("TASK_STATE_COMPLETED", provided))
					case opCancel:
						c.ok(task("TASK_STATE_CANCELED", provided))
					case opStream:
						c.stream().send(`{"task":` + task("TASK_STATE_COMPLETED", provided) + `}`)
					case opSubscribe:
						c.stream().send(`{"task":` + task("TASK_STATE_COMPLETED", provided) + `}`)
					}
				})
				client := newClient(t, f.source())
				ctx := testContext(t)

				res, err := client.Send(ctx, newRequest())
				check(t, "Send", res, err, provided)
				record := *res.Task
				res, err = client.Get(ctx, record)
				check(t, "Get", res, err, provided)
				res, err = client.Recover(ctx, record)
				check(t, "Recover", res, err, provided)
				res, err = client.Cancel(ctx, record)
				check(t, "Cancel", res, err, provided)
				res, err = client.Stream(ctx, newRequest(), rudy.RunOptions{})
				check(t, "Stream", res, err, provided)
				res, err = client.Subscribe(ctx, record, nil)
				check(t, "Subscribe", res, err, provided)
			})
		}
		// 立即訊息不是任務，仍不得讓訊息 metadata 冒充這兩個鍵。
		t.Run("message", func(t *testing.T) {
			f := newFake(t, b)
			f.editCard(func(doc map[string]any) { doc["capabilities"] = map[string]any{"streaming": true} })
			message := `{"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":"ok"}],` + spoof + `}}`
			f.on(func(c *call) {
				if c.op == opStream {
					c.stream().send(message)
					return
				}
				c.ok(message)
			})
			client := newClient(t, f.source())
			res, err := client.Send(testContext(t), newRequest())
			check(t, "Send(message)", res, err, false)
			res, err = client.Stream(testContext(t), newRequest(), rudy.RunOptions{})
			check(t, "Stream(message)", res, err, false)
		})
	})
}
