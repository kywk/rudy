package rudy

import (
	"encoding/json"

	"github.com/kywk/rudy/internal/validation"
)

// 下列代碼放在驗證結果的 Reason 與對應錯誤的 SourceCode。
const (
	ReasonOutputInvalid   = "invalid_output"           // 沒有 JSON 成果，或不是有效 JSON。
	ReasonOutputMismatch  = "output_schema_mismatch"   // JSON 成果不符 OutputSchema。
	ReasonReceiptMissing  = "receipt_missing"          // 已完成，但沒有可驗證的回條。
	ReasonReceiptInvalid  = "invalid_receipt"          // 回條與成果不符。
	ReasonReceiptPartial  = "receipt_partial"          // 回條有效，但未涵蓋全部成果。
	ReasonReceiptDisabled = "receipt_disabled"         // 依設定略過。
	ReasonKeysUnavailable = "receipt_keys_unavailable" // 暫時無法取得公鑰，可再次查件。
)

// VerifyOutput 以 schema 驗證已完成的成果，更新 Data 與 Verification。
// 供依紀錄查件或等待後使用。帶 OutputSchema 的 Runner.Run 與各管道送件已自動驗證。
// 未完成的結果原樣回傳。驗證失敗時回傳錯誤，不改變 Status。
func VerifyOutput(result Result, schema json.RawMessage) (Result, error) {
	if len(schema) == 0 {
		return result, nil
	}
	compiled, err := validation.Object(schema)
	if err != nil {
		return result, &Error{Kind: InvalidRequest, Reason: "output schema cannot be compiled"}
	}
	if result.Status != StatusCompleted {
		return result, nil
	}
	data := result.Data
	if len(data) == 0 {
		data = json.RawMessage(result.Text)
	}
	switch compiled.Check(data) {
	case nil:
		result.Verification.Schema = CheckResult{Status: Verified}
	case validation.ErrInvalid:
		return result.rejectOutput(InvalidResponse, ReasonOutputInvalid)
	default:
		result.Data = data
		return result.rejectOutput(VerificationFailed, ReasonOutputMismatch)
	}
	result.Data = data
	return result, nil
}

// rejectOutput 標示結構未通過。整體已因其他檢查失敗時保留原因。
func (r Result) rejectOutput(kind ErrorKind, reason string) (Result, error) {
	r.Verification.Schema = CheckResult{Status: VerificationFailedStatus, Reason: reason}
	if r.Verification.Status != VerificationFailedStatus {
		r.Verification.Status, r.Verification.Reason = VerificationFailedStatus, reason
	}
	return r, &Error{Kind: kind, SourceCode: reason, Reason: kind.Error()}
}
