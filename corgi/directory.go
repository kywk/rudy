package corgi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	sdk "github.com/whippet/corgi/sdks/go"
)

// snapshot 是單頁目錄。identity 為憑證雜湊，不保存明文。
type snapshot struct {
	identity [sha256.Size]byte
	project  string
	etag     string
	agents   []Agent
}

func identity(ctx context.Context) [sha256.Size]byte {
	value, _ := ctx.Value(credentialKey{}).(string)
	return sha256.Sum256([]byte(value))
}

// directory 讀取完整目錄。只有 Gateway 回覆 304 時才使用快取，錯誤一律回報。
func (c *Client) directory(ctx context.Context, project string) ([]Agent, error) {
	id := identity(ctx)
	cached := c.cached.Load()
	if cached != nil && (cached.identity != id || cached.project != project) {
		cached = nil
	}
	fresh := &snapshot{identity: id, project: project}
	aliases := make(map[string]bool)
	unchanged, single := false, false
	err := pages(func(cursor string) (string, error) {
		etag := ""
		if cursor == "" && cached != nil {
			etag = cached.etag
		}
		var page sdk.AgentResult
		ex, err := c.call(ctx, retry.Discover, func(ctx context.Context) (err error) {
			page, err = c.api.ListAgents(ctx, project, etag, cursor)
			return err
		})
		if err != nil {
			return "", err
		}
		if page.NotModified {
			unchanged = true
			return "", nil
		}
		if page.Data == nil || page.Data.Items == nil {
			return "", ex.fail(rudy.InvalidResponse)
		}
		for _, item := range page.Data.Items {
			agent, ok := convert(item)
			if !ok || aliases[agent.Alias] {
				return "", ex.fail(rudy.InvalidResponse)
			}
			aliases[agent.Alias] = true
			fresh.agents = append(fresh.agents, agent)
		}
		single, fresh.etag = cursor == "" && page.Data.NextCursor == "", page.ETag
		return page.Data.NextCursor, nil
	})
	switch {
	case err != nil:
		return nil, err
	case unchanged:
		return clone(cached.agents), nil
	case single && fresh.etag != "":
		c.cached.Store(fresh)
	default:
		c.cached.Store(nil)
	}
	return clone(fresh.agents), nil
}

// convert 核對別名與業務契約。不認得的種類與狀態照常保留。
func convert(in sdk.Agent) (Agent, bool) {
	if strings.TrimSpace(in.Alias) == "" {
		return Agent{}, false
	}
	out := Agent{Alias: in.Alias, Kind: in.Kind, Status: in.Status}
	switch schema := in.BusinessContractSchema; {
	case len(schema) == 0 || string(schema) == "null":
	case schema[0] == '{' || schema[0] == 't' || schema[0] == 'f':
		out.InputSchema = json.RawMessage(schema)
	default:
		return Agent{}, false
	}
	for _, r := range in.Resources {
		out.Resources = append(out.Resources, Resource(r))
	}
	return out, true
}

// clone 避免呼叫端的修改影響快取。
func clone(agents []Agent) []Agent {
	out := slices.Clone(agents)
	for i := range out {
		out[i].InputSchema = bytes.Clone(out[i].InputSchema)
		out[i].Resources = slices.Clone(out[i].Resources)
	}
	return out
}
