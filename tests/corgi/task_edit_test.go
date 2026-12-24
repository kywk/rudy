// RU-15：回應的改寫工具。
package corgi_test

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	a2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy/rudytest"
)

// ---- JSON 改寫 ----

type fields = map[string]json.RawMessage

func parse(t *testing.T, raw []byte) fields {
	var out fields
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Errorf("parse %s: %v", raw, err)
	}
	return out
}

// compose 保留各值的原文，json.Marshal 會改寫空白。
func compose(f fields) []byte {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(f)) {
		parts = append(parts, fmt.Sprintf("%q:%s", k, f[k]))
	}
	return []byte("{" + strings.Join(parts, ",") + "}")
}

// editTask 改寫查件或取消回覆的任務物件。
func (g *rig) editTask(op rudytest.Operation, f func(fields)) {
	g.set(op, func(c *call) {
		c.edit(func(_ http.Header, body []byte) []byte {
			task := parse(g.t, body)
			f(task)
			return compose(task)
		})
	})
}

func state(s string) json.RawMessage { return json.RawMessage(`{"state":"` + s + `"}`) }

// metadata 取出任務的擴充資料，沒有時為空表。
func metadata(t *testing.T, task fields) fields {
	out := fields{}
	if raw := task["metadata"]; raw != nil {
		out = parse(t, raw)
	}
	return out
}

func setMetadata(t *testing.T, task fields, uri, value string) {
	m := metadata(t, task)
	m[uri] = json.RawMessage(value)
	task["metadata"] = compose(m)
}

// ---- 簽章 ----

// bothKeys 讓公鑰端點同時列出模擬 Gateway 與代理的金鑰。
func (g *rig) bothKeys() {
	g.set(rudytest.Keys, func(c *call) {
		c.edit(func(_ http.Header, body []byte) []byte {
			var set struct{ Keys []any }
			json.Unmarshal(body, &set)
			set.Keys = append(set.Keys, jwks(g.key)["keys"].([]obj)[0])
			raw, _ := json.Marshal(obj{"keys": set.Keys})
			return raw
		})
	})
}

// editCard 改寫名片後以代理金鑰重簽。
func (g *rig) editCard(f func(*a2a.AgentCard)) {
	g.bothKeys()
	g.set(rudytest.Card, func(c *call) {
		c.edit(func(h http.Header, body []byte) []byte {
			var card a2a.AgentCard
			if err := json.Unmarshal(body, &card); err != nil {
				g.t.Errorf("card: %v", err)
			}
			card.Signatures = nil
			f(&card)
			h.Del("Etag")
			return signWith(g.key, card, "")
		})
	})
}

func b64(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// receipt 以代理金鑰簽出回條。
func (g *rig) receipt(taskID, agent string, output []byte) string {
	digest := sha256.Sum256(output)
	claims := obj{"receiptId": "r-1", "taskId": taskID, "attemptId": "attempt-1", "agentId": agent,
		"outputSha256": fmt.Sprintf("%x", digest), "issuedAt": "2026-01-01T00:00:00Z"}
	raw, _ := json.Marshal(claims)
	signed := b64([]byte(`{"alg":"EdDSA","kid":"synthetic-kid"}`)) + "." + b64(raw)
	claims["jws"] = signed + "." + b64(ed25519.Sign(g.key, []byte(signed)))
	out, _ := json.Marshal(claims)
	return string(out)
}

// ---- 事件串流 ----

// splitEvents 依空行切出各事件的 data。
func splitEvents(body []byte) []string {
	var out []string
	for block := range strings.SplitSeq(string(body), "\n\n") {
		if data, ok := strings.CutPrefix(block, "data: "); ok {
			out = append(out, strings.ReplaceAll(data, "\ndata: ", "\n"))
		}
	}
	return out
}

func joinEvents(events ...string) []byte {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: " + strings.ReplaceAll(e, "\n", "\ndata: ") + "\n\n")
	}
	return []byte(b.String())
}

// editStream 改寫模擬 Gateway 的整段事件串流。
func (g *rig) editStream(f func([]string) []byte) {
	g.set(rudytest.Stream, func(c *call) {
		c.edit(func(_ http.Header, body []byte) []byte { return f(splitEvents(body)) })
	})
}
