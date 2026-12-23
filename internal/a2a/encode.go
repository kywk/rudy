package a2a

import (
	"encoding/json"
	"mime"
	"strings"
	"unicode/utf8"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/kywk/rudy"
)

// Validate 在取得憑證與連線前核對請求。
func Validate(req rudy.Request) error {
	if strings.TrimSpace(req.MessageID) == "" {
		return invalid("message ID is required")
	}
	// 無效的 UTF-8 會在編碼時被替換，識別碼與內容將與呼叫端保存的不同。
	if !utf8.ValidString(req.MessageID) || !utf8.ValidString(req.Instruction) || !utf8.ValidString(req.Input.Text) {
		return invalid("text must be valid UTF-8")
	}
	if req.Input.JSON != nil {
		if req.Input.Text != "" || !json.Valid(req.Input.JSON) {
			return invalid("input must be either text or valid JSON")
		}
	} else if req.Input.Text == "" {
		return invalid("input is required")
	}
	if len(req.OutputSchema) != 0 {
		var schema map[string]json.RawMessage
		if json.Unmarshal(req.OutputSchema, &schema) != nil || schema == nil {
			return invalid("output schema must be a JSON object")
		}
	}
	for _, a := range req.Attachments {
		if _, _, err := mime.ParseMediaType(a.MediaType); err != nil || len(a.Data) == 0 {
			return invalid("attachment requires a media type and data")
		}
	}
	for _, value := range req.Metadata {
		if !json.Valid(value) {
			return invalid("metadata must be valid JSON")
		}
	}
	return nil
}

func invalid(reason string) error { return &rudy.Error{Kind: rudy.InvalidRequest, Reason: reason} }

func sendRequest(tenant string, req rudy.Request) *sdk.SendMessageRequest {
	message := &sdk.Message{ID: req.MessageID, Role: sdk.MessageRoleUser}
	if req.Instruction != "" {
		message.Parts = append(message.Parts, sdk.NewTextPart(req.Instruction))
	}
	if req.Input.JSON != nil {
		// RawMessage 保留數值與鍵的順序。
		message.Parts = append(message.Parts, sdk.NewDataPart(req.Input.JSON))
	} else {
		message.Parts = append(message.Parts, sdk.NewTextPart(req.Input.Text))
	}
	for _, a := range req.Attachments {
		message.Parts = append(message.Parts, &sdk.Part{Content: sdk.Raw(a.Data), Filename: a.Name, MediaType: a.MediaType})
	}
	for key, value := range req.Metadata {
		message.SetMeta(key, value)
	}
	config := &sdk.SendMessageConfig{ReturnImmediately: true}
	if len(req.OutputSchema) != 0 {
		config.AcceptedOutputModes = []string{"application/json"}
	}
	return &sdk.SendMessageRequest{Tenant: tenant, Config: config, Message: message}
}
