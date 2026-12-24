package upgrade

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestConfigErrors(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, files{"go.mod": goMod("app", ""), "sub/x": "x"})
	quoted := `"repo":"` + repo + `"`
	check := func(fields string) string {
		return `{"projects":[{"name":"a",` + quoted + `,"checks":[{"name":"c",` + fields + `}]}]}`
	}
	cases := map[string]string{
		"空設定":     `{}`,
		"未知欄位":    `{"projects":[{"name":"a",` + quoted + `,"extra":1}]}`,
		"尾端內容":    `{"projects":[{"name":"a",` + quoted + `}]} {}`,
		"重複名稱":    `{"projects":[{"name":"a",` + quoted + `},{"name":"A",` + quoted + `}]}`,
		"名稱格式":    `{"projects":[{"name":"../a",` + quoted + `}]}`,
		"相對儲存庫":   `{"projects":[{"name":"a","repo":"source"}]}`,
		"儲存庫不存在":  `{"projects":[{"name":"a","repo":"/nonexistent/repo"}]}`,
		"不是儲存庫根":  `{"projects":[{"name":"a","repo":"` + repo + `/sub"}]}`,
		"模組跳出":    `{"projects":[{"name":"a",` + quoted + `,"modules":["../x"]}]}`,
		"模組絕對路徑":  `{"projects":[{"name":"a",` + quoted + `,"modules":["/x"]}]}`,
		"模組重複":    `{"projects":[{"name":"a",` + quoted + `,"modules":["x","./x"]}]}`,
		"ref 為選項": `{"projects":[{"name":"a",` + quoted + `,"ref":"--all"}]}`,
		"env 含數值": `{"projects":[{"name":"a",` + quoted + `,"env":["A=b"]}]}`,
		"空命令":     check(`"command":[]`),
		"dir 跳出":  check(`"command":["true"],"dir":"a/../../b"`),
		"timeout": check(`"command":["true"],"timeout":"0s"`),
	}
	for name, content := range cases {
		dir := tempDir(t)
		writeFiles(t, dir, files{"c.json": content})
		out := filepath.Join(dir, "out")
		var stderr bytes.Buffer
		if code := Main(t.Context(), []string{"inventory", "-config", filepath.Join(dir, "c.json"), "-out", out}, &stderr, &stderr); code != 2 {
			t.Errorf("%s：結束代碼 %d", name, code)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s：不應建立輸出目錄", name)
		}
	}
}

func TestArguments(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, files{"go.mod": goMod("app", "")})
	linked := filepath.Join(tempDir(t), "linked")
	testGit(t, repo, "worktree", "add", "-q", "--detach", linked)
	dir := tempDir(t)
	writeFiles(t, dir, files{
		"c.json":      `{"projects":[{"name":"a","repo":"` + linked + `"}]}`,
		"used/file":   "x",
		"placeholder": "",
	})
	if err := os.Symlink(repo, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	c, out := filepath.Join(dir, "c.json"), filepath.Join(dir, "out")
	for _, args := range [][]string{
		{},
		{"deploy", "-config", c, "-out", out},
		{"prepare", "-config", c, "-out", out},
		{"prepare", "-config", c, "-out", out, "-rudy", "latest"},
		{"prepare", "-config", c, "-out", out, "-rudy", "v0.1.0", "-corgi", "main"},
		{"inventory", "-config", c, "-out", out, "extra"},
		{"inventory", "-config", c},
		{"inventory", "-config", c, "-out", filepath.Join(dir, "used")},
		{"inventory", "-config", c, "-out", filepath.Join(linked, "out")},
		{"inventory", "-config", c, "-out", filepath.Join(repo, "deep", "out")},
		{"inventory", "-config", c, "-out", filepath.Join(dir, "link", "out")},
	} {
		if code := Main(t.Context(), args, &bytes.Buffer{}, &bytes.Buffer{}); code != 2 {
			t.Errorf("%v：結束代碼 %d", args, code)
		}
	}
	if s := testGit(t, repo, "status", "--porcelain"); s != "" {
		t.Errorf("儲存庫被寫入：%s", s)
	}
}

func TestCheckEnvironment(t *testing.T) {
	environ := []string{"PATH=/bin", "HOME=/h", "TZ=UTC", "TOKEN=x", "DB=y", "GOWORK=/w", "GOFLAGS=-v"}
	got := strings.Join(checkEnv(environ, map[string]string{"GOPROXY": "p"}, []string{"DB", "GOWORK"}, []string{"TMPDIR=/t"}), "\n")
	for _, want := range []string{"PATH=/bin", "HOME=/h", "TZ=UTC", "DB=y", "GOPROXY=p", "TMPDIR=/t", "GOFLAGS=-modcacherw"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %s", want)
		}
	}
	for _, reject := range []string{"TOKEN", "GOWORK", "GOFLAGS=-v"} {
		if strings.Contains(got, reject) {
			t.Errorf("不應包含 %s", reject)
		}
	}
	listed := checkEnv(environ, nil, []string{"GOFLAGS"}, nil)
	if slices.Index(listed, "GOFLAGS=-v") < slices.Index(listed, goFlags) {
		t.Errorf("列出 GOFLAGS 時應採執行者的值：%v", listed)
	}
}
