package a2a

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/transport/policy"
)

// Card 是核對通過的名片與選定的介面。
type Card struct {
	Name       string
	Version    string
	Protocol   rudy.Protocol
	Tenant     string
	Streaming  bool
	Extensions bool // 有必要的協定擴充，Rudy 均不支援。
	InputModes []string
	Signed     bool
	Digest     bool
	Raw        []byte
}

// CardURL 回傳名片位址，未指定時採端點同源的標準位置。
func CardURL(s rudy.Source) string {
	if s.CardTrust.URL != "" {
		return s.CardTrust.URL
	}
	u, err := url.Parse(s.Endpoint)
	if err != nil {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/.well-known/agent-card.json"}).String()
}

// Cards 取得並核對單一來源的名片。
type Cards struct {
	source rudy.Source
	client *http.Client
}

// NewCards 的 client 須以 CardURL 為端點套用連線政策，不可沿用 A2A 端點的用戶端。
func NewCards(source rudy.Source, client *http.Client) *Cards {
	return &Cards{source, record(client)}
}

// Fetch 取得一次名片，依來源設定核對後選定介面。任何一項未通過都不回傳名片。
func (c *Cards) Fetch(ctx context.Context) (Card, error) {
	raw, ex, err := c.get(ctx)
	if err != nil {
		return Card{}, err
	}
	card := Card{Raw: raw}
	trust := c.source.CardTrust
	if trust.Digest != "" {
		sum := sha256.Sum256(raw)
		if "sha256:"+hex.EncodeToString(sum[:]) != trust.Digest {
			return Card{}, rudy.VerificationFailed
		}
		card.Digest = true
	}
	var in *cardFields
	if !Unambiguous(raw) || json.Unmarshal(raw, &in) != nil || in == nil {
		return Card{}, ex.fail(rudy.InvalidResponse, "")
	}
	if trust.SigningKeyRef != "" {
		if err := c.verify(ctx, raw, in.Signatures); err != nil {
			return Card{}, err
		}
		card.Signed = true
	}
	card.Protocol, card.Tenant, err = c.choose(in.Interfaces)
	if err != nil {
		return Card{}, err
	}
	card.Name, card.Version, card.Streaming = in.Name, in.Version, in.Capabilities.Streaming
	for _, e := range in.Capabilities.Extensions {
		card.Extensions = card.Extensions || e.Required
	}
	card.InputModes = InputModes(in.InputModes, in.Skills)
	return card, nil
}

// Skill 是名片技能中與輸入有關的欄位。
type Skill struct {
	InputModes []string `json:"inputModes"`
}

// InputModes 依序合併預設與各技能的輸入類型，不重複。
func InputModes(defaults []string, skills []Skill) []string {
	var merged []string
	add := func(modes []string) {
		for _, mode := range modes {
			if !slices.Contains(merged, mode) {
				merged = append(merged, mode)
			}
		}
	}
	add(defaults)
	for _, skill := range skills {
		add(skill.InputModes)
	}
	return merged
}

// get 不使用 SDK 的名片解析器，因為它會放行缺少簽章的名片。
func (c *Cards) get(ctx context.Context) ([]byte, *exchange, error) {
	ctx, ex := observe(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, CardURL(c.source), nil)
	if err != nil {
		return nil, ex, rudy.InvalidConfig
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(sdk.SvcParamVersion, string(sdk.Version))
	if resp, err := c.client.Do(req); err == nil {
		resp.Body.Close()
	}
	switch {
	case ex.status == http.StatusNotFound:
		return nil, ex, ex.fail(rudy.UnsupportedCapability, "")
	case ex.err != nil && ex.status/100 != 4:
		return nil, ex, ex.interrupted(ctx)
	case ex.status/100 != 2:
		return nil, ex, retry.HTTP(ex.status, "", ex.header.Get("X-Request-Id"), ex.header.Get("Retry-After"))
	}
	return ex.body, ex, nil
}

// cardFields 只宣告需要的欄位，其他欄位的格式不影響核對。
type cardFields struct {
	Name         string          `json:"name"`
	Version      string          `json:"version"`
	Interfaces   []cardInterface `json:"supportedInterfaces"`
	Capabilities struct {
		Streaming  bool `json:"streaming"`
		Extensions []struct {
			Required bool `json:"required"`
		} `json:"extensions"`
	} `json:"capabilities"`
	InputModes []string    `json:"defaultInputModes"`
	Skills     []Skill     `json:"skills"`
	Signatures []signature `json:"signatures"`
}

type cardInterface struct {
	URL     string                `json:"url"`
	Binding sdk.TransportProtocol `json:"protocolBinding"`
	Version sdk.ProtocolVersion   `json:"protocolVersion"`
	Tenant  string                `json:"tenant"`
}

type signature struct {
	Protected string `json:"protected"`
	Signature string `json:"signature"`
}

// choose 依名片順序選第一個符合設定的介面，其他網址一律不採用。
func (c *Cards) choose(interfaces []cardInterface) (rudy.Protocol, string, error) {
	found := false
	for _, i := range interfaces {
		if !SameEndpoint(i.URL, c.source.Endpoint) {
			continue
		}
		found = true
		var protocol rudy.Protocol
		switch i.Binding {
		case sdk.TransportProtocolHTTPJSON:
			protocol = rudy.A2AHTTPJSON
		case sdk.TransportProtocolJSONRPC:
			protocol = rudy.A2AJSONRPC
		}
		if i.Version != sdk.Version || protocol == "" || c.source.Protocol != "" && protocol != c.source.Protocol {
			continue
		}
		if protocol == rudy.A2AHTTPJSON && !segment(i.Tenant) {
			return "", "", rudy.EndpointDenied
		}
		return protocol, i.Tenant, nil
	}
	if found {
		return "", "", rudy.UnsupportedCapability
	}
	return "", "", rudy.EndpointDenied
}

// SameEndpoint 比對兩個端點網址，忽略結尾斜線與主機大小寫。
func SameEndpoint(a, b string) bool {
	u, v := policy.URL(a), policy.URL(b)
	return u != nil && v != nil && u.Scheme == v.Scheme && strings.EqualFold(u.Host, v.Host) &&
		strings.TrimSuffix(u.EscapedPath(), "/") == strings.TrimSuffix(v.EscapedPath(), "/")
}

// segment 核對放入 HTTP+JSON 路徑的識別碼。SDK 組合路徑時會化簡相對路徑，
// 未擋下即可離開核准的端點。
func segment(id string) bool {
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '/' || r == '\\' })
	return !slices.Contains(parts, ".") && !slices.Contains(parts, "..")
}

// verify 要求任一設定金鑰驗過任一簽章。簽章自述的 kid 與 jku 不影響信任。
func (c *Cards) verify(ctx context.Context, raw []byte, signatures []signature) error {
	if len(signatures) == 0 {
		return rudy.VerificationFailed
	}
	value, err := c.source.Runtime.Credentials.Resolve(ctx, c.source.CardTrust.SigningKeyRef)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || strings.TrimSpace(value) == "" {
		return rudy.AuthenticationFailed
	}
	keys, err := publicKeys([]byte(value))
	if err != nil {
		return err
	}
	for _, key := range keys {
		fixed := a2acrypto.KeyResolverFunc(func(context.Context, string) (crypto.PublicKey, error) { return key, nil })
		verifier := a2acrypto.NewVerifier(a2acrypto.VerifierConfig{KeyResolver: fixed})
		for _, s := range signatures {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if verifier.Verify(ctx, raw, &sdk.AgentCardSignature{Protected: s.Protected, Signature: s.Signature}) == nil {
				return nil
			}
		}
	}
	return rudy.VerificationFailed
}

// publicKeys 要求內容全部是可用的公開金鑰，不略過無法辨識的區塊。
func publicKeys(rest []byte) ([]crypto.PublicKey, error) {
	var keys []crypto.PublicKey
	for {
		rest = bytes.TrimSpace(rest)
		if len(rest) == 0 && len(keys) != 0 {
			return keys, nil
		}
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			return nil, rudy.InvalidConfig
		}
		var key crypto.PublicKey
		var err error
		switch block.Type {
		case "PUBLIC KEY":
			key, err = x509.ParsePKIXPublicKey(block.Bytes)
		case "RSA PUBLIC KEY":
			key, err = x509.ParsePKCS1PublicKey(block.Bytes)
		}
		if err != nil || !usable(key) {
			return nil, rudy.InvalidConfig
		}
		keys = append(keys, key)
	}
}

func usable(key crypto.PublicKey) bool {
	switch key := key.(type) {
	case *rsa.PublicKey, ed25519.PublicKey:
		return true
	case *ecdsa.PublicKey:
		return key.Curve == elliptic.P256() || key.Curve == elliptic.P384() || key.Curve == elliptic.P521()
	}
	return false
}

// Accepts 核對名片宣告的輸入類型。未宣告任何類型時不判斷。
func (c Card) Accepts(attachments []rudy.Attachment) bool {
	if len(c.InputModes) == 0 {
		return true
	}
	for _, a := range attachments {
		want, _, _ := mime.ParseMediaType(a.MediaType)
		major, _, _ := strings.Cut(want, "/")
		if !slices.ContainsFunc(c.InputModes, func(mode string) bool {
			mode, _, _ = mime.ParseMediaType(mode)
			return mode != "" && (mode == want || mode == "*/*" || mode == major+"/*")
		}) {
			return false
		}
	}
	return true
}
