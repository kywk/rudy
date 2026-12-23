package rudytest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/rudytest"
)

func post(source rudy.Source, path, body string, header http.Header) (string, error) {
	req, err := http.NewRequest(http.MethodPost, source.Endpoint+path, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	value, _ := source.Runtime.Credentials.Resolve(context.Background(), source.CredentialRef)
	req.Header.Set("Authorization", "Bearer "+value)
	for name, values := range header {
		req.Header[name] = values
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return string(raw), err
}

func newAgent(t *testing.T, source rudy.Source) *agent.Client {
	t.Helper()
	client, err := agent.New(source)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func agentRequest() rudy.Request {
	return rudy.Request{RequestID: "request-1", MessageID: "message-1", Input: rudy.Input{Text: "合成輸入"}}
}

func eachAgent(t *testing.T, test func(*testing.T, *rudytest.Agent, *agent.Client)) {
	for _, protocol := range []rudy.Protocol{rudy.A2AHTTPJSON, rudy.A2AJSONRPC} {
		t.Run(string(protocol), func(t *testing.T) {
			server := rudytest.NewAgent(t, protocol)
			test(t, server, newAgent(t, server.SignedSource()))
		})
	}
}

func TestAgentTasks(t *testing.T) {
	eachAgent(t, func(t *testing.T, server *rudytest.Agent, client *agent.Client) {
		// 原文的空白、換行、跳脫字元與大整數都不可改寫。
		data := json.RawMessage("{ \"b\": 9007199254740993,\n \"a\": \"<\\u0041>\" }")
		reply := rudytest.TaskReply{Working: 1, Text: "合成成果", Data: data}
		server.Reply(reply, reply, rudytest.TaskReply{Message: "立即回覆"}, rudytest.TaskReply{Message: "立即回覆"},
			rudytest.TaskReply{State: "TASK_STATE_FAILED"}, rudytest.TaskReply{State: "TASK_STATE_INPUT_REQUIRED"})
		sent, err := client.Send(t.Context(), agentRequest())
		if err != nil || sent.Status != rudy.StatusAccepted || sent.RawOutput != nil {
			t.Fatalf("%+v, %v", sent, err)
		}
		first, err := client.Get(t.Context(), *sent.Task)
		if err != nil || first.Status != rudy.StatusAccepted {
			t.Fatalf("%+v, %v", first, err)
		}
		got, err := client.Get(t.Context(), *sent.Task)
		if err != nil || got.Status != rudy.StatusCompleted || got.Text != reply.Text || !bytes.Equal(got.Data, data) {
			t.Fatalf("%+v, %v", got, err)
		}
		var names []string
		streamed, err := client.Stream(t.Context(), agentRequest(), rudy.RunOptions{OnEvent: func(_ context.Context, e rudy.Event) error {
			names = append(names, e.ProtocolEvent)
			return nil
		}})
		if err != nil || !bytes.Equal(streamed.RawOutput, got.RawOutput) || !slices.Equal(names, []string{"task", "statusUpdate", "artifactUpdate", "statusUpdate"}) {
			t.Fatalf("%+v, %v, %v", streamed, names, err)
		}
		// 串流送完後任務已結束，查件不再回執行中，也不可取消或訂閱。
		if again, err := client.Get(t.Context(), *streamed.Task); err != nil || again.Status != rudy.StatusCompleted {
			t.Fatalf("%+v, %v", again, err)
		}
		if _, err := client.Cancel(t.Context(), *streamed.Task); !errors.Is(err, rudy.InvalidRequest) {
			t.Fatal(err)
		}
		if _, err := client.Subscribe(t.Context(), *streamed.Task, nil); !errors.Is(err, rudy.UnsupportedCapability) {
			t.Fatal(err)
		}
		for _, send := range []func() (rudy.Result, error){
			func() (rudy.Result, error) { return client.Send(t.Context(), agentRequest()) },
			func() (rudy.Result, error) { return client.Stream(t.Context(), agentRequest(), rudy.RunOptions{}) },
		} {
			if got, err := send(); err != nil || got.Task != nil || got.Text != "立即回覆" {
				t.Fatalf("%+v, %v", got, err)
			}
		}
		if failed, err := client.Send(t.Context(), agentRequest()); err != nil || failed.Status != rudy.StatusFailed || failed.RawOutput != nil {
			t.Fatalf("%+v, %v", failed, err)
		}
		paused, err := client.Send(t.Context(), agentRequest())
		if err != nil || paused.Status != rudy.StatusAccepted {
			t.Fatalf("%+v, %v", paused, err)
		}
		if canceled, err := client.Cancel(t.Context(), *paused.Task); err != nil || canceled.Status != rudy.StatusCancelled {
			t.Fatalf("%+v, %v", canceled, err)
		}
		missing := *paused.Task
		missing.TaskID = "task-99"
		if _, err := client.Get(t.Context(), missing); !errors.Is(err, rudy.InvalidRequest) {
			t.Fatal(err)
		}
		if ids := server.TaskIDs(); !slices.Equal(ids, []string{"task-1", "task-2", "task-3", "task-4"}) {
			t.Fatal(ids)
		}
	})
}

// 每個中斷位置之後，查件進度都須與未中斷前相同，且可重新訂閱。
func TestAgentInterrupt(t *testing.T) {
	eachAgent(t, func(t *testing.T, server *rudytest.Agent, client *agent.Client) {
		for limit := 1; limit < 4; limit++ {
			server.Reply(rudytest.TaskReply{Working: 1})
			server.Fail(rudytest.Stream, rudytest.Interrupt(limit))
			events := 0
			got, err := client.Stream(t.Context(), agentRequest(), rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { events++; return nil }})
			if !errors.Is(err, rudy.Unavailable) || events != limit || got.Task == nil || got.Status != rudy.StatusAccepted {
				t.Fatalf("%d: %d events, %+v, %v", limit, events, got, err)
			}
			if next, err := client.Get(t.Context(), *got.Task); err != nil || next.Status != rudy.StatusAccepted {
				t.Fatalf("%+v, %v", next, err)
			}
			if done, err := client.Subscribe(t.Context(), *got.Task, nil); err != nil || done.Text != "ok" {
				t.Fatalf("%+v, %v", done, err)
			}
		}
		for _, fault := range []rudytest.Fault{rudytest.LoseResponse(), rudytest.Interrupt(0)} {
			server.Fail(rudytest.Send, fault)
			server.Fail(rudytest.Stream, fault)
			if _, err := client.Send(t.Context(), agentRequest()); !errors.Is(err, rudy.UnknownOutcome) {
				t.Fatal(err)
			}
			if _, err := client.Stream(t.Context(), agentRequest(), rudy.RunOptions{}); !errors.Is(err, rudy.UnknownOutcome) {
				t.Fatal(err)
			}
		}
		if server.Count(rudytest.Send) != 2 || len(server.TaskIDs()) != 7 {
			t.Fatal(server.Count(rudytest.Send), server.TaskIDs())
		}
	})
}

func TestAgentFaultsAndCard(t *testing.T) {
	eachAgent(t, func(t *testing.T, server *rudytest.Agent, client *agent.Client) {
		for fault, kind := range map[rudytest.Fault]rudy.ErrorKind{rudytest.RateLimited(0): rudy.RateLimited, rudytest.Unavailable(): rudy.Unavailable,
			rudytest.Unauthorized(): rudy.AuthenticationFailed, rudytest.Forbidden(): rudy.PermissionDenied,
			rudytest.Disconnect(): rudy.Unavailable, rudytest.Malformed(): rudy.InvalidResponse} {
			server.Fail(rudytest.Send, fault)
			if _, err := client.Send(t.Context(), agentRequest()); !errors.Is(err, kind) {
				t.Errorf("%v: %v", kind, err)
			}
			server.Fail(rudytest.Stream, fault)
			if _, err := client.Stream(t.Context(), agentRequest(), rudy.RunOptions{}); !errors.Is(err, kind) {
				t.Errorf("stream %v: %v", kind, err)
			}
		}
		if ids := server.TaskIDs(); ids != nil {
			t.Fatal(ids)
		}
		card, err := client.Discover(t.Context())
		if err != nil || !card.Trust.Signed || !card.Streaming {
			t.Fatalf("%+v, %v", card, err)
		}
		for _, state := range []rudytest.CardState{rudytest.CardUnsigned, rudytest.CardTampered} {
			server.SetCard(state)
			if err := client.CheckConnection(t.Context()); !errors.Is(err, rudy.VerificationFailed) {
				t.Fatal(state, err)
			}
			if err := newAgent(t, server.Source()).CheckConnection(t.Context()); err != nil {
				t.Fatal(state, err)
			}
		}
		// 並行控制與請求不可競態，每次送件都有自己的識別碼。
		var group sync.WaitGroup
		for range 8 {
			group.Go(func() {
				server.Fail(rudytest.Get, rudytest.Unavailable())
				if sent, err := client.Stream(t.Context(), agentRequest(), rudy.RunOptions{}); err != nil {
					t.Error(err)
				} else if _, err := client.Get(t.Context(), *sent.Task); err != nil && !errors.Is(err, rudy.Unavailable) {
					t.Error(err)
				}
				server.Requests()
			})
		}
		group.Wait()
		if ids := server.TaskIDs(); len(ids) != 8 || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != 8 {
			t.Fatal(ids)
		}
	})
}

// 測試結束時仍有未回覆的請求，關閉服務不可等待用戶端逾時。
func TestStallDoesNotBlockCleanup(t *testing.T) {
	stopped := make(chan error, 1)
	t.Run("stalled", func(t *testing.T) {
		server := rudytest.NewAgent(t, rudy.A2AJSONRPC)
		client := newAgent(t, server.Source())
		server.Fail(rudytest.Send, rudytest.Stall())
		go func() {
			_, err := client.Send(context.Background(), agentRequest())
			stopped <- err
		}()
		for server.Count(rudytest.Send) == 0 {
			time.Sleep(time.Millisecond)
		}
	})
	if err := <-stopped; !errors.Is(err, rudy.UnknownOutcome) {
		t.Fatal(err)
	}
}

// failingTB 只攔截失敗，其餘沿用原測試。
type failingTB struct {
	testing.TB
	failures int
}

func (f *failingTB) Helper()               {}
func (f *failingTB) Fatal(...any)          { f.failures++; runtime.Goexit() }
func (f *failingTB) Fatalf(string, ...any) { f.failures++; runtime.Goexit() }

func TestMisuseFailsTheTest(t *testing.T) {
	tb := &failingTB{TB: t}
	corgi := rudytest.NewCorgi(tb)
	for _, misuse := range []func(){
		func() { rudytest.NewModel(tb, rudy.A2AHTTPJSON) },
		func() { rudytest.NewAgent(tb, rudy.Responses) },
		func() { corgi.ConfirmStop("task-1", true) },
		func() { corgi.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Message: "不支援"}}) },
	} {
		before, done := tb.failures, make(chan struct{})
		go func() { defer close(done); misuse() }()
		if <-done; tb.failures != before+1 {
			t.Error("misuse was accepted")
		}
	}
}
