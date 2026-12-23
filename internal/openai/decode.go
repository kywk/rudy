package openai

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kywk/rudy"
)

// Reply 是協定無關的回覆，由 model 套件轉為公開型別。
type Reply struct {
	rudy.Result
	ID           string
	Model        string
	Refusal      string
	ToolCalls    []ToolCall
	FinishReason string
}

// NewReply 明示尚未驗證及未知用量。
func NewReply(status rudy.Status) Reply {
	unverified := rudy.CheckResult{Status: rudy.Unverified}
	return Reply{Result: rudy.Result{
		Status:       status,
		Verification: rudy.Verification{Status: rudy.Unverified, Schema: unverified, Receipt: unverified},
		Usage:        rudy.Usage{InputTokens: tokens(nil), OutputTokens: tokens(nil), TotalTokens: tokens(nil), Cost: rudy.Measurement[rudy.Money]{Source: rudy.Unknown}},
	}}
}

func tokens(v *int64) rudy.Measurement[int64] {
	if v == nil {
		return rudy.Measurement[int64]{Source: rudy.Unknown}
	}
	return rudy.Measurement[int64]{Value: v, Source: rudy.Reported}
}

// 以下只宣告需要的欄位。SDK 的回覆型別會把型別不符的內容靜默轉成文字，
// 這裡改用標準函式庫，格式不符即視為無法解析。
type chatReply struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      *struct {
			Content   string `json:"content"`
			Refusal   string `json:"refusal"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		Input  *int64 `json:"prompt_tokens"`
		Output *int64 `json:"completion_tokens"`
		Total  *int64 `json:"total_tokens"`
	} `json:"usage"`
}

func decodeChat(body []byte, resp *http.Response) (Reply, error) {
	reply := NewReply(rudy.StatusUnknown)
	reply.RawOutput = body
	var in chatReply
	if json.Unmarshal(body, &in) != nil || len(in.Choices) == 0 || in.Choices[0].Message == nil {
		return reply, invalidResponse(resp, "")
	}
	choice := in.Choices[0]
	reply.ID, reply.Model, reply.FinishReason = in.ID, in.Model, choice.FinishReason
	reply.Text, reply.Refusal = choice.Message.Content, choice.Message.Refusal
	for _, call := range choice.Message.ToolCalls {
		reply.ToolCalls = append(reply.ToolCalls, ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments})
	}
	reply.Usage.InputTokens, reply.Usage.OutputTokens, reply.Usage.TotalTokens = tokens(in.Usage.Input), tokens(in.Usage.Output), tokens(in.Usage.Total)
	switch choice.FinishReason {
	case "stop", "tool_calls":
		reply.Status = rudy.StatusCompleted
		return reply, nil
	case "length":
		reply.Status = rudy.StatusFailed
		return reply, invalidResponse(resp, "max_output_tokens")
	case "content_filter":
		reply.Status = rudy.StatusFailed
		return reply, invalidResponse(resp, "content_filter")
	}
	// 無法判讀結束原因時不推定完成，保留內容供呼叫端判斷。
	return reply, invalidResponse(resp, "")
}

type responseReply struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Status string `json:"status"`
	Error  struct {
		Code string `json:"code"`
	} `json:"error"`
	Incomplete struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []struct {
		Type      string          `json:"type"`
		CallID    string          `json:"call_id"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Content   json.RawMessage `json:"content"` // 其他項目的 content 格式不同，僅解析 message。
	} `json:"output"`
	Usage struct {
		Input  *int64 `json:"input_tokens"`
		Output *int64 `json:"output_tokens"`
		Total  *int64 `json:"total_tokens"`
	} `json:"usage"`
}

func decodeResponse(body []byte, resp *http.Response) (Reply, error) {
	reply := NewReply(rudy.StatusUnknown)
	reply.RawOutput = body
	var in responseReply
	if json.Unmarshal(body, &in) != nil {
		return reply, invalidResponse(resp, "")
	}
	reply.ID, reply.Model, reply.FinishReason = in.ID, in.Model, in.Status
	reply.Usage.InputTokens, reply.Usage.OutputTokens, reply.Usage.TotalTokens = tokens(in.Usage.Input), tokens(in.Usage.Output), tokens(in.Usage.Total)
	for _, item := range in.Output {
		switch item.Type {
		case "message":
			var parts []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			}
			if json.Unmarshal(item.Content, &parts) != nil {
				return reply, invalidResponse(resp, "")
			}
			for _, part := range parts {
				switch part.Type {
				case "output_text":
					reply.Text += part.Text
				case "refusal":
					reply.Refusal += part.Refusal
				}
			}
		case "function_call":
			reply.ToolCalls = append(reply.ToolCalls, ToolCall{ID: item.CallID, Name: item.Name, Arguments: item.Arguments})
		}
	}
	switch {
	case in.Status == "completed" && in.Output != nil:
		reply.Status = rudy.StatusCompleted
		return reply, nil
	case in.Status == "incomplete":
		reply.Status = rudy.StatusFailed
		return reply, invalidResponse(resp, in.Incomplete.Reason)
	case in.Status == "failed":
		reply.Status = rudy.StatusFailed
		return reply, sourceError(failure(in.Error.Code), resp, in.Error.Code)
	}
	return reply, invalidResponse(resp, "")
}

// failure 對應 Responses 執行失敗的來源代碼。
func failure(code string) rudy.ErrorKind {
	switch {
	case code == "rate_limit_exceeded":
		return rudy.RateLimited
	case code == "insufficient_quota" || code == "quota_exceeded":
		return rudy.QuotaExceeded
	case code == "invalid_prompt" || strings.Contains(code, "image") || strings.Contains(code, "policy"):
		return rudy.InvalidRequest
	}
	return rudy.Unavailable
}
