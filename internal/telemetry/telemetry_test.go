package telemetry

import (
	"context"
	"errors"
	"testing"

	"github.com/kywk/rudy"
)

func TestClassify(t *testing.T) {
	unknown := &rudy.Error{Kind: rudy.UnknownOutcome}
	for name, test := range map[string]struct {
		err  error
		want rudy.ErrorKind
	}{
		"成功":        {nil, 0},
		"呼叫端取消":     {context.Canceled, 0},
		"回呼失敗":      {errors.New("boom"), 0},
		"回呼回傳分類":    {errors.Join(rudy.InvalidRequest, unknown), rudy.InvalidRequest},
		"送出後取消":     {errors.Join(context.Canceled, unknown), rudy.UnknownOutcome},
		"結果不明在前":    {errors.Join(unknown, &rudy.Error{Kind: rudy.Timeout}), rudy.Timeout},
		"來源錯誤先於純分類": {errors.Join(rudy.InvalidConfig, &rudy.Error{Kind: rudy.Timeout}), rudy.Timeout},
	} {
		if got := classify(test.err); got != test.want {
			t.Errorf("%s: %d, want %d", name, got, test.want)
		}
	}
}

func TestUsage(t *testing.T) {
	tokens := func(n *int64, source rudy.Provenance) rudy.Usage {
		return rudy.Usage{InputTokens: rudy.Measurement[int64]{Value: n, Source: source}}
	}
	for name, test := range map[string]struct {
		usage rudy.Usage
		known bool
	}{
		"零":    {tokens(new(int64(0)), rudy.Reported), true},
		"估算":   {tokens(new(int64(1)), rudy.Estimated), true},
		"負數":   {tokens(new(int64(-1)), rudy.Reported), false},
		"缺少數值": {tokens(nil, rudy.Reported), false},
		"來源不明": {tokens(new(int64(1)), rudy.Unknown), false},
		"來源空白": {tokens(new(int64(1)), ""), false},
	} {
		got := Usage(test.usage).InputTokens
		if (got.Value != nil) != test.known || (got.Source == rudy.Unknown) == test.known {
			t.Errorf("%s: %+v", name, got)
		}
		if test.known && (*got.Value != *test.usage.InputTokens.Value || got.Value == test.usage.InputTokens.Value) {
			t.Errorf("%s: 應為相同數值的複本", name)
		}
	}
	for money, known := range map[rudy.Money]bool{
		{Amount: "0", Currency: "USD"}: true, {Amount: "0.0123", Currency: "TWD"}: true,
		{Amount: "", Currency: "USD"}: false, {Amount: "1e3", Currency: "USD"}: false, {Amount: "1,000", Currency: "USD"}: false,
		{Amount: "1\n", Currency: "USD"}: false, {Amount: "1", Currency: "usd"}: false, {Amount: "1", Currency: ""}: false,
	} {
		got := Usage(rudy.Usage{Cost: rudy.Measurement[rudy.Money]{Value: &money, Source: rudy.Reported}}).Cost
		if (got.Value != nil) != known {
			t.Errorf("%+v: %+v", money, got)
		}
	}
}
