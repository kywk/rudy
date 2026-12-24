package runner_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/rudytest"
	"github.com/kywk/rudy/runner"
)

type recorder struct {
	mu  sync.Mutex
	got []rudy.Observation
}

func (r *recorder) Observe(_ context.Context, o rudy.Observation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, o)
}

func (r *recorder) operations() (names []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.got {
		names = append(names, o.Operation)
	}
	return names
}

func (m *mock) observe() *recorder {
	r := &recorder{}
	m.source.Runtime.Observer = r
	return r
}

// Run 只觀測一次，操作名稱為 run，內含的送件、查件與取公鑰不另計。
func TestRunObservedOnce(t *testing.T) {
	t.Parallel()
	for _, kind := range kinds {
		for _, mode := range modes {
			for _, match := range []bool{true, false} {
				t.Run(string(kind)+"/"+mode.name+map[bool]string{true: "/成功", false: "/不符"}[match], func(t *testing.T) {
					t.Parallel()
					m := ready(t, kind, reply{working: 1})
					rec := m.observe()
					req := request("observe")
					if !match {
						req.OutputSchema = []byte(strict)
					}
					res, err := run(t.Context(), m.source, req, mode.opts)
					if (err == nil) != match {
						t.Fatalf("%v", err)
					}
					if !slices.Equal(rec.operations(), []string{"run"}) {
						t.Fatalf("觀測 %v", rec.operations())
					}
					o := rec.got[0]
					if o.RequestID != "req-observe" || o.SourceID != m.source.ID || o.Kind != kind || o.TaskID != res.TaskID ||
						o.Status != rudy.StatusCompleted || o.Verification != res.Verification.Status || o.Failed == match ||
						o.Retries != 0 || o.OutcomeUnknown || o.Duration <= 0 {
						t.Errorf("%+v", o)
					}
					if !match && o.ErrorKind != rudy.VerificationFailed {
						t.Errorf("ErrorKind %v", o.ErrorKind)
					}
					if strings.Contains(string(marshal(rec.got)), "合成") {
						t.Errorf("觀測含內容：%s", marshal(rec.got))
					}
					if err != nil && strings.Contains(err.Error(), "合成") {
						t.Errorf("錯誤含內容：%v", err)
					}
				})
			}
		}
	}
}

// 用量、拒答與未知結果反映在 run 的觀測。
func TestRunObservedResult(t *testing.T) {
	t.Parallel()
	m := newMock(t, rudy.SourceModel)
	in, out := int64(11), int64(7)
	m.model.Reply(rudytest.ModelReply{Refusal: "拒答", InputTokens: &in, OutputTokens: &out})
	rec := m.observe()
	run(t.Context(), m.source, request("usage"), rudy.RunOptions{})
	if len(rec.got) != 1 {
		t.Fatalf("觀測 %v", rec.operations())
	}
	o := rec.got[0]
	if o.ErrorKind != rudy.InvalidResponse || !o.Failed || o.Usage.InputTokens.Value == nil || *o.Usage.InputTokens.Value != 11 {
		t.Errorf("%+v", o)
	}
	m.Fail(rudytest.Inference, rudytest.Disconnect())
	run(t.Context(), m.source, request("lost"), rudy.RunOptions{})
	if len(rec.got) != 2 || !rec.got[1].OutcomeUnknown || rec.got[1].Status != rudy.StatusUnknown {
		t.Errorf("%+v", rec.got)
	}
}

// 內含請求的重試計入 run。
func TestRunObservedRetries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		kind rudy.SourceKind
		op   rudytest.Operation
		mode int
	}{
		{"查件", rudy.SourceAgent, rudytest.Get, 0},
		{"名片", rudy.SourceAgent, rudytest.Card, 1},
		{"公鑰", rudy.SourceCorgi, rudytest.Keys, 0},
		{"別名", rudy.SourceCorgi, rudytest.GetAgent, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := ready(t, tc.kind, reply{working: 1})
			rec := m.observe()
			m.Fail(tc.op, rudytest.Unavailable())
			res, err := run(t.Context(), m.source, request("retry"), modes[tc.mode].opts)
			completed(t, res, err)
			if len(rec.got) != 1 || rec.got[0].Retries != 1 {
				t.Errorf("%+v", rec.got)
			}
		})
	}
}

// 回呼內另外呼叫 Rudy 時照常各自觀測，其重試不計入 run。
func TestRunObservedNestedCall(t *testing.T) {
	t.Parallel()
	m := ready(t, rudy.SourceAgent, reply{working: 1})
	rec := m.observe()
	client, err := agent.New(m.source)
	if err != nil {
		t.Fatal(err)
	}
	res, err := run(t.Context(), m.source, request("nested"), rudy.RunOptions{
		OnTask: func(ctx context.Context, record rudy.TaskRecord) error {
			m.Fail(rudytest.Get, rudytest.Unavailable())
			_, err := client.CheckStatus(ctx, record)
			return err
		}})
	completed(t, res, err)
	if !slices.Equal(rec.operations(), []string{"check_status", "run"}) {
		t.Fatalf("觀測 %v", rec.operations())
	}
	if rec.got[0].Retries != 1 || rec.got[1].Retries != 0 {
		t.Errorf("重試 %d、%d", rec.got[0].Retries, rec.got[1].Retries)
	}
}

// 設定無效、送件前拒絕與回呼失敗時同樣觀測。
func TestRunObservedFailures(t *testing.T) {
	t.Parallel()
	for _, kind := range kinds {
		source, _, _ := trapped(t, kind)
		source.Version = ""
		rec := &recorder{}
		source.Runtime.Observer = rec
		run(t.Context(), source, request("invalid"), rudy.RunOptions{})
		if len(rec.got) != 1 {
			t.Errorf("%s 觀測 %v", kind, rec.operations())
			continue
		}
		o := rec.got[0]
		if o.Operation != "run" || !o.Failed || o.ErrorKind != rudy.InvalidConfig || o.Status != rudy.StatusNotSent ||
			o.Kind != kind || o.SourceID != source.ID || o.RequestID != "req-invalid" {
			t.Errorf("%+v", o)
		}
	}
	m := ready(t, rudy.SourceAgent, reply{working: 5})
	rec := m.observe()
	run(t.Context(), m.source, request("callback"), rudy.RunOptions{
		OnTask: func(context.Context, rudy.TaskRecord) error { return errors.New("合成回呼錯誤") }})
	if !slices.Equal(rec.operations(), []string{"run"}) || !rec.got[0].Failed || rec.got[0].TaskID != "task-1" {
		t.Errorf("%+v", rec.got)
	}
}

// 來源管理沿用各管道的觀測，每次一筆。模型能力與不支援的試跑不觀測。
func TestManageObserved(t *testing.T) {
	t.Parallel()
	r := runner.Runner{}
	for _, kind := range kinds {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			m := newMock(t, kind)
			rec := m.observe()
			r.CheckConnection(t.Context(), m.source)
			r.Discover(t.Context(), m.source)
			if !slices.Equal(rec.operations(), []string{"check_connection", "discover"}) {
				t.Errorf("觀測 %v", rec.operations())
			}
			before := len(rec.got)
			r.Capabilities(t.Context(), m.source)
			if want := map[bool]int{true: 0, false: 1}[kind == rudy.SourceModel]; len(rec.got)-before != want {
				t.Errorf("Capabilities 觀測 %v", rec.operations()[before:])
			}
			before = len(rec.got)
			r.Probe(t.Context(), m.source)
			if kind == rudy.SourceModel {
				if !slices.Equal(rec.operations()[before:], []string{"probe"}) {
					t.Errorf("Probe 觀測 %v", rec.operations()[before:])
				}
			} else if len(rec.got) != before {
				t.Errorf("不支援的試跑不觀測：%v", rec.operations()[before:])
			}
		})
	}
}
