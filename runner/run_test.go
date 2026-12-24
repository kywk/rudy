package runner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/rudytest"
)

// 主要行為由 tests/ 的黑箱案例驗收，這裡只補計時、巢狀觀測與錯誤順序的邊界。

type seen struct{ all []rudy.Observation }

func (s *seen) Observe(_ context.Context, o rudy.Observation) { s.all = append(s.all, o) }

var request = rudy.Request{RequestID: "r", MessageID: "m", Input: rudy.Input{JSON: []byte(`{}`)}, OutputSchema: []byte(`{"type":"object"}`)}

func ignore(context.Context, rudy.Event) error { return nil }

// 串流中斷後改以查件等待，已用掉的時間須從等待期限扣除。
func TestWaitBudget(t *testing.T) {
	server := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	server.Reply(rudytest.TaskReply{Working: 1000})
	server.Fail(rudytest.Stream, rudytest.Interrupt(1))
	source := server.Source()
	source.Timeouts.Wait = time.Second
	start := time.Now()
	result, err := Runner{}.Run(t.Context(), source, request, rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error {
		time.Sleep(700 * time.Millisecond)
		return nil
	}})
	if elapsed := time.Since(start); elapsed > 1400*time.Millisecond {
		t.Fatal(elapsed)
	}
	if !errors.Is(err, rudy.Timeout) || result.Status != rudy.StatusAccepted || server.Count(rudytest.Get) == 0 || server.Count(rudytest.Cancel) != 0 {
		t.Fatalf("%+v, %v, %d queries", result, err, server.Count(rudytest.Get))
	}
}

// 回呼與憑證解析器內的 Rudy 操作各自觀測，內部重試計入 run。
func TestNestedObservation(t *testing.T) {
	inner := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	inner.Fail(rudytest.Card, rudytest.Unavailable())
	innerSource, innerSeen := inner.Source(), new(seen)
	innerSource.Runtime.Observer = innerSeen
	client, err := agent.New(innerSource)
	if err != nil {
		t.Fatal(err)
	}
	server := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	server.Reply(rudytest.TaskReply{Working: 1, Data: []byte(`{}`)})
	server.Fail(rudytest.Stream, rudytest.Interrupt(1))
	server.Fail(rudytest.Get, rudytest.Unavailable())
	source, outer := server.Source(), new(seen)
	source.Runtime.Observer = outer
	credentials := source.Runtime.Credentials
	source.Runtime.Credentials = resolver(func(ctx context.Context, ref string) (string, error) {
		if err := client.CheckConnection(ctx); err != nil {
			return "", err
		}
		return credentials.Resolve(ctx, ref)
	})
	result, err := Runner{}.Run(t.Context(), source, request, rudy.RunOptions{
		OnTask: func(ctx context.Context, _ rudy.TaskRecord) error {
			if ctx != t.Context() {
				t.Error("回呼的 context 不是呼叫端原本的")
			}
			return client.CheckConnection(ctx)
		}, OnEvent: ignore})
	if err != nil || result.Verification.Schema.Status != rudy.Verified {
		t.Fatalf("%+v, %v", result, err)
	}
	if len(outer.all) != 1 || outer.all[0].Operation != "run" || outer.all[0].Retries != 1 {
		t.Fatalf("%+v", outer.all)
	}
	// 解析器在取名片、串流與每次查件各執行一次，另有一次 OnTask。
	if want := server.Count(rudytest.Card) + server.Count(rudytest.Stream) + server.Count(rudytest.Get) + 1; len(innerSeen.all) != want || innerSeen.all[0].Retries != 1 {
		t.Fatalf("%d, want %d: %+v", len(innerSeen.all), want, innerSeen.all)
	}
}

type resolver func(context.Context, string) (string, error)

func (r resolver) Resolve(ctx context.Context, ref string) (string, error) { return r(ctx, ref) }

// 回呼自行回傳中斷類錯誤時，不可當成來源中斷而繼續等待。
func TestCallbackError(t *testing.T) {
	server := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	_, err := Runner{}.Run(t.Context(), server.Source(), request, rudy.RunOptions{OnEvent: func(context.Context, rudy.Event) error { return rudy.Unavailable }})
	if err != rudy.Unavailable || server.Count(rudytest.Get) != 0 {
		t.Fatalf("%v, %d queries", err, server.Count(rudytest.Get))
	}
}

// 回條與結構都不符時先回報回條，兩項結果都保留。
func TestAcceptOrder(t *testing.T) {
	server := rudytest.NewCorgi(t)
	req := request
	req.OutputSchema = []byte(`{"required":["x"]}`)
	for _, working := range []int{0, 1} {
		server.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: working}, Receipt: rudytest.ReceiptMissing})
		req.MessageID += "x"
		result, err := Runner{}.Run(t.Context(), server.Source(), req, rudy.RunOptions{})
		var detail *rudy.Error
		if !errors.As(err, &detail) || detail.Kind != rudy.VerificationFailed || detail.SourceCode != rudy.ReasonReceiptMissing ||
			result.Status != rudy.StatusCompleted || result.Verification.Reason != rudy.ReasonReceiptMissing || result.Verification.Schema.Reason != rudy.ReasonOutputMismatch {
			t.Fatalf("%+v, %v", result.Verification, err)
		}
	}
}
