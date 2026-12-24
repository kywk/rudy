package corgi

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	sdk "github.com/whippet/corgi/sdks/go"
)

const (
	recoveryURI = "https://corgi.internal/ext/recovery/v1"
	cardPath    = "/.well-known/agent-card.json"
)

func (c *Client) resolve(ctx context.Context) (Resolved, error) {
	project, err := c.project(ctx)
	if err != nil {
		return Resolved{}, err
	}
	var found sdk.Agent
	ex, err := c.call(ctx, retry.Discover, func(ctx context.Context) (err error) {
		found, err = c.api.GetAgent(ctx, project, c.config.Alias)
		return err
	})
	if err != nil {
		return Resolved{}, err
	}
	agent, ok := convert(found)
	if !ok || agent.Alias != c.config.Alias {
		return Resolved{}, ex.fail(rudy.InvalidResponse)
	}
	switch agent.Status {
	case "available":
	case "paused":
		return Resolved{}, failure(rudy.Unavailable, CodeAgentPaused)
	default:
		return Resolved{}, failure(rudy.Unavailable, CodeAgentStatusUnknown)
	}
	base := strings.TrimRight(c.source.Endpoint, "/") + "/v1/projects/" + url.PathEscape(project) + "/agents/" + url.PathEscape(agent.Alias)
	if found.CardURL != base+cardPath {
		return Resolved{}, failure(rudy.EndpointDenied, "")
	}
	raw, err := c.card(ctx, found)
	if err != nil {
		return Resolved{}, err
	}
	endpoint := base + "/http/v1"
	receipt := c.source.ReceiptPolicy == "" || c.source.ReceiptPolicy == rudy.ReceiptRequired
	card, kind := inspect(raw, endpoint, receipt)
	if kind != 0 {
		return Resolved{}, failure(kind, "")
	}
	return Resolved{Agent: agent, Card: card, Target: rudy.Target{Kind: rudy.SourceCorgi, Protocol: rudy.A2AHTTPJSON,
		Endpoint: endpoint, Gateway: c.source.Endpoint, ProjectID: project, Alias: agent.Alias}}, nil
}

// card 以 Gateway 目前的公鑰取得並驗證名片。
func (c *Client) card(ctx context.Context, agent sdk.Agent) ([]byte, error) {
	var keys sdk.JWKS
	_, err := c.call(ctx, retry.PublicKey, func(ctx context.Context) (err error) {
		keys, err = c.api.FetchJWKS(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(keys.Keys) == 0 {
		return nil, failure(rudy.VerificationFailed, "")
	}
	api := c.client(keys)
	var raw []byte
	_, err = c.call(ctx, retry.Discover, func(ctx context.Context) (err error) {
		raw, err = api.GetCard(ctx, agent)
		return err
	})
	return raw, err
}

// cardFields 只宣告需要的欄位，其他欄位的格式不影響核對。
type cardFields struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	Interfaces []struct {
		URL     string `json:"url"`
		Binding string `json:"protocolBinding"`
		Version string `json:"protocolVersion"`
	} `json:"supportedInterfaces"`
	Capabilities struct {
		Streaming  bool `json:"streaming"`
		Extensions []struct {
			URI      string `json:"uri"`
			Required bool   `json:"required"`
			Params   any    `json:"params"`
		} `json:"extensions"`
	} `json:"capabilities"`
	InputModes []string `json:"defaultInputModes"`
	Skills     []struct {
		InputModes []string `json:"inputModes"`
	} `json:"skills"`
}

// inspect 核對已驗簽名片的介面與擴充，通過時分類為零。
func inspect(raw []byte, endpoint string, receipt bool) (Card, rudy.ErrorKind) {
	var in cardFields
	if json.Unmarshal(raw, &in) != nil {
		return Card{}, rudy.InvalidResponse
	}
	located, supported := false, false
	for _, i := range in.Interfaces {
		if i.URL == endpoint {
			located = true
			supported = supported || i.Binding == "HTTP+JSON" && i.Version == "1.0"
		}
	}
	if !located {
		return Card{}, rudy.EndpointDenied
	}
	if !supported {
		return Card{}, rudy.UnsupportedCapability
	}
	card := Card{Name: in.Name, Version: in.Version, Streaming: in.Capabilities.Streaming, Raw: raw}
	for _, e := range in.Capabilities.Extensions {
		switch e.URI {
		case sdk.ReceiptURI:
			card.Receipt = true
		case recoveryURI:
			params, _ := e.Params.(map[string]any)
			card.Recovery = card.Recovery || params["lookupByMessageId"] == true && params["retention"] == "taskLifetime"
		case sdk.ResourcesURI:
		default:
			if e.Required {
				return Card{}, rudy.UnsupportedCapability
			}
		}
	}
	if receipt && !card.Receipt {
		return Card{}, rudy.UnsupportedCapability
	}
	modes := in.InputModes
	for _, skill := range in.Skills {
		modes = append(modes, skill.InputModes...)
	}
	for _, mode := range modes {
		if !slices.Contains(card.InputModes, mode) {
			card.InputModes = append(card.InputModes, mode)
		}
	}
	return card, 0
}
