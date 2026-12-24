package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/kywk/rudy"
	example "github.com/kywk/rudy/examples/runner"
	"github.com/kywk/rudy/rudytest"
)

// store 以 JSON 保存最新紀錄，模擬程序重啟後讀回。
type store struct{ saved []byte }

func (s *store) Save(_ context.Context, record rudy.TaskRecord) (err error) {
	s.saved, err = json.Marshal(record)
	return err
}

func (s *store) load(t *testing.T) (record rudy.TaskRecord) {
	t.Helper()
	if err := json.Unmarshal(s.saved, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

const valid, invalid = `{"evidenceIds":["e1"],"summary":"合成摘要"}`, `{"evidenceIds":[1],"summary":"合成摘要"}`

var (
	job  = example.Job{RequestID: "r1", MessageID: "m1", Notes: json.RawMessage(`{"instruction":"整理合成筆記","notes":["a"]}`)}
	want = example.Report{Summary: "合成摘要", EvidenceIDs: []string{"e1"}}
)

// service 是一種模擬來源，reply 排定下一次的成果。
type service struct {
	source func() rudy.Source
	reply  func(output string, working int)
	sent   func() int
	server *rudytest.Server
}

func services(t *testing.T) map[string]service {
	m := rudytest.NewModel(t, rudy.Responses)
	a := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	c := rudytest.NewCorgi(t)
	c.SetInputContract(json.RawMessage(`{"type":"object","required":["notes"]}`))
	tasks := func(s *rudytest.Server) func() int {
		return func() int { return s.Count(rudytest.Send) + s.Count(rudytest.Stream) }
	}
	return map[string]service{
		"model": {m.Source, func(output string, _ int) { m.Reply(rudytest.ModelReply{Text: output}) },
			func() int { return m.Count(rudytest.Inference) }, m.Server},
		"agent": {a.SignedSource, func(output string, working int) {
			a.Reply(rudytest.TaskReply{Data: json.RawMessage(output), Working: working})
		}, tasks(a.Server), a.Server},
		"corgi": {c.Source, func(output string, working int) {
			c.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Data: json.RawMessage(output), Working: working}})
		}, tasks(c.Server), c.Server},
	}
}

// 同一份業務程式只換來源設定。結構不符時不採用，也不再送出。
func TestSummarize(t *testing.T) {
	show := func(context.Context, rudy.Event) error { return nil }
	for name, s := range services(t) {
		t.Run(name, func(t *testing.T) {
			for _, onEvent := range []func(context.Context, rudy.Event) error{nil, show} {
				before, saved := s.sent(), new(store)
				s.reply(valid, 1)
				got, err := example.Summarize(t.Context(), s.source(), saved, job, onEvent)
				if err != nil || !reflect.DeepEqual(got, want) || saved.load(t).Status != rudy.StatusCompleted {
					t.Fatalf("%+v, %v, %s", got, err, saved.saved)
				}
				if s.sent() != before+1 {
					t.Fatalf("%d requests", s.sent()-before)
				}
			}
		})
	}
	for name, s := range services(t) {
		t.Run(name+" 結構不符", func(t *testing.T) {
			saved := new(store)
			s.reply(invalid, 0)
			_, err := example.Summarize(t.Context(), s.source(), saved, job, nil)
			if !errors.Is(err, rudy.VerificationFailed) || saved.load(t).Status != rudy.StatusCompleted || s.sent() != 1 {
				t.Fatalf("%v, %s, %d requests", err, saved.saved, s.sent())
			}
		})
	}
}

// 等待期間查件失敗後程序重啟，以保存的紀錄接續，並重新驗證結構。
func TestResume(t *testing.T) {
	for name, s := range services(t) {
		if name == "model" {
			continue
		}
		for output, kind := range map[string]error{valid: nil, invalid: rudy.VerificationFailed} {
			t.Run(name, func(t *testing.T) {
				before, saved, source := s.sent(), new(store), s.source()
				once := job
				once.MessageID = output
				source.MaxReadRetries = new(0)
				s.reply(output, 1)
				s.server.Fail(rudytest.Get, rudytest.Unavailable())
				if _, err := example.Summarize(t.Context(), source, saved, once, nil); !errors.Is(err, rudy.Unavailable) {
					t.Fatal(err)
				}
				record := saved.load(t)
				if record.TaskID == "" || record.Status != rudy.StatusAccepted {
					t.Fatalf("%+v", record)
				}
				got, err := example.Resume(t.Context(), source, saved, record)
				if !errors.Is(err, kind) || kind == nil && !reflect.DeepEqual(got, want) || saved.load(t).Status != rudy.StatusCompleted {
					t.Fatalf("%+v, %v", got, err)
				}
				if s.sent() != before+1 {
					t.Fatalf("%d requests", s.sent()-before)
				}
			})
		}
	}
}

// 送件回應遺失時，Corgi 可查回原任務。模型與外部 Agent 維持結果不明，不重送。
func TestResumeLostResponse(t *testing.T) {
	for name, s := range services(t) {
		t.Run(name, func(t *testing.T) {
			saved := new(store)
			s.reply(valid, 0)
			s.server.Fail(rudytest.Send, rudytest.LoseResponse())
			s.server.Fail(rudytest.Inference, rudytest.LoseResponse())
			if _, err := example.Summarize(t.Context(), s.source(), saved, job, nil); !errors.Is(err, rudy.UnknownOutcome) {
				t.Fatal(err)
			}
			got, err := example.Resume(t.Context(), s.source(), saved, saved.load(t))
			if name == "corgi" && (err != nil || !reflect.DeepEqual(got, want)) || name != "corgi" && !errors.Is(err, rudy.UnknownOutcome) {
				t.Fatalf("%+v, %v", got, err)
			}
			if s.sent() != 1 {
				t.Fatalf("%d requests", s.sent())
			}
		})
	}
}
