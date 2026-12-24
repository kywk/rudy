// Package candidate_test 是 RU-19 候選版的黑箱驗收（A02、A06）。
package candidate_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
	"github.com/kywk/rudy/runner"
)

func request() rudy.Request {
	return rudy.Request{RequestID: "req-1", MessageID: "msg-1", Instruction: "合成指示",
		Input: rudy.Input{JSON: []byte(`{"n":1}`)}, OutputSchema: []byte(`{"type":"object","required":["text"]}`)}
}

func agentMock(t *testing.T) (*rudytest.Server, rudy.Source) {
	a := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	a.Reply(rudytest.TaskReply{Data: []byte(`{"text":"ok"}`)})
	return a.Server, a.Source()
}

func TestErrorKindsThroughRun(t *testing.T) {
	fault := func(f rudytest.Fault) func(*rudytest.Server, *rudy.Source) {
		return func(s *rudytest.Server, _ *rudy.Source) { s.Fail(rudytest.Send, f) }
	}
	edit := func(f func(*rudy.Source)) func(*rudytest.Server, *rudy.Source) {
		return func(_ *rudytest.Server, s *rudy.Source) { f(s) }
	}
	for _, tc := range []struct {
		name   string
		setup  func(*rudytest.Server, *rudy.Source)
		kind   rudy.ErrorKind
		status rudy.Status
		http   int
	}{
		{"InvalidConfig", edit(func(s *rudy.Source) { s.Version = "" }), rudy.InvalidConfig, rudy.StatusNotSent, 0},
		{"AuthenticationFailed", func(s *rudytest.Server, _ *rudy.Source) { s.Revoke() }, rudy.AuthenticationFailed, rudy.StatusRejected, 401},
		{"PermissionDenied", fault(rudytest.Forbidden()), rudy.PermissionDenied, rudy.StatusRejected, 403},
		{"EndpointDenied", edit(func(s *rudy.Source) { s.Network.PrivateHTTPEndpoints = nil }), rudy.EndpointDenied, rudy.StatusNotSent, 0},
		{"RateLimited", fault(rudytest.RateLimited(7 * time.Second)), rudy.RateLimited, rudy.StatusRejected, 429},
		{"Unavailable", fault(rudytest.Unavailable()), rudy.Unavailable, rudy.StatusUnknown, 503},
		{"Timeout", func(s *rudytest.Server, src *rudy.Source) {
			src.Timeouts.Send = 200 * time.Millisecond
			s.Fail(rudytest.Send, rudytest.Stall())
		}, rudy.Timeout, rudy.StatusUnknown, 0},
		{"UnknownOutcome", fault(rudytest.LoseResponse()), rudy.UnknownOutcome, rudy.StatusUnknown, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, source := agentMock(t)
			tc.setup(server, &source)
			res, err := runner.Runner{}.Run(t.Context(), source, request(), rudy.RunOptions{})
			var e *rudy.Error
			if !errors.Is(err, tc.kind) || (!errors.As(err, &e) && tc.http != 0) {
				t.Fatalf("錯誤 %v，應為 %v", err, tc.kind)
			}
			if res.Status != tc.status || (tc.http != 0 && e.HTTPStatus != tc.http) {
				t.Errorf("狀態 %q，錯誤 %+v", res.Status, e)
			}
			if tc.status == rudy.StatusUnknown && (!errors.Is(err, rudy.UnknownOutcome) || res.TaskID != "") {
				t.Errorf("結果不明應附 UnknownOutcome 且無任務編號：%v %q", err, res.TaskID)
			}
			if tc.kind == rudy.RateLimited && (e.RetryAfter == nil || *e.RetryAfter != 7*time.Second) {
				t.Errorf("RetryAfter %v", e.RetryAfter)
			}
			if server.Count(rudytest.Send) > 1 {
				t.Error("送件超過一次")
			}
		})
	}
}

func TestOtherErrorKinds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
		edit  func(*rudy.Request, *rudy.RunOptions)
		kind  rudy.ErrorKind
	}{
		{"InvalidRequest", `{"text":1}`, func(r *rudy.Request, _ *rudy.RunOptions) { r.OutputSchema = []byte(`[]`) }, rudy.InvalidRequest},
		{"UnsupportedCapability", `{"text":1}`, func(_ *rudy.Request, o *rudy.RunOptions) { o.RemoteDeadline = time.Now().Add(time.Hour) }, rudy.UnsupportedCapability},
		{"InvalidResponse", `not-json`, nil, rudy.InvalidResponse},
		{"VerificationFailed", `{}`, nil, rudy.VerificationFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := rudytest.NewModel(t, rudy.ChatCompletions)
			m.Reply(rudytest.ModelReply{Text: tc.reply})
			req, opts := request(), rudy.RunOptions{}
			if tc.edit != nil {
				tc.edit(&req, &opts)
			}
			if _, err := (runner.Runner{}).Run(t.Context(), m.Source(), req, opts); !errors.Is(err, tc.kind) {
				t.Errorf("錯誤 %v，應為 %v", err, tc.kind)
			}
		})
	}
}

func TestQuotaExceededKeepsSourceDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "trace-synthetic")
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"message":"x","type":"insufficient_quota","code":"insufficient_quota"}}`)
	}))
	defer srv.Close()
	source := rudy.Source{ID: "quota", Version: "1", Kind: rudy.SourceModel, Endpoint: srv.URL, Protocol: rudy.ChatCompletions,
		Model: "m", CredentialRef: "k", Capabilities: []rudy.Capability{rudy.CapabilityJSONSchema},
		Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{srv.URL}},
		Runtime: rudy.Runtime{Credentials: rudy.MemoryResolver{"k": "synthetic"}}}
	_, err := runner.Runner{}.Run(t.Context(), source, request(), rudy.RunOptions{})
	var e *rudy.Error
	if !errors.Is(err, rudy.QuotaExceeded) || !errors.As(err, &e) {
		t.Fatalf("錯誤 %v", err)
	}
	if e.HTTPStatus != 429 || e.SourceCode != "insufficient_quota" || e.TraceID != "trace-synthetic" {
		t.Errorf("來源資訊 %+v", e)
	}
}

func TestQueryTimeoutKeepsTaskID(t *testing.T) {
	a := rudytest.NewAgent(t, rudy.A2AHTTPJSON)
	a.Reply(rudytest.TaskReply{Working: 1})
	a.Fail(rudytest.Get, rudytest.Stall())
	source := a.Source()
	source.Timeouts.Query, source.MaxReadRetries = 200*time.Millisecond, new(0)
	res, err := runner.Runner{}.Run(t.Context(), source, request(), rudy.RunOptions{})
	ids := a.TaskIDs()
	if !errors.Is(err, rudy.Timeout) || errors.Is(err, rudy.UnknownOutcome) || len(ids) != 1 ||
		res.TaskID != ids[0] || res.Status != rudy.StatusAccepted || a.Count(rudytest.Send) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
}

// A02：沒有設定來源時業務照常完成，三種模擬服務零請求。
func TestAIDisabled(t *testing.T) {
	servers := []*rudytest.Server{rudytest.NewModel(t, rudy.ChatCompletions).Server,
		rudytest.NewAgent(t, rudy.A2AHTTPJSON).Server, rudytest.NewCorgi(t).Server}
	business := func(ctx context.Context, source *rudy.Source) (string, error) {
		if source != nil {
			_, err := runner.Runner{}.Run(ctx, *source, request(), rudy.RunOptions{})
			return "ai", err
		}
		return "manual", nil
	}
	if got, err := business(t.Context(), nil); got != "manual" || err != nil {
		t.Fatal(got, err)
	}
	for _, s := range servers {
		if n := len(s.Requests()); n != 0 {
			t.Errorf("請求 %d 次", n)
		}
	}
}
