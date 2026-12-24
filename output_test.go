package rudy

import (
	"errors"
	"testing"
)

// 不符結構的文字成果仍填入 Data，供呼叫端檢查。
func TestMismatchKeepsData(t *testing.T) {
	result, err := VerifyOutput(Result{Status: StatusCompleted, Text: `{"a":1}`}, []byte(`{"required":["b"]}`))
	if !errors.Is(err, VerificationFailed) || string(result.Data) != result.Text {
		t.Fatalf("%q, %v", result.Data, err)
	}
}
