package runner_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

func isKind(err error, kind rudy.ErrorKind) bool { return errors.Is(err, kind) }

func noStreaming(card *sdk.AgentCard) { card.Capabilities.Streaming = false }

// withoutStreaming 讓直連 Agent 的名片不宣告串流。
func (m *mock) withoutStreaming(t *testing.T) {
	t.Helper()
	m.agent.SetCard(rudytest.CardUnsigned)
	m.intercept(t, func(c *call) {
		if !c.is("/agent-card.json") {
			c.pass()
			return
		}
		c.edit(editJSON(func(card map[string]any) { card["capabilities"] = map[string]any{"streaming": false} }))
	})
}

// editCorgiCard 改寫名片並以代理金鑰重簽，公鑰端點同時換成代理的公鑰。
func (m *mock) editCorgiCard(t *testing.T, edit func(*sdk.AgentCard)) {
	t.Helper()
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	m.intercept(t, func(c *call) {
		switch {
		case c.is("/jwks.json"):
			c.send(200, string(marshal(map[string]any{"keys": []map[string]any{{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA",
				"use": "sig", "kid": "proxy", "x": base64.RawURLEncoding.EncodeToString(public)}}})))
		case c.is("/agent-card.json"):
			c.edit(func(body []byte) []byte {
				var card sdk.AgentCard
				if err := json.Unmarshal(body, &card); err != nil {
					t.Error(err)
					return body
				}
				edit(&card)
				card.Signatures = nil
				signer, err := a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: key, KeyID: "proxy"})
				if err != nil {
					t.Error(err)
					return body
				}
				signature, err := signer.Sign(context.Background(), marshal(card))
				if err != nil {
					t.Error(err)
					return body
				}
				card.Signatures = []sdk.AgentCardSignature{*signature}
				return marshal(card)
			})
		default:
			c.pass()
		}
	})
}
