package model

import (
	"encoding/json"
	"mime"
	"slices"
	"strings"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/openai"
	"github.com/kywk/rudy/internal/validation"
)

// prepare 在取得憑證與連線前核對能力和輸入，再轉為協定層的請求。
// need 為呼叫方式本身需要的能力。
func (c *Client) prepare(req Request, need ...rudy.Capability) (openai.Request, error) {
	in := openai.Request{Model: c.source.Model, Instruction: req.Instruction, Input: req.Input.Text, Schema: req.OutputSchema}
	if len(req.Metadata) != 0 {
		return in, reject(rudy.UnsupportedCapability, "metadata is not supported")
	}
	if len(req.OutputSchema) != 0 {
		in.JSONObject = !slices.Contains(c.source.Capabilities, rudy.CapabilityJSONSchema) &&
			slices.Contains(c.source.Capabilities, rudy.CapabilityJSONObject)
		if !in.JSONObject {
			need = append(need, rudy.CapabilityJSONSchema)
		}
	}
	for _, a := range req.Attachments {
		mediaType, _, err := mime.ParseMediaType(a.MediaType)
		switch {
		case err == nil && strings.HasPrefix(mediaType, "image/"):
			need = append(need, rudy.CapabilityImageInput)
		case err == nil && mediaType == "application/pdf":
			need = append(need, rudy.CapabilityFileInput)
		default:
			return in, reject(rudy.UnsupportedCapability, "attachment type is not supported")
		}
		a.MediaType = mediaType
		in.Attachments = append(in.Attachments, a)
	}
	if len(req.Tools) != 0 || slices.ContainsFunc(req.Turns, func(t Turn) bool { return len(t.Calls)+len(t.Results) != 0 }) {
		need = append(need, rudy.CapabilityTools)
	}
	for _, capability := range need {
		if !slices.Contains(c.source.Capabilities, capability) {
			return in, reject(rudy.UnsupportedCapability, "missing capability "+string(capability))
		}
	}

	if req.Input.JSON != nil {
		if req.Input.Text != "" || !json.Valid(req.Input.JSON) {
			return in, reject(rudy.InvalidRequest, "input must be either text or valid JSON")
		}
		in.Input = string(req.Input.JSON)
	} else if req.Input.Text == "" {
		return in, reject(rudy.InvalidRequest, "input is required")
	}
	if len(req.OutputSchema) != 0 {
		if _, err := validation.Object(req.OutputSchema); err != nil {
			return in, reject(rudy.InvalidRequest, "output schema cannot be compiled")
		}
	}
	for _, a := range in.Attachments {
		if len(a.Data) == 0 {
			return in, reject(rudy.InvalidRequest, "attachment is empty")
		}
	}
	for _, t := range req.Tools {
		if t.Name == "" || len(t.Parameters) != 0 && !isObject(t.Parameters) {
			return in, reject(rudy.InvalidRequest, "tool requires a name and object parameters")
		}
		in.Tools = append(in.Tools, openai.Tool(t))
	}
	for _, t := range req.Turns {
		turn := openai.Turn{Text: t.Text, Input: t.Input}
		for _, call := range t.Calls {
			turn.Calls = append(turn.Calls, openai.ToolCall(call))
		}
		for _, result := range t.Results {
			turn.Results = append(turn.Results, openai.ToolResult(result))
		}
		in.Turns = append(in.Turns, turn)
	}
	return in, nil
}

func isObject(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields != nil
}

func reject(kind rudy.ErrorKind, reason string) error {
	return &rudy.Error{Kind: kind, Reason: reason}
}

func response(r openai.Reply) Response {
	out := Response{Result: r.Result, ID: r.ID, Model: r.Model, Refusal: r.Refusal, FinishReason: r.FinishReason}
	for _, call := range r.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, ToolCall(call))
	}
	return out
}
