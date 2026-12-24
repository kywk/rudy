package rudy

import (
	"errors"
	"math"
	"net/http"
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

func TestPinnedAddressValidate(t *testing.T) {
	for _, test := range []struct {
		endpoint, pin string
		allow         []string
		want          error
	}{
		{"https://agent.invalid", "8.8.8.8", nil, nil},
		{"https://8.8.8.8", "::ffff:8.8.8.8", nil, nil},
		{"https://agent.invalid", "10.1.2.3", []string{"10.1.2.3"}, nil},
		{"https://agent.invalid", "10.1.2.3", nil, EndpointDenied},
		{"https://8.8.8.8", "8.8.4.4", nil, EndpointDenied},
		{"https://agent.invalid", "169.254.169.254", []string{"agent.invalid"}, EndpointDenied},
		{"https://localhost", "8.8.8.8", []string{"localhost"}, EndpointDenied},
		{"https://agent.invalid", "agent.invalid", nil, InvalidConfig},
		{"https://agent.invalid", "8.8.8.0/24", nil, InvalidConfig},
		{"https://agent.invalid", "fe80::1%en0", nil, InvalidConfig},
	} {
		s := Source{ID: "synthetic", Version: "1", Kind: SourceAgent, Endpoint: test.endpoint,
			Network: NetworkPolicy{PinnedAddress: test.pin, Allowlist: test.allow}}
		if err := s.Validate(); !errors.Is(err, test.want) {
			t.Errorf("%s %s: %v", test.endpoint, test.pin, err)
		}
	}
}

// 只有 -1 表示不限制。型別為 nil 的傳輸等同未設定。
func TestNetworkLimitValidate(t *testing.T) {
	for limit, want := range map[int64]error{0: nil, 1: nil, -1: nil, -2: InvalidConfig, math.MinInt64: InvalidConfig} {
		s := Source{ID: "synthetic", Version: "1", Kind: SourceAgent, Endpoint: "https://agent.invalid", Network: NetworkPolicy{MaxResponseBytes: limit}}
		s.Runtime.Transport = (*http.Transport)(nil)
		if err := s.Validate(); !errors.Is(err, want) {
			t.Errorf("%d: %v", limit, err)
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
