package corgi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

// v0.1.1：Corgi 各操作保留 a2a.contextId 與 a2a.timestamp，遠端 metadata 不得冒充。
func TestContextMetadata(t *testing.T) {
	t.Parallel()
	const (
		contextID = `"context-qa"`
		at        = `"2026-01-01T00:00:00Z"`
	)
	for name, provided := range map[string]bool{"provided": true, "absent": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t, stateReply(completed, 1))
			// 改寫任務物件：加上偽造 metadata，依案例給或拿掉任務欄位。
			edit := func(task fields) {
				setMetadata(t, task, "a2a.contextId", `"spoofed"`)
				setMetadata(t, task, "a2a.timestamp", `"spoofed"`)
				status := parse(t, task["status"])
				delete(task, "contextId")
				delete(status, "timestamp")
				if provided {
					task["contextId"] = json.RawMessage(contextID)
					status["timestamp"] = json.RawMessage(at)
				}
				task["status"] = compose(status)
			}
			// 送件與串流的事件逐一改寫。
			events := func(events []string) []byte {
				for i, raw := range events {
					event := parse(t, []byte(raw))
					if task, ok := event["task"]; ok {
						f := parse(t, task)
						edit(f)
						event["task"] = compose(f)
					}
					if update, ok := event["statusUpdate"]; ok {
						u := parse(t, update)
						status := parse(t, u["status"])
						delete(u, "contextId")
						delete(status, "timestamp")
						if provided {
							u["contextId"] = json.RawMessage(contextID)
							status["timestamp"] = json.RawMessage(at)
						}
						u["status"] = compose(status)
						event["statusUpdate"] = compose(u)
					}
					events[i] = string(compose(event))
				}
				return joinEvents(events...)
			}
			g.editTask(rudytest.Get, edit)
			g.editTask(rudytest.Cancel, edit)
			g.editStream(events)
			g.set(rudytest.Send, func(c *call) {
				c.edit(func(_ http.Header, body []byte) []byte {
					reply := parse(t, body)
					task := parse(t, reply["task"])
					edit(task)
					reply["task"] = compose(task)
					return compose(reply)
				})
			})
			check := func(op string, res rudy.Result, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", op, err)
				}
				want := map[string]string{"a2a.contextId": "", "a2a.timestamp": ""}
				if provided {
					want = map[string]string{"a2a.contextId": contextID, "a2a.timestamp": at}
				}
				for key, value := range want {
					if raw, ok := res.Metadata[key]; string(raw) != value || ok != (value != "") {
						t.Errorf("%s: %s=%s，應為 %q", op, key, raw, value)
					}
				}
			}
			client, ctx := g.client(), t.Context()

			res, err := client.Send(ctx, req("send"))
			check("Send", res, err)
			record := *res.Task
			res, err = client.Subscribe(ctx, record, nil)
			check("Subscribe", res, err)
			res, err = client.Get(ctx, record)
			check("Get", res, err)
			res, err = client.Recover(ctx, record)
			check("Recover(有任務編號)", res, err)
			lost := record
			lost.TaskID, lost.Status = "", rudy.StatusUnknown
			res, err = client.Recover(ctx, lost)
			check("Recover(依訊息識別碼)", res, err)
			res, err = client.Stream(ctx, req("stream"), rudy.RunOptions{})
			check("Stream", res, err)
			res, err = client.Cancel(ctx, g.send("cancel"))
			check("Cancel", res, err)
		})
	}
}
