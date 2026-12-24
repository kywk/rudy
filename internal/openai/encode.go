package openai

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/kywk/rudy"
	sdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
)

// Request 的能力與格式由 model 套件先行核對。附件只會是圖片或 PDF。
type Request struct {
	Model       string
	Instruction string
	Input       string
	Schema      json.RawMessage
	JSONObject  bool // 只要求 JSON 物件，不送出 Schema。
	Attachments []rudy.Attachment
	Tools       []Tool
	Turns       []Turn
}

type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

type ToolResult struct {
	CallID string
	Output string
}

type Turn struct {
	Text    string
	Calls   []ToolCall
	Results []ToolResult
	Input   string
}

// 兩種協定都要求 Schema 名稱，公開契約沒有對應欄位。
const schemaName = "output"

func chatParams(req Request) sdk.ChatCompletionNewParams {
	p := sdk.ChatCompletionNewParams{Model: req.Model}
	if req.Instruction != "" {
		p.Messages = append(p.Messages, sdk.SystemMessage(req.Instruction))
	}
	if len(req.Attachments) == 0 {
		p.Messages = append(p.Messages, sdk.UserMessage(req.Input))
	} else {
		parts := []sdk.ChatCompletionContentPartUnionParam{sdk.TextContentPart(req.Input)}
		for _, a := range req.Attachments {
			if image(a) {
				parts = append(parts, sdk.ImageContentPart(sdk.ChatCompletionContentPartImageImageURLParam{URL: dataURL(a)}))
			} else {
				parts = append(parts, sdk.FileContentPart(sdk.ChatCompletionContentPartFileFileParam{
					FileData: sdk.String(dataURL(a)), Filename: sdk.String(filename(a))}))
			}
		}
		p.Messages = append(p.Messages, sdk.UserMessage(parts))
	}
	for _, turn := range req.Turns {
		if turn.Text != "" || len(turn.Calls) != 0 {
			var m sdk.ChatCompletionAssistantMessageParam
			if turn.Text != "" {
				m.Content.OfString = sdk.String(turn.Text)
			}
			for _, call := range turn.Calls {
				m.ToolCalls = append(m.ToolCalls, sdk.ChatCompletionMessageToolCallUnionParam{OfFunction: &sdk.ChatCompletionMessageFunctionToolCallParam{
					ID: call.ID, Function: sdk.ChatCompletionMessageFunctionToolCallFunctionParam{Name: call.Name, Arguments: call.Arguments}}})
			}
			p.Messages = append(p.Messages, sdk.ChatCompletionMessageParamUnion{OfAssistant: &m})
		}
		for _, result := range turn.Results {
			p.Messages = append(p.Messages, sdk.ToolMessage(result.Output, result.CallID))
		}
		if turn.Input != "" {
			p.Messages = append(p.Messages, sdk.UserMessage(turn.Input))
		}
	}
	for _, tool := range req.Tools {
		f := shared.FunctionDefinitionParam{Name: tool.Name, Parameters: object(tool.Parameters)}
		if tool.Description != "" {
			f.Description = sdk.String(tool.Description)
		}
		p.Tools = append(p.Tools, sdk.ChatCompletionFunctionTool(f))
	}
	if req.JSONObject {
		p.ResponseFormat.OfJSONObject = &shared.ResponseFormatJSONObjectParam{}
	} else if len(req.Schema) != 0 {
		p.ResponseFormat.OfJSONSchema = &shared.ResponseFormatJSONSchemaParam{
			JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{Name: schemaName, Schema: req.Schema}}
	}
	return p
}

func responseParams(req Request) responses.ResponseNewParams {
	p := responses.ResponseNewParams{Model: req.Model, Store: sdk.Bool(false)}
	if req.Instruction != "" {
		p.Instructions = sdk.String(req.Instruction)
	}
	if len(req.Attachments) == 0 && len(req.Turns) == 0 {
		p.Input.OfString = sdk.String(req.Input)
	} else {
		p.Input.OfInputItemList = responseItems(req)
	}
	for _, tool := range req.Tools {
		// Responses 預設啟用嚴格模式，會拒絕一般 JSON Schema，故明確關閉。
		t := responses.ToolParamOfFunction(tool.Name, object(tool.Parameters), false)
		if tool.Description != "" {
			t.OfFunction.Description = sdk.String(tool.Description)
		}
		p.Tools = append(p.Tools, t)
	}
	if req.JSONObject {
		p.Text.Format.OfJSONObject = &shared.ResponseFormatJSONObjectParam{}
	} else if len(req.Schema) != 0 {
		p.Text.Format = responses.ResponseFormatTextConfigParamOfJSONSchema(schemaName, object(req.Schema))
	}
	return p
}

func responseItems(req Request) responses.ResponseInputParam {
	parts := responses.ResponseInputMessageContentListParam{responses.ResponseInputContentParamOfInputText(req.Input)}
	for _, a := range req.Attachments {
		if image(a) {
			part := responses.ResponseInputContentParamOfInputImage(responses.ResponseInputImageDetailAuto)
			part.OfInputImage.ImageURL = sdk.String(dataURL(a))
			parts = append(parts, part)
		} else {
			parts = append(parts, responses.ResponseInputContentUnionParam{OfInputFile: &responses.ResponseInputFileParam{
				FileData: sdk.String(dataURL(a)), Filename: sdk.String(filename(a))}})
		}
	}
	items := responses.ResponseInputParam{responses.ResponseInputItemParamOfMessage(parts, responses.EasyInputMessageRoleUser)}
	for _, turn := range req.Turns {
		if turn.Text != "" {
			items = append(items, responses.ResponseInputItemParamOfMessage(turn.Text, responses.EasyInputMessageRoleAssistant))
		}
		for _, call := range turn.Calls {
			items = append(items, responses.ResponseInputItemParamOfFunctionCall(call.Arguments, call.ID, call.Name))
		}
		for _, result := range turn.Results {
			item := responses.ResponseInputItemParamOfFunctionCallOutput(result.Output)
			item.OfFunctionCallOutput.CallID = sdk.String(result.CallID)
			items = append(items, item)
		}
		if turn.Input != "" {
			items = append(items, responses.ResponseInputItemParamOfMessage(turn.Input, responses.EasyInputMessageRoleUser))
		}
	}
	return items
}

// object 只拆開最外層，內層保留原文，避免改變鍵的順序或數值精度。
func object(raw json.RawMessage) map[string]any {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	m := make(map[string]any, len(fields))
	for k, v := range fields {
		m[k] = v
	}
	return m
}

func image(a rudy.Attachment) bool { return strings.HasPrefix(a.MediaType, "image/") }

func dataURL(a rudy.Attachment) string {
	return "data:" + a.MediaType + ";base64," + base64.StdEncoding.EncodeToString(a.Data)
}

// filename 為協定必填，未命名的 PDF 使用固定名稱。
func filename(a rudy.Attachment) string {
	if a.Name == "" {
		return "document.pdf"
	}
	return a.Name
}
