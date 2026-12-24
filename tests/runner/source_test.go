package runner_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/model"
	"github.com/kywk/rudy/rudytest"
)

// A02：只啟用一種管道即可完成，其他已設定的來源零連線、不取憑證。
func TestOnlySelectedSourceIsUsed(t *testing.T) {
	t.Parallel()
	for _, kind := range kinds {
		for _, mode := range modes {
			t.Run(string(kind)+"/"+mode.name, func(t *testing.T) {
				t.Parallel()
				type other struct {
					tr    *trap
					creds *resolver
				}
				var others []other
				for _, k := range kinds {
					if k != kind {
						_, tr, creds := trapped(t, k)
						others = append(others, other{tr, creds})
					}
				}
				m := ready(t, kind)
				res, err := run(t.Context(), m.source, request("only"), mode.opts)
				completed(t, res, err)
				for _, o := range others {
					if o.tr.connections(t) != 0 || o.creds.count() != 0 {
						t.Error("未選用的來源被連線或取了憑證")
					}
				}
			})
		}
	}
}

// 零值 Runner 可並行用於不同來源，不保留前一次的來源或憑證。
func TestRunnerConcurrentSources(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	for _, kind := range kinds {
		for range 2 {
			m := ready(t, kind)
			wg.Go(func() {
				res, err := run(t.Context(), m.source, request("concurrent"), rudy.RunOptions{})
				completed(t, res, err)
				if m.works() != 1 {
					t.Errorf("%s 送件 %d 次", m.source.Kind, m.works())
				}
			})
		}
	}
	wg.Wait()
}

func newError(source rudy.Source) (err error) {
	switch source.Kind {
	case rudy.SourceModel:
		_, err = model.New(source)
	case rudy.SourceAgent:
		_, err = agent.New(source)
	case rudy.SourceCorgi:
		_, err = corgi.New(source)
	default:
		err = rudy.InvalidConfig
	}
	return err
}

// 來源設定無效時同該管道的 New，狀態為 not_sent，不連線、不取憑證。
func TestRunInvalidSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		kind rudy.SourceKind
		edit func(*rudy.Source)
	}{
		{"未知種類", rudy.SourceModel, func(s *rudy.Source) { s.Kind = "other" }},
		{"缺少版本", rudy.SourceModel, func(s *rudy.Source) { s.Version = "" }},
		{"模型缺名稱", rudy.SourceModel, func(s *rudy.Source) { s.Model = "" }},
		{"模型帶回條政策", rudy.SourceModel, func(s *rudy.Source) { s.ReceiptPolicy = rudy.ReceiptRequired }},
		{"Agent 帶模型名稱", rudy.SourceAgent, func(s *rudy.Source) { s.Model = "m" }},
		{"Corgi 缺設定", rudy.SourceCorgi, func(s *rudy.Source) { s.Corgi = nil }},
		{"Corgi 缺憑證參照", rudy.SourceCorgi, func(s *rudy.Source) { s.CredentialRef = "" }},
		{"端點未核准", rudy.SourceAgent, func(s *rudy.Source) { s.Network.PrivateHTTPEndpoints = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source, tr, creds := trapped(t, tc.kind)
			tc.edit(&source)
			want := newError(source)
			if want == nil {
				t.Fatal("案例設定應為無效")
			}
			res, err := run(t.Context(), source, request("bad"), rudy.RunOptions{})
			var kind rudy.ErrorKind
			for _, k := range []rudy.ErrorKind{rudy.InvalidConfig, rudy.EndpointDenied} {
				if isKind(want, k) {
					kind = k
				}
			}
			wantKind(t, err, kind, "")
			if res.Status != rudy.StatusNotSent || res.Task != nil {
				t.Errorf("%+v", res)
			}
			if tr.connections(t) != 0 || creds.count() != 0 {
				t.Error("無效設定不得連線或取憑證")
			}
		})
	}
}

// RemoteDeadline 非零一律拒絕。
func TestRunRemoteDeadline(t *testing.T) {
	t.Parallel()
	for _, kind := range kinds {
		for _, mode := range modes {
			t.Run(string(kind)+"/"+mode.name, func(t *testing.T) {
				t.Parallel()
				source, tr, _ := trapped(t, kind)
				opts := mode.opts
				opts.RemoteDeadline = time.Now().Add(time.Hour)
				res, err := run(t.Context(), source, request("deadline"), opts)
				wantKind(t, err, rudy.UnsupportedCapability, "")
				if res.Status != rudy.StatusNotSent || res.Task != nil {
					t.Errorf("%+v", res)
				}
				if tr.connections(t) != 0 {
					t.Error("不得連線")
				}
			})
		}
	}
}

// OnEvent 非 nil 而來源不支援串流時，不自行降級為一般送件。
func TestRunStreamUnsupported(t *testing.T) {
	t.Parallel()
	for _, kind := range kinds {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			m := newMock(t, kind)
			switch kind {
			case rudy.SourceModel:
				m.source.Capabilities = []rudy.Capability{rudy.CapabilityJSONSchema}
			case rudy.SourceAgent:
				m.withoutStreaming(t)
			case rudy.SourceCorgi:
				m.editCorgiCard(t, noStreaming)
			}
			res, err := run(t.Context(), m.source, request("nostream"), rudy.RunOptions{OnEvent: ignore})
			wantKind(t, err, rudy.UnsupportedCapability, "")
			if res.Status != rudy.StatusNotSent || m.works() != 0 || m.Count(rudytest.Get) != 0 {
				t.Errorf("%+v，送件 %d 次", res, m.works())
			}
		})
	}
}

// 送件不明或被拒時直接回傳，不查回、不重送、不改用其他來源。
func TestRunDoesNotRetryWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		fault  rudytest.Fault
		status rudy.Status
		kind   rudy.ErrorKind
	}{
		{"回應遺失", rudytest.LoseResponse(), rudy.StatusUnknown, rudy.UnknownOutcome},
		{"斷線", rudytest.Disconnect(), rudy.StatusUnknown, rudy.UnknownOutcome},
		{"服務不可用", rudytest.Unavailable(), rudy.StatusUnknown, rudy.Unavailable},
		{"無法解析", rudytest.Malformed(), rudy.StatusUnknown, rudy.UnknownOutcome},
		{"限流", rudytest.RateLimited(0), rudy.StatusRejected, rudy.RateLimited},
		{"無權限", rudytest.Forbidden(), rudy.StatusRejected, rudy.PermissionDenied},
	} {
		for _, kind := range kinds {
			for _, mode := range modes {
				t.Run(tc.name+"/"+string(kind)+"/"+mode.name, func(t *testing.T) {
					t.Parallel()
					m := ready(t, kind)
					op := rudytest.Inference
					if kind != rudy.SourceModel {
						op = map[string]rudytest.Operation{"wait": rudytest.Send, "stream": rudytest.Stream}[mode.name]
					}
					m.Fail(op, tc.fault)
					called := false
					opts := mode.opts
					opts.OnTask = func(context.Context, rudy.TaskRecord) error { called = true; return nil }
					res, err := run(t.Context(), m.source, request("fault"), opts)
					wantKind(t, err, tc.kind, "")
					if res.Status != tc.status || called {
						t.Errorf("Status %q，OnTask %v", res.Status, called)
					}
					if m.works() != 1 || m.Count(rudytest.Get)+m.Count(rudytest.Lookup)+m.Count(rudytest.Subscribe) != 0 {
						t.Errorf("送件 %d 次，查件 %d，查回 %d", m.works(), m.Count(rudytest.Get), m.Count(rudytest.Lookup))
					}
				})
			}
		}
	}
}
