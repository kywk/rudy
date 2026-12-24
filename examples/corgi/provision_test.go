package corgi_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	example "github.com/kywk/rudy/examples/corgi"
	"github.com/kywk/rudy/rudytest"
)

type store struct{ linked []corgi.Subproject }

func (*store) Intent(context.Context) (corgi.SubprojectRequest, error) {
	return corgi.SubprojectRequest{Name: "工作區", IdempotencyKey: "intent-1"}, nil
}

func (s *store) Link(_ context.Context, sub corgi.Subproject) error {
	s.linked = append(s.linked, sub)
	return nil
}

// 建立回應遺失時查回原子專案，再次呼叫也不另建。
func TestPrepare(t *testing.T) {
	server := rudytest.NewCorgi(t)
	server.Fail(rudytest.CreateSubproject, rudytest.LoseResponse())
	source := server.Source()
	source.Corgi = &rudy.CorgiConfig{ParentProjectID: "project-1", ExternalProjectID: "ws-1", Alias: "summary"}
	client, err := corgi.New(source)
	if err != nil {
		t.Fatal(err)
	}
	s := new(store)
	for range 2 {
		got, err := example.Prepare(t.Context(), client, s)
		if err != nil || got.Target.ProjectID != "project-2" || !got.Card.Receipt || !got.Card.Recovery || !got.Card.Streaming {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if server.Count(rudytest.CreateSubproject) != 1 || len(server.Subprojects()) != 1 || s.linked[0].ID != "project-2" {
		t.Fatal(server.Subprojects(), s.linked)
	}
	server.SetCard(rudytest.CardTampered)
	if _, err := client.Resolve(t.Context()); !errors.Is(err, rudy.VerificationFailed) {
		t.Fatal(err)
	}
	server.Pause()
	var detail *rudy.Error
	if _, err := client.Resolve(t.Context()); !errors.As(err, &detail) || detail.SourceCode != corgi.CodeAgentPaused {
		t.Fatal(err)
	}
}
