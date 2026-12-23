// 管道送出的用量：完整、部分、零、缺少與不合法值（A18）。
// 成本、幣別與估算來源無法由現有管道產生，見觀測器案例。
package observe_test

import (
	"testing"

	"github.com/kywk/rudy"
)

func TestPipelineUsage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		tokens *tokens
		want   string
	}{
		{"完整", fullTokens(), fullUsage},
		{"只有輸入", &tokens{in: new(int64(5))}, "in=5/reported out=-/unknown total=-/unknown cost=-/unknown"},
		{"只有輸出", &tokens{out: new(int64(6))}, "in=-/unknown out=6/reported total=-/unknown cost=-/unknown"},
		{"不推算總數", &tokens{in: new(int64(5)), out: new(int64(6))}, "in=5/reported out=6/reported total=-/unknown cost=-/unknown"},
		{"零是已知值", &tokens{new(int64(0)), new(int64(0)), new(int64(0))}, "in=0/reported out=0/reported total=0/reported cost=-/unknown"},
		{"缺少", nil, noUsage},
		{"負的輸入", &tokens{new(int64(-1)), new(int64(7)), new(int64(6))}, "in=-/unknown out=7/reported total=6/reported cost=-/unknown"},
		{"負的輸出與總數", &tokens{new(int64(3)), new(int64(-7)), new(int64(-4))}, "in=3/reported out=-/unknown total=-/unknown cost=-/unknown"},
	}
	eachCase(t, modelCases(), func(t *testing.T, c opCase) {
		if c.usage == "" {
			return
		}
		for _, tc := range cases {
			run := func(obs rudy.Observer) (outcome, rudy.Source, error) {
				f := newModelFake(t)
				f.tokens = tc.tokens
				source := f.source(c.protocol, obs)
				res, err := c.run(testContext(t), source)
				return res, source, err
			}
			var got capture
			res, source, err := run(&got)
			w := c.expect()
			w.usage = tc.want
			if err != nil {
				w.kind, w.unknown = kindOf(err), o(&got).OutcomeUnknown
			}
			check(t, got.one(t), source, res, err, w)
			// 整理只作用在觀測，結果本身的用量不改寫。
			off, _, _ := run(nil)
			if usageString(res.usage) != usageString(off.usage) {
				t.Errorf("%s：啟用 %s 停用 %s", tc.name, usageString(res.usage), usageString(off.usage))
			}
		}
	})
}

func o(c *capture) rudy.Observation {
	if all := c.all(); len(all) > 0 {
		return all[0].o
	}
	return rudy.Observation{}
}
