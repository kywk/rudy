package openai

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/kywk/rudy"
)

// 每段成本應維持固定，不隨已收到的長度增加。
func BenchmarkStreamAssembly(b *testing.B) {
	for _, n := range []int{1_000, 10_000, 50_000} {
		text := []byte(`{"choices":[{"index":0,"delta":{"content":"12345678"}}]}`)
		tool := []byte(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"12345678"}}]}}]}`)
		for name, raw := range map[string][]byte{"text": text, "tool": tool} {
			b.Run(name+"/"+strconv.Itoa(n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					a := assembly{reply: NewReply(rudy.StatusUnknown), resp: &http.Response{}}
					for range n {
						a.events = nil
						if _, ok := a.chat("", raw); !ok {
							b.Fatal("無法解析")
						}
					}
					if got := len(a.reply.Text) + len(fmt.Sprint(a.reply.ToolCalls)); got < 8*n {
						b.Fatal(got)
					}
				}
			})
		}
	}
}
