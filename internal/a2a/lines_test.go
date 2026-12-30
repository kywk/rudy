package a2a

import (
	"bufio"
	"bytes"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

func scanLines(t testing.TB, r io.Reader) []string {
	t.Helper()
	s := bufio.NewScanner(r)
	s.Buffer(nil, math.MaxInt)
	s.Split(splitLines())
	var lines []string
	for s.Scan() {
		lines = append(lines, s.Text())
	}
	if s.Err() != nil {
		t.Fatal(s.Err())
	}
	return lines
}

// 結果不可因資料分段的位置而不同，尤其是 CRLF 被切開時。
func TestSplitLines(t *testing.T) {
	long := strings.Repeat("x", 10_000)
	for input, want := range map[string][]string{
		"":                         nil,
		"a\nb\n\n":                 {"a", "b", ""},
		"a\r\nb\r\n\r\nc":          {"a", "b", "", "c"},
		"a\rb\r\rc\r":              {"a", "b", "", "c"},
		"a\n\rb\r\n\n":             {"a", "", "b", ""},
		long + "\r\n" + long + "y": {long, long + "y"},
	} {
		for name, r := range map[string]io.Reader{
			"整份":  strings.NewReader(input),
			"逐位元": iotest.OneByteReader(strings.NewReader(input)),
			"減半":  iotest.HalfReader(strings.NewReader(input)),
		} {
			if got := scanLines(t, r); !slices.Equal(got, want) {
				t.Errorf("%s %.20q：得到 %d 行，預期 %d 行", name, input, len(got), len(want))
			}
		}
	}
}

// chunked 模擬網路每次只送達一小段。
type chunked struct {
	io.Reader
	size int
}

func (c chunked) Read(p []byte) (int, error) { return c.Reader.Read(p[:min(len(p), c.size)]) }

// 單筆事件很大時，每位元組的成本應維持固定。
func BenchmarkSplitLongLine(b *testing.B) {
	for _, mib := range []int{1, 4, 16} {
		line := append(bytes.Repeat([]byte("x"), mib<<20), '\n')
		b.Run(strconv.Itoa(mib)+"MiB", func(b *testing.B) {
			b.SetBytes(int64(len(line)))
			for b.Loop() {
				if got := scanLines(b, chunked{bytes.NewReader(line), 16 << 10}); len(got) != 1 {
					b.Fatal(len(got))
				}
			}
		})
	}
}
