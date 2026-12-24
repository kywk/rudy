package corgi

import (
	"testing"

	"github.com/kywk/rudy"
)

// 簽章有效的名片若有重複欄位，仍不能確認介面。
func TestInspectRejectsAmbiguousCard(t *testing.T) {
	const good = `{"supportedInterfaces":[{"url":"https://a.example","protocolBinding":"HTTP+JSON","protocolVersion":"1.0"}]`
	if _, kind := inspect([]byte(good+`}`), "https://a.example", false); kind != 0 {
		t.Fatalf("正常名片：%v", kind)
	}
	for _, more := range []string{`,"SupportedInterfaces":[]}`, `,"capabilities":{"streaming":false,"Streaming":true}}`} {
		if _, kind := inspect([]byte(good+more), "https://a.example", false); kind != rudy.InvalidResponse {
			t.Errorf("%s：%v", more, kind)
		}
	}
}
