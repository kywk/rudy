package corgi

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"

	sdk "github.com/kywk/corgi/sdks/go"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/telemetry"
)

// output 是任務全部成果的片段，data 為其中 JSON 片段的原始位元組。
type output struct {
	data  []json.RawMessage
	parts int
}

func (o output) sole() bool { return o.parts == 1 && len(o.data) == 1 }

// present 依受管任務的規則整理結果，回傳回條要核對的片段。
// RawOutput 傳入時為 artifacts 陣列原文。
func present(result rudy.Result) (rudy.Result, output) {
	var out output
	var artifacts []struct {
		Parts []json.RawMessage `json:"parts"`
	}
	if json.Unmarshal(result.RawOutput, &artifacts) == nil {
		for _, a := range artifacts {
			out.parts += len(a.Parts)
		}
		out.data, _ = sdk.OutputData([]byte(`{"artifacts":` + string(result.RawOutput) + `}`))
	}
	if out.sole() {
		result.RawOutput = out.data[0]
	}
	if raw := result.Metadata[sdk.ReceiptURI]; len(raw) != 0 && string(raw) != "null" {
		result.Receipt = raw
	}
	if result.Status == rudy.StatusCompleted {
		result.Usage = usage(result.Metadata)
	}
	return result, out
}

// extension 解析單一擴充，不受其他欄位的格式影響。
func extension(metadata map[string]json.RawMessage, uri string) map[string]any {
	var record map[string]any
	if json.Unmarshal(metadata[uri], &record) != nil {
		return nil
	}
	return record
}

func usage(metadata map[string]json.RawMessage) rudy.Usage {
	var out rudy.Usage
	if used := sdk.ReportedUsage(sdk.Object{"metadata": map[string]any{sdk.UsageURI: extension(metadata, sdk.UsageURI)}}); used != nil {
		out.InputTokens = rudy.Measurement[int64]{Value: used.InputTokens, Source: rudy.Reported}
		out.OutputTokens = rudy.Measurement[int64]{Value: used.OutputTokens, Source: rudy.Reported}
		out.Cost = rudy.Measurement[rudy.Money]{Value: &rudy.Money{Amount: used.EstimatedCost, Currency: used.Currency}, Source: rudy.Reported}
	}
	// 缺少或不可採用的項目改為未知，規則與觀測相同。
	return telemetry.Usage(out)
}

// confirm 核對查件回覆的停止證據並更新紀錄。任何一項不符即整份不採用。
func confirm(record *rudy.TaskRecord, metadata map[string]json.RawMessage) {
	evidence := extension(metadata, sdk.StopURI)
	attempt, _ := evidence["attemptId"].(string)
	agent, _ := evidence["agentId"].(string)
	if record.Status != rudy.StatusCancelled || evidence["taskId"] != record.TaskID || strings.TrimSpace(attempt) == "" || strings.TrimSpace(agent) == "" ||
		record.Target.AgentID != "" && record.Target.AgentID != agent {
		return
	}
	// 之後的時間須以之前的時間為前提。
	var seen [3]bool
	last, now := 1.0, float64(time.Now().UnixMilli())
	for i, key := range []string{"canceledAtMs", "stoppedAtMs", "releasedAtMs"} {
		if evidence[key] == nil {
			continue
		}
		at, ok := evidence[key].(float64)
		if !ok || at != math.Trunc(at) || at < last || at > now || i > 0 && !seen[i-1] {
			return
		}
		seen[i], last = true, at
	}
	if !seen[0] {
		return
	}
	record.Target.AgentID = agent
	if seen[1] {
		record.Stop.ProcessStopped = new(true)
	}
	task := sdk.Object{"id": record.TaskID, "status": map[string]any{"state": "TASK_STATE_CANCELED"}, "metadata": map[string]any{sdk.StopURI: evidence}}
	if seen[2] && sdk.ConfirmedStop(task, record.TaskID, attempt, agent) {
		record.Stop.ResourcesReleased = new(true)
	}
}

// verifyReceipt 驗證已完成任務的回條。驗證結果不產生錯誤，也不改變任務狀態。
func (c *Client) verifyReceipt(ctx context.Context, result rudy.Result, out output) rudy.Result {
	if result.Status != rudy.StatusCompleted {
		return result
	}
	status, reason, agent := c.checkReceipt(ctx, result, out)
	check := rudy.CheckResult{Status: status, Reason: reason}
	result.Verification.Status, result.Verification.Reason, result.Verification.Receipt = status, reason, check
	if status == rudy.Verified {
		record := *result.Task
		record.Target.AgentID = agent
		result.Task = &record
	}
	return result
}

func (c *Client) checkReceipt(ctx context.Context, result rudy.Result, out output) (rudy.VerificationStatus, string, string) {
	// 依設定可接受缺少或未完整涵蓋的回條時，只標示未驗證。
	lenient := rudy.VerificationFailedStatus
	switch c.source.ReceiptPolicy {
	case rudy.ReceiptDisabled:
		return rudy.Unverified, rudy.ReasonReceiptDisabled, ""
	case rudy.ReceiptIfPresent:
		lenient = rudy.Unverified
	}
	if len(result.Receipt) == 0 {
		return lenient, rudy.ReasonReceiptMissing, ""
	}
	var keys sdk.JWKS
	if _, err := c.call(ctx, retry.PublicKey, func(ctx context.Context) (err error) {
		keys, err = c.api.FetchJWKS(ctx)
		return err
	}); err != nil {
		return rudy.Unverified, rudy.ReasonKeysUnavailable, ""
	}
	receipt := sdk.Object(extension(result.Metadata, sdk.ReceiptURI))
	for _, data := range out.data {
		if !sdk.VerifyReceipt(receipt, keys, result.TaskID, data) {
			continue
		}
		if !out.sole() {
			return lenient, rudy.ReasonReceiptPartial, ""
		}
		agent, _ := receipt["agentId"].(string)
		return rudy.Verified, "", agent
	}
	return rudy.VerificationFailedStatus, rudy.ReasonReceiptInvalid, ""
}
