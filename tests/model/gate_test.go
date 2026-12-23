package model_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/model"
)

type gate struct {
	name string
	// caps 是已宣告的能力，刻意不含請求所需的那一項。
	caps   []rudy.Capability
	mutate func(*model.Request)
	stream bool
}

func without(c rudy.Capability) []rudy.Capability {
	return slices.DeleteFunc(slices.Clone(allCapabilities), func(v rudy.Capability) bool { return v == c })
}

func attach(media string) func(*model.Request) {
	return func(r *model.Request) {
		r.Attachments = []rudy.Attachment{{Name: "synthetic", MediaType: media, Data: []byte(secretInput)}}
	}
}

// assertGated 確認請求在取得憑證與連線前就被拒絕。
func assertGated(t *testing.T, p protocol, g gate, want rudy.ErrorKind) {
	t.Helper()
	f := newFake(t, reply(200, p.reply(answer{text: "ok"})))
	source := newSource(f.endpoint(), p.protocol, g.caps...)
	credentials := &resolver{}
	source.Runtime.Credentials = credentials
	client := newClient(t, source)
	req := textRequest()
	g.mutate(&req)

	var resp model.Response
	var err error
	events := 0
	if g.stream {
		resp, err = client.Stream(t.Context(), req, func(context.Context, rudy.Event) error { events++; return nil })
	} else {
		resp, err = client.Generate(t.Context(), req)
	}
	assertStatus(t, resp.Status, rudy.StatusNotSent)
	assertKinds(t, err, want)
	assertNoLeak(t, err)
	if events != 0 || credentials.calls.Load() != 0 || f.count() != 0 {
		t.Errorf("事件 %d、取憑證 %d 次、請求 %d 次，預期皆為零", events, credentials.calls.Load(), f.count())
	}
	f.assertNoConnections(t)
}

func TestMissingCapability(t *testing.T) {
	t.Parallel()
	call := []model.ToolCall{{ID: "call-1", Name: "lookup", Arguments: `{}`}}
	cases := []gate{
		{name: "output_schema", caps: without(rudy.CapabilityJSONSchema), mutate: func(r *model.Request) { r.OutputSchema = schema }},
		{name: "圖片", caps: without(rudy.CapabilityImageInput), mutate: attach("image/png")},
		{name: "PDF", caps: without(rudy.CapabilityFileInput), mutate: attach("application/pdf")},
		{name: "工具", caps: without(rudy.CapabilityTools), mutate: func(r *model.Request) {
			r.Tools = []model.Tool{{Name: "lookup", Description: "合成工具", Parameters: json.RawMessage(`{"type":"object"}`)}}
		}},
		{name: "先前工具呼叫", caps: without(rudy.CapabilityTools), mutate: func(r *model.Request) {
			r.Turns = []model.Turn{{Calls: call, Results: []model.ToolResult{{CallID: "call-1", Output: secretReply}}}}
		}},
		{name: "串流", caps: without(rudy.CapabilityStreaming), mutate: func(*model.Request) {}, stream: true},
		{name: "多附件其中一項不支援", caps: without(rudy.CapabilityFileInput), mutate: func(r *model.Request) {
			attach("image/png")(r)
			r.Attachments = append(r.Attachments, rudy.Attachment{Name: "doc", MediaType: "application/pdf", Data: []byte("x")})
		}},
		// 其他附件類型與非空 Metadata 即使能力全開也拒絕。
		{name: "文字附件", caps: allCapabilities, mutate: attach("text/plain")},
		{name: "音訊附件", caps: allCapabilities, mutate: attach("audio/wav")},
		{name: "缺少類型的附件", caps: allCapabilities, mutate: attach("")},
		{name: "metadata", caps: allCapabilities, mutate: func(r *model.Request) {
			r.Metadata = map[string]json.RawMessage{"ticket": json.RawMessage(`"合成"`)}
		}},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, g := range cases {
			t.Run(g.name, func(t *testing.T) {
				t.Parallel()
				assertGated(t, p, g, rudy.UnsupportedCapability)
			})
		}
	})
}

func TestInvalidInput(t *testing.T) {
	t.Parallel()
	input := func(in rudy.Input) func(*model.Request) {
		return func(r *model.Request) { r.Input = in }
	}
	cases := []gate{
		{name: "文字與 JSON 皆有", mutate: input(rudy.Input{Text: secretInput, JSON: json.RawMessage(`{}`)})},
		{name: "皆無", mutate: input(rudy.Input{})},
		{name: "JSON 無效", mutate: input(rudy.Input{JSON: json.RawMessage(`{"a":`)})},
		{name: "JSON 為空位元組", mutate: input(rudy.Input{JSON: json.RawMessage{}})},
		{name: "JSON 尾端多餘內容", mutate: input(rudy.Input{JSON: json.RawMessage(`{} ` + secretInput)})},
		{name: "schema 不是 JSON", caps: allCapabilities, mutate: func(r *model.Request) { r.OutputSchema = json.RawMessage(`{`) }},
	}
	each(t, func(t *testing.T, p protocol) {
		for _, g := range cases {
			t.Run(g.name, func(t *testing.T) {
				t.Parallel()
				assertGated(t, p, g, rudy.InvalidRequest)
			})
		}
	})
}

func TestNewAndCapabilitiesStayOffline(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, p protocol) {
		for _, caps := range [][]rudy.Capability{nil, {rudy.CapabilityTools, rudy.CapabilityJSONSchema}, allCapabilities} {
			f := newFake(t, nil)
			source := newSource(f.endpoint(), p.protocol, caps...)
			credentials := &resolver{}
			source.Runtime.Credentials = credentials
			client := newClient(t, source)
			got, want := slices.Clone(client.Capabilities()), slices.Clone(caps)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("Capabilities = %v，預期 %v", got, want)
			}
			if credentials.calls.Load() != 0 {
				t.Error("New 或 Capabilities 取了憑證")
			}
			f.assertNoConnections(t)
		}
	})
}

func TestInvalidSource(t *testing.T) {
	t.Parallel()
	base := newSource("http://127.0.0.1:1/deploy/v1", rudy.ChatCompletions)
	agent := base
	agent.Kind, agent.Model, agent.Protocol = rudy.SourceAgent, "", ""
	corgi := agent
	corgi.Kind, corgi.Corgi = rudy.SourceCorgi, &rudy.CorgiConfig{Alias: "synthetic", ProjectID: "synthetic"}
	if err := agent.Validate(); err != nil {
		t.Fatalf("對照用 agent 來源應有效: %v", err)
	}
	if err := corgi.Validate(); err != nil {
		t.Fatalf("對照用 corgi 來源應有效: %v", err)
	}

	mutated := func(s rudy.Source, f func(*rudy.Source)) rudy.Source { f(&s); return s }
	invalid := map[string]rudy.Source{
		"未知能力": mutated(base, func(s *rudy.Source) { s.Capabilities = []rudy.Capability{"telepathy"} }),
		"空能力值": mutated(base, func(s *rudy.Source) { s.Capabilities = []rudy.Capability{""} }),
		"混入無效能力": mutated(base, func(s *rudy.Source) {
			s.Capabilities = []rudy.Capability{rudy.CapabilityTools, "Tools"}
		}),
		"agent 宣告能力": mutated(agent, func(s *rudy.Source) { s.Capabilities = []rudy.Capability{rudy.CapabilityTools} }),
		"corgi 宣告能力": mutated(corgi, func(s *rudy.Source) { s.Capabilities = []rudy.Capability{rudy.CapabilityStreaming} }),
		"缺模型名稱":      mutated(base, func(s *rudy.Source) { s.Model = "" }),
		"A2A 協定":     mutated(base, func(s *rudy.Source) { s.Protocol = rudy.A2AJSONRPC }),
		"模型不適用回條":    mutated(base, func(s *rudy.Source) { s.ReceiptPolicy = rudy.ReceiptRequired }),
		"缺 resolver": mutated(base, func(s *rudy.Source) { s.Runtime.Credentials = nil }),
		"唯讀重試次數為負":   mutated(base, func(s *rudy.Source) { s.MaxReadRetries = new(-1) }),
		"自訂標頭帶認證":    mutated(base, func(s *rudy.Source) { s.Network.Headers = map[string][]string{"Authorization": {"x"}} }),
	}
	for name, source := range invalid {
		t.Run(name, func(t *testing.T) {
			// resolver 屬執行期注入，Validate 不檢查。
			if name != "缺 resolver" {
				if err := source.Validate(); !errors.Is(err, rudy.InvalidConfig) {
					t.Errorf("Validate = %v", err)
				}
			}
			_, err := model.New(source)
			assertKinds(t, err, rudy.InvalidConfig)
		})
	}

	// 有效的非模型來源通過 Validate，但不能建立模型用戶端。
	for name, source := range map[string]rudy.Source{"agent": agent, "corgi": corgi} {
		t.Run(name, func(t *testing.T) {
			_, err := model.New(source)
			assertKinds(t, err, rudy.InvalidConfig)
		})
	}

	t.Run("目的地未核准", func(t *testing.T) {
		s := base
		s.Network = rudy.NetworkPolicy{}
		_, err := model.New(s)
		assertKinds(t, err, rudy.EndpointDenied)
	})
}
