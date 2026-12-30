package upgrade

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}, {"prepare", "-h"}, {"inventory", "--help"}} {
		var stdout, stderr bytes.Buffer
		if code := Main(t.Context(), args, &stdout, &stderr); code != 0 || stdout.String() != usage || stderr.Len() != 0 {
			t.Errorf("%v：結束代碼 %d，stderr %q", args, code, stderr.String())
		}
	}
	for _, args := range [][]string{nil, {"upgrade"}, {"prepare", "-unknown"}} {
		var stdout, stderr bytes.Buffer
		if code := Main(t.Context(), args, &stdout, &stderr); code != 2 || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "錯誤：") {
			t.Errorf("%v：結束代碼 %d，stdout %q，stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}

// 結果與進度分開輸出，導向 stdout 時才不會混入進度。
func TestOutputStreams(t *testing.T) {
	t.Parallel()
	dir := tempDir(t)
	repo := newRepo(t, files{"go.mod": goMod("app", "")})
	writeFiles(t, dir, files{"c.json": `{"projects":[{"name":"good","repo":"` + repo + `"},{"name":"bad","repo":"` + repo + `","ref":"missing"}]}`})
	var stdout, stderr bytes.Buffer
	code := Main(t.Context(), []string{"inventory", "-config", filepath.Join(dir, "c.json"), "-out", filepath.Join(dir, "out")}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("結束代碼 %d", code)
	}
	for _, want := range []string{"good：已盤點", "bad：失敗", "  - 找不到指定的 ref", "報告："} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout 缺少 %q：\n%s", want, stdout.String())
		}
	}
	if want := "[1/2] good：複製並盤點…\n[2/2] bad：複製並盤點…\n"; stderr.String() != want {
		t.Errorf("stderr = %q", stderr.String())
	}
}
