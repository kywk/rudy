package site

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"bloodhound/internal/ai"
)

// 混用三管道，逐次核對唯一送件目標與回傳引用。計數不包含站內 API。
func TestRudyModes(t *testing.T) {
	var chat, agent, discovery, dispatch atomic.Int32
	const target = "/v1/projects/demo/agents/review"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/chat/completions":
			chat.Add(1)
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, answer)
		case "POST /message:send":
			agent.Add(1)
			fmt.Fprint(w, `{"message":{"role":"ROLE_AGENT","parts":[{"data":`+answer+`}]}}`)
		case "GET " + target:
			discovery.Add(1)
			fmt.Fprintf(w, `{"alias":"review","status":"available","a2aHttpUrl":"http://%s%s/http","businessContractSchema":{"type":"object"}}`, r.Host, target)
		case "POST " + target + "/http/v1/message:send":
			dispatch.Add(1)
			// 舊版只核對業務結果，本例故意不附執行回條。
			fmt.Fprint(w, `{"task":{"id":"t1","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"parts":[{"data":`+answer+`}]}]}}`)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer backend.Close()

	s, p := fixture(t, ai.Provider{})
	for _, v := range []ai.Provider{
		{Mode: "llm", URL: backend.URL, Model: "demo"},
		{Mode: "a2a", URL: backend.URL},
		{Mode: "corgi", URL: backend.URL, KeyEnv: "PROVIDER_KEY", Project: "demo", Alias: "review"},
	} {
		p.Destinations = append(p.Destinations, Destination{Mode: v.Mode, URL: v.URL, KeyEnv: v.KeyEnv, Project: v.Project, Alias: v.Alias})
		p.Settings.Providers = append(p.Settings.Providers, v)
	}
	if err := persist(s.cfg, config{ProxyKeyEnv: "PROXY_KEY", Projects: []Project{p}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode string
		want [4]int32
	}{
		{"off", [4]int32{}},
		{"llm", [4]int32{1, 0, 0, 0}},
		{"a2a", [4]int32{1, 1, 0, 0}},
		{"corgi", [4]int32{1, 1, 1, 1}},
	} {
		r := submit(t, s, `{"mode":"`+tc.mode+`",`+change[1:])
		if tc.mode == "off" {
			awaitStatus(t, s, r.ID, "off")
		} else {
			awaitStatus(t, s, r.ID, "ready")
			w := call(s, "analyst", "demo", "GET", "/api/reports/"+r.ID, "")
			if json.Unmarshal(w.Body.Bytes(), &r) != nil || !slices.Equal(r.AI.EvidenceIDs, []string{"e1"}) {
				t.Fatalf("wrong evidence for %s", tc.mode)
			}
		}
		got := [4]int32{chat.Load(), agent.Load(), discovery.Load(), dispatch.Load()}
		if got != tc.want {
			t.Fatalf("%s calls=%v want %v", tc.mode, got, tc.want)
		}
		t.Logf("%s cumulative [chat agent discovery dispatch]=%v", tc.mode, got)
	}
}

// 在 A2A 受理後、回傳判讀前停用來源。舊結果不得寫入報告。
func TestRudyRevokeInFlight(t *testing.T) {
	var posts atomic.Int32
	site := make(chan *Server, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/message:send" || posts.Add(1) != 1 {
			t.Error("unexpected request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s := <-site
		if call(s, "owner", "demo", "PUT", "/api/settings", `{"providers":[],"defaultMode":"off"}`).Code != http.StatusOK {
			t.Error("deactivation failed")
		}
		fmt.Fprint(w, `{"message":{"role":"ROLE_AGENT","parts":[{"data":`+answer+`}]}}`)
	}))
	defer backend.Close()
	s, _ := fixture(t, ai.Provider{Mode: "a2a", URL: backend.URL})
	site <- s
	r := submit(t, s, change)
	awaitStatus(t, s, r.ID, "restricted")
	if posts.Load() != 1 {
		t.Fatalf("posts=%d", posts.Load())
	}
}
