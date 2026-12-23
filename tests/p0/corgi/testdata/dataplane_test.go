package a2a

import (
	"context"
	"errors"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/whippet/corgi/internal/billing"
	"github.com/whippet/corgi/internal/catalog"
	"github.com/whippet/corgi/internal/identity"
	"github.com/whippet/corgi/internal/protocol"
)

type pausedCatalog struct{}

func (pausedCatalog) ListAvailableAgents(context.Context, catalog.Access, string, string) ([]catalog.AvailableAgent, string, error) {
	return []catalog.AvailableAgent{{Alias: "notes", Status: "paused"}}, "", nil
}

func TestRudyPaused(t *testing.T) {
	repo := &seam3Repo{route: Route{Publication: protocol.Publication{Alias: "notes", Cancel: true}}}
	repo.SetTask(protocol.Task{ID: "job", Alias: "notes", Status: "running"})
	d := Dispatcher{Catalog: pausedCatalog{}, Open: func(context.Context, Caller) (Repository, error) { return repo, nil }}
	ctx := t.Context()
	s, err := d.Session(ctx, Caller{ProjectGrant: identity.ProjectGrant{WorkspaceID: "w", ProjectID: "p", ClientID: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Service.Resolve(ctx, protocol.Target{Alias: "notes", Action: "invoke"}); !errors.Is(err, protocol.ErrDenied) {
		t.Fatal("暫停仍允許派工", err)
	}
	if task, err := s.Service.Get(ctx, "notes", "job", false); err != nil || task.ID != "job" {
		t.Fatal("無法查舊件", err)
	}
	p, err := s.Service.Resolve(ctx, protocol.Target{Alias: "notes", Action: "cancel", TaskID: "job"})
	if err != nil || !p.Cancel {
		t.Fatal("無法解析原件取消權", err)
	}
}

// Gateway 可以記帳，但協商回條後的下游 Task 不保證帶用量。
func TestRudyUsage(t *testing.T) {
	ctx := t.Context()
	out := &sdk.Task{Metadata: map[string]any{billing.UsageExtURI: map[string]any{"inputTokens": 10, "estimatedCost": "0.1", "currency": "USD"}}}
	if r, ok, err := billing.ParseUsageExtension(out.Metadata); err != nil || !ok || r.InputTokens != 10 {
		t.Fatal(err)
	}
	repo := new(seam3Repo)
	h := handler{extensions: map[string]bool{ReceiptURI: true}, evidence: repo.Evidence}
	if err := h.attach(ctx, protocol.Task{ID: "job"}, out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out.Metadata[billing.UsageExtURI]; ok {
		t.Fatal("請重核下游用量保留行為")
	}
}
