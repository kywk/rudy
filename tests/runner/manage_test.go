package runner_test

import (
	"slices"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
	"github.com/kywk/rudy/runner"
)

// noWork 核對管理操作沒有推論、派工或建案。
func noWork(t *testing.T, m *mock) {
	t.Helper()
	if m.works() != 0 || m.Count(rudytest.CreateSubproject) != 0 {
		t.Errorf("送件 %d 次，建案 %d 次", m.works(), m.Count(rudytest.CreateSubproject))
	}
}

func TestCheckConnectionAndDiscover(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind  rudy.SourceKind
		op    rudytest.Operation
		found runner.Candidate
	}{
		{rudy.SourceModel, rudytest.Models, runner.Candidate{ID: "rudytest-model", Available: true}},
		{rudy.SourceAgent, rudytest.Card, runner.Candidate{ID: "rudytest-agent", Available: true}},
		{rudy.SourceCorgi, rudytest.ListAgents, runner.Candidate{ID: "summary", Status: "available", Available: true}},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			t.Parallel()
			m := newMock(t, tc.kind)
			if err := (runner.Runner{}).CheckConnection(t.Context(), m.source); err != nil || m.Count(tc.op) != 1 {
				t.Errorf("CheckConnection：%v，%s %d 次", err, tc.op, m.Count(tc.op))
			}
			got, err := runner.Runner{}.Discover(t.Context(), m.source)
			if err != nil || !slices.Equal(got, []runner.Candidate{tc.found}) {
				t.Errorf("Discover：%+v, %v", got, err)
			}
			noWork(t, m)

			m.Revoke()
			wantKind(t, runner.Runner{}.CheckConnection(t.Context(), m.source), rudy.AuthenticationFailed, "")
			got, err = runner.Runner{}.Discover(t.Context(), m.source)
			wantKind(t, err, rudy.AuthenticationFailed, "")
			if got != nil {
				t.Errorf("失敗時應回傳 nil：%+v", got)
			}
		})
	}
}

// Corgi 每個別名一筆，Status 為原文，只有 available 可接新工作。
func TestDiscoverCorgiStatus(t *testing.T) {
	t.Parallel()
	m := newMock(t, rudy.SourceCorgi)
	m.intercept(t, func(c *call) {
		if !c.is("/agents") {
			c.pass()
			return
		}
		c.send(200, `{"items":[{"alias":"a","status":"paused"},{"alias":"b","status":"available"},{"alias":"c","status":"Available"}]}`)
	})
	got, err := runner.Runner{}.Discover(t.Context(), m.source)
	want := []runner.Candidate{{ID: "a", Status: "paused"}, {ID: "b", Status: "available", Available: true}, {ID: "c", Status: "Available"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
}

// 子專案尚未建立時，管理操作不代為建立。
func TestManageDoesNotCreateSubproject(t *testing.T) {
	t.Parallel()
	m := newMock(t, rudy.SourceCorgi)
	m.source.Corgi = &rudy.CorgiConfig{ParentProjectID: "project-1", ExternalProjectID: "workspace-7", Alias: "summary"}
	r := runner.Runner{}
	if err := r.CheckConnection(t.Context(), m.source); err != nil {
		t.Error(err)
	}
	agents, err := r.Discover(t.Context(), m.source)
	wantKind(t, err, rudy.InvalidRequest, "subproject_not_found")
	caps, capErr := r.Capabilities(t.Context(), m.source)
	wantKind(t, capErr, rudy.InvalidRequest, "subproject_not_found")
	if agents != nil || caps != nil {
		t.Error("失敗時應回傳 nil")
	}
	noWork(t, m)
}

func TestCapabilities(t *testing.T) {
	t.Parallel()
	streaming := []rudy.Capability{rudy.CapabilityStreaming}
	declared := []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityTools, rudy.CapabilityJSONSchema}
	for _, tc := range []struct {
		name  string
		kind  rudy.SourceKind
		setup func(*testing.T, *mock)
		want  []rudy.Capability
		kind2 rudy.ErrorKind
	}{
		{"模型為宣告內容", rudy.SourceModel, nil, declared, 0},
		{"Agent 串流", rudy.SourceAgent, nil, streaming, 0},
		{"Agent 不串流", rudy.SourceAgent, func(t *testing.T, m *mock) { m.withoutStreaming(t) }, nil, 0},
		{"Agent 名片取不到", rudy.SourceAgent, func(_ *testing.T, m *mock) { m.Fail(rudytest.Card, rudytest.Forbidden()) }, nil, rudy.PermissionDenied},
		{"Corgi 串流", rudy.SourceCorgi, nil, streaming, 0},
		{"Corgi 不串流", rudy.SourceCorgi, func(t *testing.T, m *mock) {
			m.editCorgiCard(t, func(c *sdk.AgentCard) { noStreaming(c) })
		}, nil, 0},
		{"Corgi 名片遭竄改", rudy.SourceCorgi, func(_ *testing.T, m *mock) { m.corgi.SetCard(rudytest.CardTampered) }, nil, rudy.VerificationFailed},
		{"Corgi 別名暫停", rudy.SourceCorgi, func(_ *testing.T, m *mock) { m.corgi.Pause() }, nil, rudy.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMock(t, tc.kind)
			if tc.setup != nil {
				tc.setup(t, m)
			}
			got, err := runner.Runner{}.Capabilities(t.Context(), m.source)
			if tc.kind2 == 0 && err != nil {
				t.Fatal(err)
			}
			if tc.kind2 != 0 {
				wantKind(t, err, tc.kind2, "")
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%v，應為 %v", got, tc.want)
			}
			if tc.kind == rudy.SourceModel && len(m.Requests()) != 0 {
				t.Error("模型能力不連線")
			}
			noWork(t, m)
		})
	}
}

// 試跑只支援模型，Agent 與 Corgi 零連線。
func TestProbe(t *testing.T) {
	t.Parallel()
	for _, kind := range []rudy.SourceKind{rudy.SourceAgent, rudy.SourceCorgi} {
		source, tr, creds := trapped(t, kind)
		res, err := runner.Runner{}.Probe(t.Context(), source)
		wantKind(t, err, rudy.UnsupportedCapability, "")
		if res.Status != rudy.StatusNotSent || tr.connections(t) != 0 || creds.count() != 0 {
			t.Errorf("%s：%+v", kind, res)
		}
	}
	for _, tc := range []struct {
		name   string
		fault  []rudytest.Fault
		status rudy.Status
	}{
		{"成功", nil, rudy.StatusCompleted},
		{"被拒", []rudytest.Fault{rudytest.Forbidden()}, rudy.StatusRejected},
		{"不明", []rudytest.Fault{rudytest.Disconnect()}, rudy.StatusUnknown},
	} {
		m := newMock(t, rudy.SourceModel)
		m.Fail(rudytest.Inference, tc.fault...)
		res, err := runner.Runner{}.Probe(t.Context(), m.source)
		if res.Status != tc.status || (err != nil) != (tc.fault != nil) || m.Count(rudytest.Inference) != 1 {
			t.Errorf("%s：%+v, %v", tc.name, res, err)
		}
	}
}

// 設定無效時，各管理操作回傳同 New 的錯誤與空白結果。
func TestManageInvalidSource(t *testing.T) {
	t.Parallel()
	for _, kind := range kinds {
		source, tr, creds := trapped(t, kind)
		source.Version = ""
		r := runner.Runner{}
		wantKind(t, r.CheckConnection(t.Context(), source), rudy.InvalidConfig, "")
		agents, err := r.Discover(t.Context(), source)
		wantKind(t, err, rudy.InvalidConfig, "")
		caps, err := r.Capabilities(t.Context(), source)
		wantKind(t, err, rudy.InvalidConfig, "")
		res, err := r.Probe(t.Context(), source)
		wantKind(t, err, rudy.InvalidConfig, "")
		if agents != nil || caps != nil || res.Status != rudy.StatusNotSent {
			t.Errorf("%s：%v %v %q", kind, agents, caps, res.Status)
		}
		if tr.connections(t) != 0 || creds.count() != 0 {
			t.Error("不得連線或取憑證")
		}
	}
}
