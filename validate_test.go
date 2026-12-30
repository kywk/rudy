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

// 每種設定錯誤都指出欄位，且不帶入設定值。
func TestValidateReasons(t *testing.T) {
	const secret = "synthetic-secret"
	negative := -1
	for _, test := range []struct {
		field string
		kind  ErrorKind
		edit  func(*Source)
	}{
		{"ID", InvalidConfig, func(s *Source) { s.ID = "" }},
		{"ID", InvalidConfig, func(s *Source) { s.ID = " " + secret }},
		{"Version", InvalidConfig, func(s *Source) { s.Version = "" }},
		{"Kind", InvalidConfig, func(s *Source) { s.Kind = secret }},
		{"MaxReadRetries", InvalidConfig, func(s *Source) { s.MaxReadRetries = &negative }},
		{"Timeouts.StreamIdle", InvalidConfig, func(s *Source) { s.Timeouts.StreamIdle = -1 }},
		{"ReceiptPolicy", InvalidConfig, func(s *Source) { s.ReceiptPolicy = secret }},
		{"Protocol", InvalidConfig, func(s *Source) { s.Protocol = Responses }},
		{"Model", InvalidConfig, func(s *Source) { s.Model = secret }},
		{"Capabilities", InvalidConfig, func(s *Source) { s.Capabilities = []Capability{secret} }},
		{"Corgi", InvalidConfig, func(s *Source) { s.Corgi = &CorgiConfig{Alias: secret} }},
		{"Model", InvalidConfig, func(s *Source) { s.Kind = SourceModel }},
		{"Protocol", InvalidConfig, func(s *Source) { s.Kind, s.Model = SourceModel, secret }},
		{"Capabilities", InvalidConfig, func(s *Source) {
			s.Kind, s.Model, s.Protocol, s.Capabilities = SourceModel, secret, Responses, []Capability{secret}
		}},
		{"ReceiptPolicy", InvalidConfig, func(s *Source) {
			s.Kind, s.Model, s.Protocol, s.ReceiptPolicy = SourceModel, secret, Responses, ReceiptRequired
		}},
		{"CardTrust", InvalidConfig, func(s *Source) { s.Kind, s.CardTrust.SigningKeyRef = SourceModel, secret }},
		{"Corgi", InvalidConfig, func(s *Source) { s.Kind = SourceCorgi }},
		{"Protocol", InvalidConfig, func(s *Source) {
			s.Kind, s.Corgi, s.Protocol = SourceCorgi, &CorgiConfig{Alias: secret}, A2AHTTPJSON
		}},
		{"Corgi.Alias", InvalidConfig, func(s *Source) { s.Kind, s.Corgi = SourceCorgi, &CorgiConfig{ProjectID: secret} }},
		{"Corgi.ProjectID", InvalidConfig, func(s *Source) {
			s.Kind, s.Corgi = SourceCorgi, &CorgiConfig{Alias: secret, ProjectID: secret + " "}
		}},
		{"ProjectID", InvalidConfig, func(s *Source) { s.Kind, s.Corgi = SourceCorgi, &CorgiConfig{Alias: secret} }},
		{"Endpoint", InvalidConfig, func(s *Source) { s.Endpoint = "ftp://" + secret }},
		{"Endpoint", EndpointDenied, func(s *Source) { s.Endpoint = "http://" + secret }},
		{"Network.Allowlist", InvalidConfig, func(s *Source) { s.Network.Allowlist = []string{secret + "/"} }},
		{"Network.PrivateHTTPEndpoints", InvalidConfig, func(s *Source) { s.Network.PrivateHTTPEndpoints = []string{"https://" + secret} }},
		{"Network.ProxyURL", InvalidConfig, func(s *Source) { s.Network.ProxyURL = "https://" + secret + "/path" }},
		{"Network.ProxyURL", EndpointDenied, func(s *Source) { s.Network.ProxyURL = "http://" + secret }},
		{"Network.PinnedAddress", InvalidConfig, func(s *Source) { s.Network.PinnedAddress = secret }},
		{"Network.PinnedAddress", EndpointDenied, func(s *Source) { s.Network.PinnedAddress = "10.0.0.1" }},
		{"Network.MaxResponseBytes", InvalidConfig, func(s *Source) { s.Network.MaxResponseBytes = -2 }},
		{"APIKeyHeader", InvalidConfig, func(s *Source) { s.APIKeyHeader = secret }},
		{"APIKeyHeader", InvalidConfig, func(s *Source) { s.CredentialRef, s.APIKeyHeader = secret, "Cookie" }},
		{"Network.Headers", InvalidConfig, func(s *Source) { s.Network.Headers = http.Header{"X-Token": {secret}} }},
		{"Network.Headers", InvalidConfig, func(s *Source) { s.Network.Headers = http.Header{"X-Team": {secret + "\n"}} }},
		{"CardTrust.Digest", InvalidConfig, func(s *Source) { s.CardTrust.Digest = secret }},
		{"CardTrust.URL", InvalidConfig, func(s *Source) { s.CardTrust.URL = secret }},
		{"CardTrust.URL", EndpointDenied, func(s *Source) { s.CardTrust.URL = "https://" + secret }},
	} {
		s := Source{ID: "synthetic", Version: "1", Kind: SourceAgent, Endpoint: "https://agent.invalid"}
		test.edit(&s)
		err := s.Validate()
		var detail *Error
		if !errors.As(err, &detail) || !errors.Is(err, test.kind) {
			t.Errorf("%s：%v", test.field, err)
			continue
		}
		if !strings.Contains(detail.Reason, test.field) || strings.Contains(detail.Reason+err.Error(), secret) {
			t.Errorf("%s：Reason = %q", test.field, detail.Reason)
		}
	}
}
