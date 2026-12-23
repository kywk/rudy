package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kywk/rudy"
)

type seen []rudy.Observation

func (s *seen) Observe(_ context.Context, o rudy.Observation) { *s = append(*s, o) }

// 內部步驟只算外層一次，重試仍要累計。回呼中的其他操作不計入外層。
func TestObserveOnce(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case calls%2 == 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.URL.Path == "/a/o/tasks/t:subscribe":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"task":`+reply("TASK_STATE_COMPLETED", "")+"}\n\n")
		case calls == 2:
			io.WriteString(w, reply("TASK_STATE_WORKING", ""))
		default:
			io.WriteString(w, reply("TASK_STATE_COMPLETED", ""))
		}
	}))
	defer server.Close()
	var got seen
	c, silent := connect(t, server, ""), connect(t, server, "")
	c.source.Runtime.Observer = &got
	record := accepted(server)
	if _, err := c.Wait(t.Context(), record); err != nil || len(got) != 1 || got[0].Operation != "wait" || got[0].Retries != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	_, err := c.Subscribe(t.Context(), record, func(ctx context.Context, _ rudy.Event) error {
		_, err := silent.Get(ctx, record)
		return err
	})
	if err != nil || len(got) != 2 || got[1].Retries != 1 || got[1].RequestID != "r" || got[1].TaskID != "t" || got[1].Status != rudy.StatusCompleted {
		t.Fatalf("%+v, %v", got, err)
	}
}
