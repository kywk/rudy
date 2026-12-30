package rudy

import (
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/kywk/rudy/internal/transport/policy"
)

// Validate 僅檢查設定，不查 DNS、不取得憑證。Runtime 可在載入設定後注入。
// 錯誤可用 errors.As 取得 *Error，Reason 說明不符的欄位，不含設定值。
func (s Source) Validate() error {
	if err := s.validateCommon(); err != nil {
		return err
	}
	var err error
	switch s.Kind {
	case SourceModel:
		err = s.validateModel()
	case SourceAgent:
		if s.Protocol != "" && s.Protocol != A2AHTTPJSON && s.Protocol != A2AJSONRPC {
			err = misconfigured("Protocol must be empty or an A2A protocol for agent sources")
		}
	case SourceCorgi:
		err = s.validateCorgi()
	default:
		err = misconfigured("Kind is unknown")
	}
	if err != nil {
		return err
	}
	if err := s.validateNetwork(); err != nil {
		return err
	}
	return s.validateCard()
}

// misconfigured 與 denied 的 reason 只能使用固定文字，不得帶入設定值。
func misconfigured(reason string) error { return &Error{Kind: InvalidConfig, Reason: reason} }

func denied(reason string) error { return &Error{Kind: EndpointDenied, Reason: reason} }

// field 是要核對的字串欄位。
type field struct{ name, value string }

func untrimmed(fields ...field) error {
	for _, f := range fields {
		if strings.TrimSpace(f.value) != f.value {
			return misconfigured(f.name + " has surrounding whitespace")
		}
	}
	return nil
}

// validateCommon 核對各來源共用的欄位，以及欄位是否適用於該種類。
func (s Source) validateCommon() error {
	if err := untrimmed(field{"ID", s.ID}, field{"Version", s.Version}, field{"Model", s.Model}, field{"CredentialRef", s.CredentialRef},
		field{"CardTrust.SigningKeyRef", s.CardTrust.SigningKeyRef}, field{"CardTrust.Digest", s.CardTrust.Digest}, field{"CardTrust.URL", s.CardTrust.URL}); err != nil {
		return err
	}
	switch {
	case s.ID == "":
		return misconfigured("ID is required")
	case s.Version == "":
		return misconfigured("Version is required")
	case s.MaxReadRetries != nil && *s.MaxReadRetries < 0:
		return misconfigured("MaxReadRetries is negative")
	}
	t := s.Timeouts
	for _, d := range []struct {
		name  string
		value time.Duration
	}{{"Connect", t.Connect}, {"Discover", t.Discover}, {"Query", t.Query}, {"Inference", t.Inference}, {"Send", t.Send}, {"StreamIdle", t.StreamIdle}, {"Wait", t.Wait}} {
		if d.value < 0 {
			return misconfigured("Timeouts." + d.name + " is negative")
		}
	}
	switch s.ReceiptPolicy {
	case "", ReceiptRequired, ReceiptIfPresent, ReceiptDisabled:
	default:
		return misconfigured("ReceiptPolicy is unknown")
	}
	switch {
	case s.Kind != SourceAgent && s.CardTrust != (CardTrust{}):
		return misconfigured("CardTrust applies only to agent sources")
	case s.Kind != SourceCorgi && s.Corgi != nil:
		return misconfigured("Corgi applies only to corgi sources")
	case s.Kind != SourceModel && s.Model != "":
		return misconfigured("Model applies only to model sources")
	case s.Kind != SourceModel && len(s.Capabilities) != 0:
		return misconfigured("Capabilities apply only to model sources")
	}
	return nil
}

func (s Source) validateModel() error {
	for _, c := range s.Capabilities {
		switch c {
		case CapabilityStreaming, CapabilityTools, CapabilityImageInput, CapabilityFileInput, CapabilityJSONSchema, CapabilityJSONObject:
		default:
			return misconfigured("Capabilities contains an unknown value")
		}
	}
	switch {
	case s.Model == "":
		return misconfigured("Model is required for model sources")
	case s.Protocol != ChatCompletions && s.Protocol != Responses:
		return misconfigured("Protocol must be chat_completions or responses for model sources")
	case s.ReceiptPolicy != "":
		return misconfigured("ReceiptPolicy does not apply to model sources")
	}
	return nil
}

func (s Source) validateCorgi() error {
	c := s.Corgi
	switch {
	case c == nil:
		return misconfigured("Corgi is required for corgi sources")
	case s.Protocol != "":
		return misconfigured("Protocol must be empty for corgi sources")
	case c.Alias == "":
		return misconfigured("Corgi.Alias is required")
	}
	if err := untrimmed(field{"Corgi.ProjectID", c.ProjectID}, field{"Corgi.ParentProjectID", c.ParentProjectID},
		field{"Corgi.ExternalProjectID", c.ExternalProjectID}, field{"Corgi.Alias", c.Alias}); err != nil {
		return err
	}
	switch {
	case c.ProjectID == "" && (c.ParentProjectID == "" || c.ExternalProjectID == ""):
		return misconfigured("Corgi requires ProjectID, or both ParentProjectID and ExternalProjectID")
	case c.ProjectID != "" && (c.ParentProjectID != "" || c.ExternalProjectID != ""):
		return misconfigured("Corgi.ProjectID excludes ParentProjectID and ExternalProjectID")
	}
	return nil
}

// 名片只能取自核准端點的同一來源，避免把憑證送往其他主機。
func (s Source) validateCard() error {
	t := s.CardTrust
	if t.Digest != "" {
		sum, ok := strings.CutPrefix(t.Digest, "sha256:")
		if !ok || len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			return misconfigured("CardTrust.Digest must be sha256: followed by 64 lowercase hex digits")
		}
	}
	if t.URL == "" {
		return nil
	}
	u, endpoint := policy.URL(t.URL), policy.URL(s.Endpoint)
	if u == nil {
		return misconfigured("CardTrust.URL is not a valid HTTP(S) URL")
	}
	if u.Scheme != endpoint.Scheme || !strings.EqualFold(u.Host, endpoint.Host) {
		return denied("CardTrust.URL must share the origin of Endpoint")
	}
	if !policy.Approved(u, s.Network.PrivateHTTPEndpoints, s.Network.Allowlist) {
		return denied("CardTrust.URL is not approved by Network")
	}
	return nil
}

func (s Source) validateNetwork() error {
	n := s.Network
	if n.MaxResponseBytes < -1 {
		return misconfigured("Network.MaxResponseBytes is below -1")
	}
	for _, entry := range n.Allowlist {
		if _, err := netip.ParsePrefix(entry); err != nil && !policy.Host(entry) {
			return misconfigured("Network.Allowlist contains an invalid host, IP or CIDR")
		}
	}
	for _, raw := range n.PrivateHTTPEndpoints {
		u := policy.URL(raw)
		if u == nil || u.Scheme != "http" {
			return misconfigured("Network.PrivateHTTPEndpoints contains an invalid http URL")
		}
	}
	endpoint := policy.URL(s.Endpoint)
	if endpoint == nil {
		return misconfigured("Endpoint is not a valid HTTP(S) URL")
	}
	if !policy.Approved(endpoint, n.PrivateHTTPEndpoints, n.Allowlist) {
		return denied("Endpoint is not approved by Network")
	}
	if n.ProxyURL != "" {
		proxy := policy.URL(n.ProxyURL)
		if proxy == nil || proxy.Path != "" && proxy.Path != "/" {
			return misconfigured("Network.ProxyURL is not a valid HTTP(S) proxy URL")
		}
		if !policy.Approved(proxy, n.PrivateHTTPEndpoints, n.Allowlist) {
			return denied("Network.ProxyURL is not approved by Network")
		}
	}
	if n.PinnedAddress != "" {
		ip, err := netip.ParseAddr(n.PinnedAddress)
		if err != nil || ip.Zone() != "" {
			return misconfigured("Network.PinnedAddress is not a valid IP address")
		}
		literal, err := netip.ParseAddr(endpoint.Hostname())
		if err == nil && literal.Unmap() != ip.Unmap() {
			return denied("Network.PinnedAddress differs from the Endpoint address")
		}
		if !policy.Address(endpoint, ip, n.Allowlist) {
			return denied("Network.PinnedAddress is not approved by Network")
		}
	}
	return s.validateHeaders()
}

func (s Source) validateHeaders() error {
	if s.APIKeyHeader != "" {
		if s.CredentialRef == "" {
			return misconfigured("APIKeyHeader requires CredentialRef")
		}
		if !policy.Header(s.APIKeyHeader, true) {
			return misconfigured("APIKeyHeader is not an allowed header name")
		}
	}
	seen := map[string]bool{}
	for name, values := range s.Network.Headers {
		key := http.CanonicalHeaderKey(name)
		if seen[key] || !policy.Header(name, false) || strings.EqualFold(name, s.APIKeyHeader) {
			return misconfigured("Network.Headers contains a duplicate, reserved or credential header")
		}
		seen[key] = true
		for _, v := range values {
			if !policy.Value(v) {
				return misconfigured("Network.Headers contains a control character")
			}
		}
	}
	return nil
}
