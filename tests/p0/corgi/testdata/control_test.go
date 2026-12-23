package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/whippet/corgi/internal/catalog"
	"github.com/whippet/corgi/internal/identity"
	"github.com/whippet/corgi/sdks/go"
)

type sampleDirectory struct{ fixture }

func (d *sampleDirectory) ListAvailableAgents(_ context.Context, _ catalog.Access, id, base string) ([]catalog.AvailableAgent, string, error) {
	url := base + "/v1/projects/" + id + "/agents/demo"
	return []catalog.AvailableAgent{{
		Alias: "demo", Kind: "managed", Status: "paused",
		AgentCardURL: url + "/.well-known/agent-card.json",
		A2AHTTPURL:   url + "/http", A2AJSONRPCURL: url + "/a2a",
		BusinessContractSchema: json.RawMessage(`{"type":"object"}`),
	}}, "", nil
}

// 在鎖定版實際控制面與 SDK 之間，只替換目錄儲存與授權。
func TestRudyDirectory(t *testing.T) {
	d := new(sampleDirectory)
	d.handler() // 使用 TestDiscovery 的合成 Project
	h := New(Config{Directory: d, PublicURL: "https://gateway.example.invalid",
		Consumer: func(context.Context, string, string, string) (Caller, error) {
			return Caller{ClientRef: identity.ClientRef{WorkspaceID: "w", ClientID: "client"}, ProjectID: d.parent.ProjectID}, nil
		},
	})
	raw := request(h, "GET", "/v1/projects/demo/agents/demo", "", "Authorization", "Bearer w")
	var item map[string]any
	if raw.Code != http.StatusOK || json.Unmarshal(raw.Body.Bytes(), &item) != nil || item["status"] != "paused" || item["businessContractSchema"] == nil || item["a2aHttpUrl"] == "" {
		t.Fatal("探索回應變更")
	}
	spec, err := os.ReadFile("../../contracts/openapi-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct{ Properties map[string]any }
		}
	}
	if err := json.Unmarshal(spec, &doc); err != nil {
		t.Fatal(err)
	}
	props := doc.Components.Schemas["PublishedAgent"].Properties
	if len(props) != 2 || props["alias"] == nil || props["cardUrl"] == nil {
		t.Fatal("請重核 PublishedAgent")
	}

	server := httptest.NewServer(h)
	defer server.Close()
	c := corgi.NewClient(server.URL, "w")
	ctx := t.Context()
	a, err := c.GetAgent(ctx, "demo", "demo")
	if err != nil || a.Alias != "demo" || a.CardURL != item["cardUrl"] {
		t.Fatal(err)
	}
	page, err := c.ListAgents(ctx, "demo", "")
	if err != nil || page.Data == nil || len(page.Data.Items) != 1 || page.Data.Items[0] != a || page.Data.NextCursor != "" {
		t.Fatal("清單與單筆不一致", err)
	}
	encoded, err := json.Marshal(a)
	var fields map[string]any
	if err != nil || json.Unmarshal(encoded, &fields) != nil || len(fields) != 2 {
		t.Fatal("請重核 SDK 所保留欄位")
	}
	if next, err := c.ListAgents(ctx, "demo", "", "next"); err == nil || next.Data != nil {
		t.Fatal("請重核非空 cursor")
	}
	checkProblem(t, request(h, "GET", "/v1/projects/demo/agents?cursor=next", "", "Authorization", "Bearer w"), 400)
	t.Logf("實際回應 %d 欄，OpenAPI %d 欄，Go SDK %d 欄。無下一頁，非空 cursor 回 400", len(item), len(props), len(fields))
}
