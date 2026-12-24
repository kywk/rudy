// Package upgrade_test 是 RU-23 批次升級工具的黑箱驗收，只依 docs/tracking/p7.md（含補充約定）。
// 全部使用合成儲存庫與 file:// 模組代理，不連外網。
package upgrade_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	rudyPath   = "github.com/kywk/rudy"
	corgiPath  = "github.com/kywk/corgi/sdks/go"
	legacyPath = "github.com/whippet/corgi/sdks/go"
	target     = "v0.1.0"
)

var (
	suiteDir string // 本次測試的暫存根目錄
	toolBin  string
	proxyURL string
	slots    = make(chan struct{}, 4) // 同時執行的工具數量上限
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "upgrade-qa-")
	if err != nil {
		fmt.Println(err)
		return 1
	}
	suiteDir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer removeAll(suiteDir)

	toolBin = filepath.Join(suiteDir, "rudy-upgrade")
	build := exec.Command("go", "build", "-o", toolBin, "./cmd/rudy-upgrade")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Printf("建置 ./cmd/rudy-upgrade 失敗：%v\n%s", err, out)
		return 1
	}
	if err := writeProxy(filepath.Join(suiteDir, "proxy")); err != nil {
		fmt.Println(err)
		return 1
	}
	proxyURL = "file://" + filepath.Join(suiteDir, "proxy")
	return m.Run()
}

// removeAll 先放寬唯讀的模組快取再刪除。
func removeAll(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(suiteDir, "case-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAll(dir) })
	return dir
}

// --- 合成模組代理 ---

func writeProxy(root string) error {
	sdk := func(path, v string) error {
		return writeModule(root, path, v, map[string]string{
			"go.mod": "module " + path + "\n\ngo 1.26.0\n",
			"sdk.go": "package corgi\n\nconst Version = \"" + v + "\"\n",
		})
	}
	for _, v := range []string{"v0.0.1", "v0.1.0", "v0.2.0"} {
		if err := sdk(corgiPath, v); err != nil {
			return err
		}
	}
	if err := sdk(legacyPath, "v0.0.1"); err != nil {
		return err
	}
	for v, corgi := range map[string]string{"v0.0.1": "v0.0.1", "v0.1.0": "v0.1.0", "v0.2.0": "v0.1.0"} {
		files := rudyFiles(v, corgi)
		// v0.0.1 有 v0.1.0 刪除的檔案，v0.1.0 起新增原始檔與二進位檔，供 vendor 修補檔驗證。
		if v == "v0.0.1" {
			files["removed.go"] = "package rudy\n\nconst Removed = true\n"
		} else {
			files["added.go"] = "package rudy\n\nconst Added = true\n"
			files["blob.bin"] = "\x00\x01\x02\xff" + v
		}
		if err := writeModule(root, rudyPath, v, files); err != nil {
			return err
		}
	}
	return nil
}

func rudyFiles(v, corgi string) map[string]string {
	return map[string]string{
		"go.mod":  "module " + rudyPath + "\n\ngo 1.26.0\n\nrequire " + corgiPath + " " + corgi + "\n",
		"rudy.go": "package rudy\n\nimport corgi \"" + corgiPath + "\"\n\nconst Version = \"" + v + "\"\n\nconst Corgi = corgi.Version\n",
	}
}

func writeModule(root, path, v string, files map[string]string) error {
	dir := filepath.Join(root, path, "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(path + "@" + v + "/" + name)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(body)); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	list, _ := os.ReadFile(filepath.Join(dir, "list"))
	for name, body := range map[string][]byte{
		"list":      append(list, []byte(v+"\n")...),
		v + ".info": []byte(`{"Version":"` + v + `","Time":"2026-01-01T00:00:00Z"}`),
		v + ".mod":  []byte(files["go.mod"]),
		v + ".zip":  buf.Bytes(),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// --- 合成消費端儲存庫 ---

// baseEnv 去除執行者的 Go 與 Git 設定，只留合成代理。
func baseEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GO") && !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	env = append(env,
		"GOPROXY="+proxyURL, "GOSUMDB=off", "GOTOOLCHAIN=local", "GOENV=off",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=qa", "GIT_AUTHOR_EMAIL=qa@example.invalid",
		"GIT_COMMITTER_NAME=qa", "GIT_COMMITTER_EMAIL=qa@example.invalid",
	)
	return append(env, extra...)
}

func cmd(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	c := exec.Command(name, args...)
	c.Dir, c.Env = dir, env
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%s %v（%s）：%v\n%s%s", name, args, dir, err, out, stderr.String())
	}
	return string(out)
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return cmd(t, dir, baseEnv(), "git", args...)
}

func goCmd(t *testing.T, dir, gowork string, args ...string) string {
	t.Helper()
	env := baseEnv("GOWORK="+gowork, "GOFLAGS=-modcacherw",
		"GOMODCACHE="+filepath.Join(suiteDir, "fixture-mod"), "GOCACHE="+filepath.Join(suiteDir, "fixture-cache"))
	return cmd(t, dir, env, "go", args...)
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// consumer 回傳一個模組的檔案。requires 為「路徑 版本」，使用到的套件才匯入。
func consumer(dir, module string, requires []string, extra string) map[string]string {
	mod := "module " + module + "\n\ngo 1.26.0\n"
	var imports, consts string
	for i, r := range requires {
		mod += "\nrequire " + r + "\n"
		imports += fmt.Sprintf("import p%d %q\n", i, strings.Fields(r)[0])
		consts += fmt.Sprintf("const V%d = p%d.Version\n", i, i)
	}
	src := "package app\n\n" + imports + consts
	return map[string]string{
		filepath.Join(dir, "go.mod"): mod + extra,
		filepath.Join(dir, "app.go"): src,
	}
}

func rudyAt(v string) []string { return []string{rudyPath + " " + v} }

func merge(maps ...map[string]string) map[string]string {
	all := map[string]string{}
	for _, m := range maps {
		for k, v := range m {
			all[k] = v
		}
	}
	return all
}

type repoSpec struct {
	files  map[string]string
	tidy   []string // 需要 go mod tidy 的模組
	vendor bool
}

func single(v string) repoSpec {
	return repoSpec{files: consumer(".", "example.invalid/app", rudyAt(v), ""), tidy: []string{"."}}
}

func makeRepo(t *testing.T, s repoSpec) string {
	t.Helper()
	dir := filepath.Join(tempDir(t), "src")
	write(t, dir, s.files)
	for _, m := range s.tidy {
		goCmd(t, filepath.Join(dir, m), "off", "mod", "tidy")
	}
	if s.vendor {
		if _, ok := s.files["go.work"]; ok {
			goCmd(t, dir, filepath.Join(dir, "go.work"), "work", "vendor")
		} else {
			goCmd(t, dir, "off", "mod", "vendor")
		}
	}
	git(t, dir, "init", "-q", "-b", "main")
	commit(t, dir)
	return dir
}

func commit(t *testing.T, dir string) {
	t.Helper()
	git(t, dir, "add", "-A", "-f")
	git(t, dir, "commit", "-q", "-m", "fixture")
}

// --- 執行工具與解讀報告 ---

type check struct {
	Name    string   `json:"name"`
	Dir     string   `json:"dir,omitempty"`
	Command []string `json:"command"`
	Timeout string   `json:"timeout,omitempty"`
}

type project struct {
	Name    string   `json:"name"`
	Repo    string   `json:"repo"`
	Ref     string   `json:"ref,omitempty"`
	Modules []string `json:"modules,omitempty"`
	Checks  []check  `json:"checks,omitempty"`
	Env     []string `json:"env,omitempty"`
}

func sh(name, script string) check {
	return check{Name: name, Command: []string{"/bin/sh", "-c", script}}
}

func goBuild() check { return check{Name: "build", Command: []string{"go", "build", "./..."}} }

type versionInfo struct {
	Declared, Actual, Replace string
	Indirect                  bool
}

type moduleState struct {
	Go, Toolchain string
	Rudy, Corgi   *versionInfo
}

type difference struct{ Module, Actual, Target string }

type checkRun struct {
	Status   string
	ExitCode int
	Seconds  float64
	Log      string
}

type projectReport struct {
	Name, Status string
	Reasons      []struct{ Code, Message string }
	Commit       string
	SourceDirty  bool
	Modules      []struct {
		Dir, Path     string
		Workspace     bool
		Source        string
		Before, After *moduleState
		Differences   []difference
	}
	Checks []struct {
		Name          string
		Before, After *checkRun
	}
	Patch        string
	ChangedFiles []string
	Warnings     []any
}

type report struct {
	Command, StartedAt string
	Target             struct{ Rudy, Corgi string }
	Projects           []projectReport
}

type result struct {
	code           int
	out            string
	output         string // 工具本身的標準輸出與錯誤
	report         report
	rawJSON, rawMD string
}

func writeConfig(t *testing.T, projects []project) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"projects": projects})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(tempDir(t), "projects.json")
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// start 啟動工具。回傳的 wait 等待結束並讀取報告。
func start(t *testing.T, env []string, args ...string) (*exec.Cmd, func() (int, string)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	c := exec.CommandContext(ctx, toolBin, args...)
	c.Env = env
	c.Dir = tempDir(t)
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	if err := c.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	return c, func() (int, string) {
		defer cancel()
		err := c.Wait()
		if ctx.Err() != nil {
			t.Fatalf("工具逾時未結束\n%s", buf.String())
		}
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatalf("等待工具：%v\n%s", err, buf.String())
		}
		return c.ProcessState.ExitCode(), buf.String()
	}
}

func readReport(t *testing.T, r *result) {
	t.Helper()
	js, err := os.ReadFile(filepath.Join(r.out, "report.json"))
	if err != nil {
		t.Fatalf("沒有 report.json（結束代碼 %d）：%v\n%s", r.code, err, r.output)
	}
	md, err := os.ReadFile(filepath.Join(r.out, "report.md"))
	if err != nil {
		t.Fatalf("沒有 report.md：%v\n%s", err, r.output)
	}
	r.rawJSON, r.rawMD = string(js), string(md)
	if err := json.Unmarshal(js, &r.report); err != nil {
		t.Fatalf("report.json：%v\n%s", err, js)
	}
}

// upgrade 以新的輸出目錄執行子命令並讀取報告。
func upgrade(t *testing.T, env []string, sub string, projects []project, args ...string) *result {
	t.Helper()
	out := filepath.Join(tempDir(t), "out")
	all := append([]string{sub, "-config", writeConfig(t, projects), "-out", out}, args...)
	slots <- struct{}{}
	defer func() { <-slots }()
	_, wait := start(t, env, all...)
	r := &result{out: out}
	r.code, r.output = wait()
	readReport(t, r)
	names := make([]string, len(r.report.Projects))
	for i, p := range r.report.Projects {
		names[i] = p.Name
	}
	want := make([]string, len(projects))
	for i, p := range projects {
		want[i] = p.Name
	}
	if !slices.Equal(names, want) {
		t.Fatalf("專案順序 %v，應為 %v", names, want)
	}
	if r.report.Command != sub || r.report.StartedAt == "" {
		t.Errorf("command=%q startedAt=%q", r.report.Command, r.report.StartedAt)
	}
	for _, p := range r.report.Projects {
		if !strings.Contains(r.rawMD, p.Name) || !strings.Contains(r.rawMD, p.Status) {
			t.Errorf("report.md 未列出 %s 與狀態代碼 %s", p.Name, p.Status)
		}
		if p.Patch != "" && filepath.IsAbs(p.Patch) {
			t.Errorf("patch 應為相對路徑：%q", p.Patch)
		}
	}
	return r
}

func (r *result) project(t *testing.T, name string) projectReport {
	t.Helper()
	for _, p := range r.report.Projects {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("報告沒有 %s", name)
	return projectReport{}
}

func (p projectReport) codes() []string {
	var codes []string
	for _, r := range p.Reasons {
		codes = append(codes, r.Code)
	}
	return codes
}

// expect 核對狀態；codes 任一出現即可，未給代表不檢查。
func expect(t *testing.T, p projectReport, status string, codes ...string) {
	t.Helper()
	if p.Status != status {
		t.Errorf("%s：status=%q（%+v），應為 %q", p.Name, p.Status, p.Reasons, status)
	}
	if len(codes) > 0 && !slices.ContainsFunc(codes, func(c string) bool { return slices.Contains(p.codes(), c) }) {
		t.Errorf("%s：reasons=%v，應含 %v", p.Name, p.codes(), codes)
	}
}

func checkStatus(r *checkRun) string {
	if r == nil {
		return "null"
	}
	return r.Status
}

func expectChecks(t *testing.T, p projectReport, want ...[2]string) {
	t.Helper()
	if len(p.Checks) != len(want) {
		t.Errorf("%s：checks=%d 筆，應為 %d", p.Name, len(p.Checks), len(want))
		return
	}
	for i, c := range p.Checks {
		if got := [2]string{checkStatus(c.Before), checkStatus(c.After)}; got != want[i] {
			t.Errorf("%s/%s：前後=%v，應為 %v", p.Name, c.Name, got, want[i])
		}
	}
}

func expectNoPatch(t *testing.T, p projectReport) {
	t.Helper()
	if p.Patch != "" || len(p.ChangedFiles) != 0 {
		t.Errorf("%s：不應有變更，patch=%q changedFiles=%v", p.Name, p.Patch, p.ChangedFiles)
	}
}

// applyPatch 把修補檔套到指定提交的新副本，回傳目錄並核對 changedFiles。
func applyPatch(t *testing.T, r *result, p projectReport, source string) string {
	t.Helper()
	if p.Patch != p.Name+"/upgrade.patch" {
		t.Fatalf("%s：patch=%q", p.Name, p.Patch)
	}
	dir := filepath.Join(tempDir(t), "apply")
	git(t, suiteDir, "clone", "-q", "--no-local", source, dir)
	git(t, dir, "checkout", "-q", p.Commit)
	git(t, dir, "apply", "--index", filepath.Join(r.out, p.Patch))
	files := strings.Fields(git(t, dir, "diff", "--cached", "--no-renames", "--name-only"))
	got := slices.Clone(p.ChangedFiles)
	slices.Sort(files)
	slices.Sort(got)
	if !slices.Equal(files, got) {
		t.Errorf("%s：changedFiles=%v，修補檔實際為 %v", p.Name, got, files)
	}
	return dir
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// snapshot 記錄來源的工作樹內容、索引、引用、設定與工作樹清單。
func snapshot(t *testing.T, repo string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			fmt.Fprintf(&b, "dir %s\n", p)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			dest, err := os.Readlink(p)
			fmt.Fprintf(&b, "link %s %s\n", p, dest)
			return err
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "file %s %v %q\n", p, info.Mode(), body)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"ls-files", "--stage", "-v"}, {"show-ref", "--head"}, {"symbolic-ref", "HEAD"},
		{"worktree", "list", "--porcelain"}, {"config", "--local", "--list"}, {"stash", "list"},
		{"status", "--porcelain", "--untracked-files=all"},
	} {
		b.WriteString(git(t, repo, args...))
	}
	return b.String()
}

// waitFile 等檔案出現且有內容。
func waitFile(t *testing.T, path string) string {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(b), "\n") {
			return string(b)
		}
	}
	t.Fatalf("等不到 %s", path)
	return ""
}

func expectDead(t *testing.T, pids string) {
	t.Helper()
	for _, field := range strings.Fields(pids) {
		var pid int
		if _, err := fmt.Sscan(field, &pid); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for syscall.Kill(pid, 0) == nil {
			if time.Now().After(deadline) {
				t.Errorf("子程序 %d 仍在執行", pid)
				_ = syscall.Kill(pid, syscall.SIGKILL) // 本測試自己啟動的程序
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
