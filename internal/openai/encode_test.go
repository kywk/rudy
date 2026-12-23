package openai

import (
	"encoding/json"
	"testing"

	"github.com/kywk/rudy"
)

func TestParams(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"z":{"maximum":12345678901234567890},"a":{}}}`)
	req := Request{Model: "m", Instruction: "rule", Input: "hi", Schema: schema,
		Attachments: []rudy.Attachment{{MediaType: "image/png", Data: []byte("a")}, {Name: "r.pdf", MediaType: "application/pdf", Data: []byte("b")}},
		Tools:       []Tool{{Name: "f", Description: "d", Parameters: schema}},
		Turns:       []Turn{{Text: "t", Calls: []ToolCall{{"c1", "f", "{bad"}}, Results: []ToolResult{{"c1", "out"}}}}}
	const properties = `"properties":{"z":{"maximum":12345678901234567890},"a":{}}`
	for name, test := range map[string]struct {
		params any
		want   string
	}{
		"chat": {chatParams(req), `{"model":"m","messages":[{"role":"system","content":"rule"},
			{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"data:image/png;base64,YQ=="}},
				{"type":"file","file":{"filename":"r.pdf","file_data":"data:application/pdf;base64,Yg=="}}]},
			{"role":"assistant","content":"t","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{bad"}}]},
			{"role":"tool","tool_call_id":"c1","content":"out"}],
			"tools":[{"type":"function","function":{"name":"f","description":"d","parameters":{"type":"object",` + properties + `}}}],
			"response_format":{"type":"json_schema","json_schema":{"name":"output","schema":{"type":"object",` + properties + `}}}}`},
		"responses": {responseParams(req), `{"model":"m","store":false,"instructions":"rule","input":[
			{"role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","detail":"auto","image_url":"data:image/png;base64,YQ=="},
				{"type":"input_file","filename":"r.pdf","file_data":"data:application/pdf;base64,Yg=="}]},
			{"role":"assistant","content":"t"},
			{"type":"function_call","call_id":"c1","name":"f","arguments":"{bad"},
			{"type":"function_call_output","call_id":"c1","output":"out"}],
			"tools":[{"type":"function","name":"f","description":"d","strict":false,"parameters":{"type":"object",` + properties + `}}],
			"text":{"format":{"type":"json_schema","name":"output","schema":{"type":"object",` + properties + `}}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(test.params)
			if err != nil {
				t.Fatal(err)
			}
			if g, w := canonical(t, got), canonical(t, []byte(test.want)); g != w {
				t.Fatalf("got  %s\nwant %s", g, w)
			}
		})
	}
}

// canonical 將物件鍵排序，數值保留原文以發現精度流失。
func canonical(t *testing.T, raw []byte) string {
	t.Helper()
	var fields map[string]json.RawMessage
	var list []json.RawMessage
	var v any = fields
	if json.Unmarshal(raw, &fields) == nil {
		for k, f := range fields {
			fields[k] = json.RawMessage(canonical(t, f))
		}
		v = fields
	} else if json.Unmarshal(raw, &list) == nil {
		for i, f := range list {
			list[i] = json.RawMessage(canonical(t, f))
		}
		v = list
	} else {
		v = json.RawMessage(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
