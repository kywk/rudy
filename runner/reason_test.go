package runner

import (
	"errors"
	"strings"
	"testing"

	"github.com/kywk/rudy"
)

// 設定錯誤的欄位說明須一路保留到統一入口，訊息本身只含分類。
func TestRunKeepsConfigReason(t *testing.T) {
	for _, kind := range []rudy.SourceKind{rudy.SourceModel, rudy.SourceAgent, rudy.SourceCorgi} {
		source := rudy.Source{ID: "synthetic", Version: "1", Kind: kind, Endpoint: "https://source.invalid", Timeouts: rudy.Timeouts{Send: -1}}
		result, err := Runner{}.Run(t.Context(), source, rudy.Request{}, rudy.RunOptions{})
		var detail *rudy.Error
		if !errors.As(err, &detail) || !errors.Is(err, rudy.InvalidConfig) || !strings.Contains(detail.Reason, "Timeouts.Send") || result.Status != rudy.StatusNotSent {
			t.Errorf("%s：%v，%+v", kind, err, detail)
		}
	}
}
