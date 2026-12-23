package rudy

import (
	"errors"
	"strings"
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

func TestCardTrustValidate(t *testing.T) {
	digest := "sha256:" + strings.Repeat("0a", 32)
	for _, test := range []struct {
		trust CardTrust
		want  error
	}{
		{CardTrust{URL: "https://agent.invalid/card.json", Digest: digest}, nil},
		{CardTrust{URL: "https://other.invalid/card.json"}, EndpointDenied},
		{CardTrust{URL: "https://agent.invalid:8443/card.json"}, EndpointDenied},
		{CardTrust{URL: "card.json"}, InvalidConfig},
		{CardTrust{Digest: digest[7:]}, InvalidConfig},
		{CardTrust{Digest: strings.ToUpper(digest)}, InvalidConfig},
	} {
		s := Source{ID: "synthetic", Version: "1", Kind: SourceAgent, Endpoint: "https://agent.invalid/a2a", CardTrust: test.trust}
		if err := s.Validate(); !errors.Is(err, test.want) {
			t.Errorf("%+v: %v", test.trust, err)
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
