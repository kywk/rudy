package rudy

import (
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/kywk/rudy/internal/transport/policy"
)

// Validate 僅檢查設定，不查 DNS、不取得憑證。Runtime 可在載入設定後注入。
func (s Source) Validate() error {
	for _, v := range []string{s.ID, s.Version, s.Model, s.CredentialRef, s.CardTrust.SigningKeyRef, s.CardTrust.Digest, s.CardTrust.URL} {
		if strings.TrimSpace(v) != v {
			return InvalidConfig
		}
	}
	if s.ID == "" || s.Version == "" || s.MaxReadRetries != nil && *s.MaxReadRetries < 0 {
		return InvalidConfig
	}
	t := s.Timeouts
	for _, d := range []time.Duration{t.Connect, t.Discover, t.Query, t.Inference, t.Send, t.StreamIdle, t.Wait} {
		if d < 0 {
			return InvalidConfig
		}
	}
	switch s.ReceiptPolicy {
	case "", ReceiptRequired, ReceiptIfPresent, ReceiptDisabled:
	default:
		return InvalidConfig
	}
	if s.Kind != SourceAgent && s.CardTrust != (CardTrust{}) || s.Kind != SourceCorgi && s.Corgi != nil || s.Kind != SourceModel && (s.Model != "" || len(s.Capabilities) != 0) {
		return InvalidConfig
	}
	for _, c := range s.Capabilities {
		switch c {
		case CapabilityStreaming, CapabilityTools, CapabilityImageInput, CapabilityFileInput, CapabilityJSONSchema, CapabilityJSONObject:
		default:
			return InvalidConfig
		}
	}
	switch s.Kind {
	case SourceModel:
		if s.Model == "" || s.Protocol != ChatCompletions && s.Protocol != Responses || s.ReceiptPolicy != "" {
			return InvalidConfig
		}
	case SourceAgent:
		if s.Protocol != "" && s.Protocol != A2AHTTPJSON && s.Protocol != A2AJSONRPC {
			return InvalidConfig
		}
	case SourceCorgi:
		c := s.Corgi
		if c == nil || s.Protocol != "" || c.Alias == "" {
			return InvalidConfig
		}
		for _, v := range []string{c.ProjectID, c.ParentProjectID, c.ExternalProjectID, c.Alias} {
			if strings.TrimSpace(v) != v {
				return InvalidConfig
			}
		}
		if c.ProjectID == "" {
			if c.ParentProjectID == "" || c.ExternalProjectID == "" {
				return InvalidConfig
			}
		} else if c.ParentProjectID != "" || c.ExternalProjectID != "" {
			return InvalidConfig
		}
	default:
		return InvalidConfig
	}
	if err := s.validateNetwork(); err != nil {
		return err
	}
	return s.validateCard()
}

// 名片只能取自核准端點的同一來源，避免把憑證送往其他主機。
func (s Source) validateCard() error {
	t := s.CardTrust
	if t.Digest != "" {
		sum, ok := strings.CutPrefix(t.Digest, "sha256:")
		if !ok || len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			return InvalidConfig
		}
	}
	if t.URL == "" {
		return nil
	}
	u, endpoint := policy.URL(t.URL), policy.URL(s.Endpoint)
	if u == nil {
		return InvalidConfig
	}
	if u.Scheme != endpoint.Scheme || !strings.EqualFold(u.Host, endpoint.Host) || !policy.Approved(u, s.Network.PrivateHTTPEndpoints, s.Network.Allowlist) {
		return EndpointDenied
	}
	return nil
}

func (s Source) validateNetwork() error {
	n := s.Network
	if n.MaxResponseBytes < 0 {
		return InvalidConfig
	}
	for _, entry := range n.Allowlist {
		if _, err := netip.ParsePrefix(entry); err != nil && !policy.Host(entry) {
			return InvalidConfig
		}
	}
	for _, raw := range n.PrivateHTTPEndpoints {
		u := policy.URL(raw)
		if u == nil || u.Scheme != "http" {
			return InvalidConfig
		}
	}
	for i, raw := range []string{s.Endpoint, n.ProxyURL} {
		proxy := i == 1
		if raw == "" && proxy {
			continue
		}
		u := policy.URL(raw)
		if u == nil || proxy && u.Path != "" && u.Path != "/" {
			return InvalidConfig
		}
		if !policy.Approved(u, n.PrivateHTTPEndpoints, n.Allowlist) {
			return EndpointDenied
		}
	}
	if n.PinnedAddress != "" {
		ip, err := netip.ParseAddr(n.PinnedAddress)
		if err != nil || ip.Zone() != "" {
			return InvalidConfig
		}
		u := policy.URL(s.Endpoint)
		literal, err := netip.ParseAddr(u.Hostname())
		if err == nil && literal.Unmap() != ip.Unmap() || !policy.Address(u, ip, n.Allowlist) {
			return EndpointDenied
		}
	}
	if s.APIKeyHeader != "" && (s.CredentialRef == "" || !policy.Header(s.APIKeyHeader, true)) {
		return InvalidConfig
	}
	seen := map[string]bool{}
	for name, values := range n.Headers {
		key := http.CanonicalHeaderKey(name)
		if seen[key] || !policy.Header(name, false) || strings.EqualFold(name, s.APIKeyHeader) {
			return InvalidConfig
		}
		seen[key] = true
		for _, v := range values {
			if !policy.Value(v) {
				return InvalidConfig
			}
		}
	}
	if s.Runtime.Transport != nil {
		if tr, ok := s.Runtime.Transport.(*http.Transport); !ok || tr == nil {
			return InvalidConfig
		}
	}
	return nil
}
