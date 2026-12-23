package rudy

import (
	"errors"
	"testing"
)

func TestSourceValidate(t *testing.T) {
	base := Source{ID: "synthetic", Version: "1", Kind: SourceAgent, Endpoint: "https://agent.invalid", CredentialRef: "unresolved"}
	model := base
	model.Kind, model.Model, model.Protocol = SourceModel, "sample", Responses
	gateway := base
	gateway.Kind, gateway.Corgi = SourceCorgi, &CorgiConfig{Alias: "sample", ProjectID: "existing"}
	for _, s := range []Source{base, model, gateway} {
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	model.Protocol = A2AJSONRPC
	gateway.Corgi.ParentProjectID = "mixed"
	base.Network.Headers = map[string][]string{"Authorization": {"forbidden"}}
	for _, s := range []Source{base, model, gateway} {
		if !errors.Is(s.Validate(), InvalidConfig) {
			t.Fatal("accepted invalid configuration")
		}
	}
}

func TestResolvers(t *testing.T) {
	t.Setenv("RUDY_SYNTHETIC", "sample")
	for _, r := range []CredentialResolver{EnvResolver{}, MemoryResolver{"RUDY_SYNTHETIC": "sample"}} {
		if v, err := r.Resolve(t.Context(), "RUDY_SYNTHETIC"); err != nil || v != "sample" {
			t.Fatal("lookup failed")
		}
		if _, err := r.Resolve(t.Context(), ""); !errors.Is(err, AuthenticationFailed) {
			t.Fatal("missing reference")
		}
	}
}
