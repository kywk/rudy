// Package rudytest 示範消費端如何以模擬服務測試重試、回應遺失與查回。
package rudytest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	consumer "github.com/kywk/rudy/examples/agent"
	"github.com/kywk/rudy/model"
	"github.com/kywk/rudy/rudytest"
)

// store 代替消費端的資料庫，只保留最新紀錄。
type store struct{ latest rudy.TaskRecord }

func (s *store) Save(_ context.Context, record rudy.TaskRecord) error {
	s.latest = record
	return nil
}

func request() rudy.Request {
	return rudy.Request{RequestID: "request-1", MessageID: "message-1", Input: rudy.Input{Text: "整理合成筆記"}}
}

func newAgent(t *testing.T) (*rudytest.Agent, *agent.Client) {
	t.Helper()
	server := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	client, err := agent.New(server.SignedSource())
	if err != nil {
		t.Fatal(err)
	}
	return server, client
}

// 唯讀操作會自動重試，推論只送一次，由消費端決定何時再送。
func TestRetry(t *testing.T) {
	server := rudytest.NewModel(t, rudy.ChatCompletions)
	client, err := model.New(server.Source())
	if err != nil {
		t.Fatal(err)
	}
	server.Fail(rudytest.Models, rudytest.Unavailable(), rudytest.Disconnect())
	if err := client.CheckConnection(t.Context()); err != nil || server.Count(rudytest.Models) != 3 {
		t.Fatalf("%d requests, %v", server.Count(rudytest.Models), err)
	}

	server.Fail(rudytest.Inference, rudytest.RateLimited(5*time.Second))
	server.Reply(rudytest.ModelReply{Text: "合成摘要"})
	_, err = client.Generate(t.Context(), model.Request{Request: request()})
	var limited *rudy.Error
	if !errors.As(err, &limited) || limited.Kind != rudy.RateLimited || *limited.RetryAfter != 5*time.Second || server.Count(rudytest.Inference) != 1 {
		t.Fatalf("%d requests, %v", server.Count(rudytest.Inference), err)
	}
	// 被拒的請求不會用掉排定的回覆。
	if got, err := client.Generate(t.Context(), model.Request{Request: request()}); err != nil || got.Text != "合成摘要" {
		t.Fatalf("%q, %v", got.Text, err)
	}
}

// 送件回應遺失時任務已經建立。消費端須保存為結果不明，不可重送。
func TestLostResponse(t *testing.T) {
	server, client := newAgent(t)
	server.Fail(rudytest.Stream, rudytest.LoseResponse())
	saved := new(store)
	_, err := consumer.Run(t.Context(), client, server.Source(), saved, request(), nil)
	if !errors.Is(err, rudy.UnknownOutcome) || saved.latest.Status != rudy.StatusUnknown || saved.latest.MessageID != "message-1" {
		t.Fatalf("%+v, %v", saved.latest, err)
	}
	if len(server.TaskIDs()) != 1 || server.Count(rudytest.Stream) != 1 {
		t.Fatalf("tasks %v, %d requests", server.TaskIDs(), server.Count(rudytest.Stream))
	}
}

// 串流在取得任務識別碼後中斷，改以查件接續原任務。
func TestRecovery(t *testing.T) {
	server, client := newAgent(t)
	server.Reply(rudytest.TaskReply{Working: 2, Text: "合成摘要"})
	server.Fail(rudytest.Stream, rudytest.Interrupt(1))
	server.Fail(rudytest.Get, rudytest.Unavailable())
	saved := new(store)
	result, err := consumer.Run(t.Context(), client, server.Source(), saved, request(), nil)
	if err != nil || result.Text != "合成摘要" || saved.latest.Status != rudy.StatusCompleted {
		t.Fatalf("%+v, %v", result, err)
	}
	// 一次故障重試、兩次執行中與一次完成，只建立一個任務。
	if server.Count(rudytest.Get) != 4 || len(server.TaskIDs()) != 1 || server.TaskIDs()[0] != saved.latest.TaskID {
		t.Fatalf("%d queries, tasks %v", server.Count(rudytest.Get), server.TaskIDs())
	}
}
