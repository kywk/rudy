package corgi_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	example "github.com/kywk/rudy/examples/corgi"
	"github.com/kywk/rudy/rudytest"
)

// tasks 以 JSON 保存，模擬程序重啟後讀回。
type tasks struct{ saved [][]byte }

func (s *tasks) Save(_ context.Context, record rudy.TaskRecord) error {
	raw, err := json.Marshal(record)
	s.saved = append(s.saved, raw)
	return err
}

func (s *tasks) load(t *testing.T, i int) (record rudy.TaskRecord) {
	t.Helper()
	if err := json.Unmarshal(s.saved[i], &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func setup(t *testing.T) (*rudytest.Corgi, rudy.Source, *corgi.Client) {
	t.Helper()
	server := rudytest.NewCorgi(t)
	source := server.Source()
	client, err := corgi.New(source)
	if err != nil {
		t.Fatal(err)
	}
	return server, source, client
}

var request = rudy.Request{RequestID: "r1", MessageID: "m1", Input: rudy.Input{JSON: json.RawMessage(`{"id":9007199254740993}`)}}

// 送件回應遺失時查回原任務。之後別名暫停、程序重啟，仍可由送件前的紀錄接續。
func TestRun(t *testing.T) {
	server, source, client := setup(t)
	server.Fail(rudytest.Send, rudytest.LoseResponse())
	server.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 1, Data: json.RawMessage(`{"n":9007199254740993}`)}})
	store := new(tasks)
	result, err := example.Run(t.Context(), client, source, store, request)
	if err != nil || result.Verification.Status != rudy.Verified || string(result.RawOutput) != `{"n":9007199254740993}` {
		t.Fatalf("%+v %v", result, err)
	}
	server.Pause()
	restarted, err := corgi.New(source)
	if err != nil {
		t.Fatal(err)
	}
	again, err := example.Resume(t.Context(), restarted, store, store.load(t, 0))
	if err != nil || again.TaskID != result.TaskID || again.Verification.Status != rudy.Verified {
		t.Fatalf("%+v %v", again, err)
	}
	if server.Count(rudytest.Send) != 1 || len(server.TaskIDs()) != 1 {
		t.Fatal(server.TaskIDs())
	}
}

// 送件從未到達時無法查回，也不重送。
func TestRunUnknown(t *testing.T) {
	server, source, client := setup(t)
	server.Fail(rudytest.Send, rudytest.Disconnect())
	result, err := example.Run(t.Context(), client, source, new(tasks), request)
	var detail *rudy.Error
	if result.Status != rudy.StatusUnknown || !errors.Is(err, rudy.UnknownOutcome) || !errors.As(err, &detail) || detail.SourceCode != corgi.CodeMessageNotFound {
		t.Fatalf("%+v %v", result, err)
	}
	if server.Count(rudytest.Send) != 1 {
		t.Fatal(server.Count(rudytest.Send))
	}
}

func TestStop(t *testing.T) {
	server, _, client := setup(t)
	server.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 100}})
	sent, err := client.Send(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	record, err := example.Stop(t.Context(), client, new(tasks), *sent.Task)
	if err != nil || record.Status != rudy.StatusCancelled || record.Stop.ProcessStopped != nil {
		t.Fatalf("%+v %v", record, err)
	}
	server.ConfirmStop(record.TaskID, true)
	stop, err := client.ConfirmStop(t.Context(), record)
	if err != nil || stop.ProcessStopped == nil || !*stop.ProcessStopped || stop.ResourcesReleased == nil || !*stop.ResourcesReleased {
		t.Fatalf("%+v %v", stop, err)
	}
}
