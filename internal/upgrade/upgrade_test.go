//go:build unix

package upgrade

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// snapshotTree 記錄每個檔案的內容、權限與修改時間，用來確認來源完全不變。
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	all := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		content := ""
		if info.Mode().IsRegular() {
			content = readFile(t, path)
		}
		all[path] = info.Mode().String() + info.ModTime().String() + content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func wantUnchanged(t *testing.T, root string, before map[string]string) {
	t.Helper()
	after := snapshotTree(t, root)
	for path, content := range before {
		if after[path] != content {
			t.Errorf("來源改變：%s", path)
		}
		delete(after, path)
	}
	for path := range after {
		t.Errorf("來源新增：%s", path)
	}
}

func TestPrepareUpgradesWithoutTouchingSource(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, merge(rudyModule("app", "v0.0.1"), files{".gitattributes": "* filter=trap\n", "data": "one"}))
	testGo(t, repo, "mod", "tidy")
	commitAll(t, repo)
	testGit(t, repo, "remote", "add", "origin", "https://user:password@example.com/x.git")
	testGit(t, repo, "worktree", "add", "-q", "-b", "other", filepath.Join(tempDir(t), "linked"))
	// 來源的掛鉤、篩選程式與檔案監看一旦執行就會留下檔案。
	trap := filepath.Join(tempDir(t), "trapped")
	hook := "#!/bin/sh\ntouch " + trap + "\ncat\n"
	for _, name := range []string{"post-checkout", "reference-transaction", "pre-commit", "fsmonitor"} {
		path := filepath.Join(repo, ".git", "hooks", name)
		writeFiles(t, filepath.Dir(path), files{name: hook})
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	program := filepath.Join(repo, ".git", "hooks", "fsmonitor")
	for _, kv := range [][2]string{{"filter.trap.clean", program}, {"filter.trap.smudge", program}, {"filter.trap.required", "true"},
		{"core.fsmonitor", program}, {"uploadpack.packObjectsHook", program}} {
		testGit(t, repo, "config", kv[0], kv[1])
	}
	// 同長度的修改會讓 git status 需要讀取內容，並想更新索引。
	writeFiles(t, repo, files{"data": "two", "untracked": "x"})
	before := snapshotTree(t, repo)

	r, p := prepare(t, repo, projectConfig{
		Env: []string{"UPGRADE_TEST_LISTED"},
		Checks: []checkConfig{
			shell("env", `env; test -z "$UPGRADE_TEST_SECRET" && test "$GOFLAGS" = -modcacherw && test "$UPGRADE_TEST_LISTED" = listed-value && go build ./...`),
			shell("pollute", `echo junk > junk.txt; echo '// junk' >> go.mod; echo junk >> app.go; rm data; git -c user.name=x -c user.email=x@example.com commit -qam junk`),
		},
	}, "v0.1.0")
	wantUnchanged(t, repo, before)
	if _, err := os.Stat(trap); err == nil {
		t.Error("執行了來源儲存庫的掛鉤或設定")
	}
	wantStatus(t, p, "passed")
	if r.code != 0 || !p.SourceDirty || len(p.Warnings) != 1 || p.Commit != strings.TrimSpace(testGit(t, repo, "rev-parse", "HEAD")) {
		t.Errorf("code=%d %+v", r.code, p)
	}
	m := p.Modules[0]
	if m.Before.Rudy.Actual != "v0.0.1" || m.After.Rudy.Actual != "v0.1.0" || m.After.Rudy.Declared != "v0.1.0" || m.Source != "module" {
		t.Errorf("模組 %+v", m)
	}
	if !slices.Equal(p.ChangedFiles, []string{"go.mod", "go.sum"}) || p.Patch != "app/upgrade.patch" {
		t.Errorf("變更 %v %s", p.ChangedFiles, p.Patch)
	}
	fresh := filepath.Join(tempDir(t), "fresh")
	if err := copyCommit(t.Context(), repo, p.Commit, fresh, nil); err != nil {
		t.Fatal(err)
	}
	testGit(t, fresh, "apply", filepath.Join(r.out, p.Patch))
	if got := readFile(t, filepath.Join(fresh, "go.mod")); !strings.Contains(got, "rudy v0.1.0") || strings.Contains(got, "junk") {
		t.Errorf("修補檔內容錯誤：%s", got)
	}
	copied := filepath.Join(r.out, "app", "repo")
	if testGit(t, copied, "remote") != "" || readFile(t, filepath.Join(copied, "go.mod")) != readFile(t, filepath.Join(fresh, "go.mod")) {
		t.Error("隔離副本不應有遠端，且須保留更新結果")
	}
	for _, name := range []string{"report.json", "report.md"} {
		text := readFile(t, filepath.Join(r.out, name))
		for _, secret := range []string{"secret-value", "listed-value", "password", "file://"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s 含有 %s", name, secret)
			}
		}
	}
	if err := os.RemoveAll(r.out); err != nil {
		t.Errorf("輸出目錄無法直接刪除：%v", err)
	}
}

func TestProjectsAreIndependent(t *testing.T) {
	t.Parallel()
	old := newRepo(t, rudyModule("app", "v0.0.1"))
	testGo(t, old, "mod", "tidy")
	commitAll(t, old)
	linkedDir := newRepo(t, merge(under("real", rudyModule("app", "v0.0.1"))))
	if err := os.Symlink("real", filepath.Join(linkedDir, "link")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, linkedDir)
	plain := newRepo(t, files{"go.mod": goMod("plain", "")})
	counter := filepath.Join(tempDir(t), "ran")
	ok, fails := shell("ok", "true"), shell("always", "echo output-text; exit 3")
	regress := shell("regress", "grep -q v0.0.1 go.mod")
	r := run(t, t.Context(), []projectConfig{
		{Name: "no-ref", Repo: old, Ref: "absent", Checks: []checkConfig{ok}},
		{Name: "no-module", Repo: old, Modules: []string{"absent"}},
		{Name: "symlink", Repo: linkedDir, Modules: []string{"link"}},
		{Name: "no-dir", Repo: old, Checks: []checkConfig{{Name: "c", Dir: "absent", Command: []string{"true"}}}},
		{Name: "plain", Repo: plain, Checks: []checkConfig{shell("c", "touch "+counter)}},
		{Name: "failing", Repo: old, Checks: []checkConfig{fails, regress, {Name: "missing", Command: []string{"./absent"}}}},
		{Name: "unverified", Repo: old},
	}, "prepare", "-rudy", "v0.1.0")
	for i, name := range []string{"no-ref", "no-module", "symlink", "no-dir"} {
		wantStatus(t, r.Projects[i], "failed", "prepare_failed")
		if r.Projects[i].Name != name {
			t.Errorf("順序錯誤：%s", r.Projects[i].Name)
		}
	}
	wantStatus(t, r.Projects[4], "skipped")
	wantStatus(t, r.Projects[5], "failed", "checks_failed", "checks_failed", "checks_failed")
	wantStatus(t, r.Projects[6], "unverified", "checks_missing")
	if _, err := os.Stat(counter); err == nil {
		t.Error("略過的專案不應執行檢查")
	}
	checks := r.Projects[5].Checks
	if checks[0].Before.Status != "failed" || checks[0].After.ExitCode != 3 || checks[1].Before.Status != "passed" ||
		checks[1].After.Status != "failed" || checks[2].After.ExitCode != -1 || len(r.Projects[5].Warnings) != 2 {
		t.Errorf("檢查結果錯誤")
	}
	if r.code != 1 || strings.Contains(readFile(t, filepath.Join(r.out, "report.json")), "output-text") {
		t.Error("結束代碼錯誤，或報告收錄了命令輸出")
	}
}

func TestTargetConflicts(t *testing.T) {
	t.Parallel()
	replace := func(line string) files {
		return merge(rudyModule("app", "v0.0.1"), files{
			"go.mod":      goMod("app", "require "+rudyPath+" v0.0.1\n\nreplace "+line+"\n"),
			"fork/go.mod": "module " + rudyPath + "\n\ngo 1.26.0\n", "fork/rudy.go": "package rudy\n",
		})
	}
	legacy := files{"go.mod": goMod("app", "require (\n\t"+rudyPath+" v0.0.1\n\t"+legacyCorgiPath+" v0.1.0\n)\n")}
	for name, c := range map[string]struct {
		files   files
		version string
		status  string
		codes   []string
	}{
		"local":     {replace(rudyPath + " => ./fork"), "v0.1.0", "blocked", []string{"replace_active"}},
		"outside":   {replace(rudyPath + " => ../missing"), "v0.1.0", "blocked", []string{"replace_active"}},
		"other":     {replace(rudyPath + " v0.0.1 => " + rudyPath + " v0.2.0"), "v0.1.0", "blocked", []string{"replace_active"}},
		"future":    {replace(rudyPath + " v0.1.0 => ./fork"), "v0.1.0", "blocked", []string{"replace_active"}},
		"inactive":  {replace(rudyPath + " v0.0.9 => ./fork"), "v0.1.0", "unverified", []string{"checks_missing"}},
		"legacy":    {legacy, "v0.1.0", "blocked", []string{"legacy_corgi_path"}},
		"downgrade": {rudyModule("app", "v0.2.0"), "v0.1.0", "blocked", []string{"downgrade"}},
		"absent":    {rudyModule("app", "v0.0.1"), "v0.9.0", "failed", []string{"update_failed"}},
		"unused":    {merge(rudyModule("app", "v0.0.1"), files{"app.go": "package app\n"}), "v0.1.0", "failed", []string{"version_mismatch"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, p := prepare(t, newRepo(t, c.files), projectConfig{}, c.version)
			wantStatus(t, p, c.status, c.codes...)
			if name == "inactive" && len(p.Warnings) != 1 {
				t.Errorf("提醒 %v", p.Warnings)
			}
			if c.status == "blocked" && p.Patch != "" {
				t.Error("受阻的專案不應有修補檔")
			}
		})
	}
}

func TestCorgiTarget(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, merge(
		under("both", files{"go.mod": goMod("both", "require (\n\t"+rudyPath+" v0.0.1\n\t"+corgiPath+" v0.1.0\n)\n"),
			"app.go": "package app\n\nimport (\n\t_ \"" + corgiPath + "\"\n\t_ \"" + rudyPath + "\"\n)\n"}),
		under("model", rudyModule("model", "v0.0.1")),
		under("sdk", files{"go.mod": goMod("sdk", "require "+corgiPath+" v0.1.0\n"), "app.go": "package app\n\nimport _ \"" + corgiPath + "\"\n"}),
	))
	for _, dir := range []string{"both", "model", "sdk"} {
		testGo(t, filepath.Join(repo, dir), "mod", "tidy")
	}
	commitAll(t, repo)
	config := projectConfig{Modules: []string{"both", "model", "sdk"}, Checks: []checkConfig{shell("build", "go build ./...")}}
	_, p := prepare(t, repo, config, "v0.1.0")
	wantStatus(t, p, "passed")
	if got := p.Modules[2].After.Corgi.Actual; got != "v0.1.0" || slices.Contains(p.ChangedFiles, "sdk/go.mod") {
		t.Errorf("未指定 -corgi 時不應更新，實際 %s", got)
	}
	_, p = prepare(t, repo, config, "v0.1.0", "-corgi", "v0.2.0")
	wantStatus(t, p, "passed")
	if p.Modules[0].After.Corgi.Actual != "v0.2.0" || p.Modules[2].After.Corgi.Actual != "v0.2.0" || p.Modules[2].After.Rudy != nil {
		t.Errorf("沒有更新 Corgi SDK")
	}
}

func TestVendor(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, merge(rudyModule("app", "v0.0.1"), files{".gitignore": "new_*\n"}))
	testGo(t, repo, "mod", "tidy")
	testGo(t, repo, "mod", "vendor")
	commitAll(t, repo)
	r, p := prepare(t, repo, projectConfig{Checks: []checkConfig{shell("build", "GOPROXY=off go build ./...")}}, "v0.1.0")
	wantStatus(t, p, "passed")
	if p.Modules[0].Source != "vendor" || p.Modules[0].After.Rudy.Actual != "v0.1.0" {
		t.Errorf("模組 %+v", p.Modules[0])
	}
	for _, name := range []string{"new_v0_0_1.go", "new_v0_1_0.go"} {
		if !slices.Contains(p.ChangedFiles, "vendor/"+rudyPath+"/"+name) {
			t.Errorf("修補檔缺少 %s：%v", name, p.ChangedFiles)
		}
	}
	if s := readFile(t, filepath.Join(r.out, "report.md")); !strings.Contains(s, "通過（`passed`）") {
		t.Error("report.md 缺少中文狀態與代碼")
	}
}

func TestWorkspaceWithVendor(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, merge(under("a", rudyModule("a", "v0.0.1")), under("b", rudyModule("b", "v0.0.1")),
		under("outsider", rudyModule("outsider", "v0.0.1")),
		files{"go.work": "go 1.26.0\n\nuse (\n\t./a\n\t./b\n)\n"}))
	for _, dir := range []string{"a", "b", "outsider"} {
		testGo(t, filepath.Join(repo, dir), "mod", "tidy")
	}
	testCommandWork := func(args ...string) {
		env := append(goEnv(os.Environ(), nil, isolatedEnv(tempDir(t))), "GOTMPDIR=", "TMPDIR="+tempDir(t))
		testCommand(t, repo, env, args...)
	}
	testCommandWork("go", "work", "vendor")
	// a 另有自己的 vendor，供關閉工作區的建置使用。
	testCommand(t, filepath.Join(repo, "a"), append(goEnv(os.Environ(), nil, isolatedEnv(tempDir(t))), "GOTMPDIR=", "GOWORK=off"), "go", "mod", "vendor")
	commitAll(t, repo)
	_, p := prepare(t, repo, projectConfig{Modules: []string{"a", "b", "outsider"}, Checks: []checkConfig{
		{Name: "workspace", Dir: "a", Command: []string{"go", "build", "./...", "example.com/b"}},
		{Name: "own-vendor", Dir: "a", Command: []string{"sh", "-c", "GOWORK=off GOPROXY=off go build ./..."}},
		{Name: "outsider", Dir: "outsider", Command: []string{"go", "build", "./..."}},
	}}, "v0.1.0")
	wantStatus(t, p, "passed")
	for i, want := range []bool{true, true, false} {
		m := p.Modules[i]
		if m.Workspace != want || (m.Source == "vendor") != want || m.After.Rudy.Actual != "v0.1.0" {
			t.Errorf("模組 %+v", m)
		}
	}
	for _, name := range []string{"vendor/modules.txt", "a/vendor/modules.txt"} {
		if !slices.Contains(p.ChangedFiles, name) {
			t.Errorf("沒有重新產生 %s", name)
		}
	}
}

func TestInventory(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, files{"go.mod": goMod("app", "require "+rudyPath+" v0.0.1\n\nreplace "+rudyPath+" => ../missing\n"), "app.go": useRudy})
	r := run(t, t.Context(), []projectConfig{{Name: "app", Repo: repo, Checks: []checkConfig{shell("c", "true")}}}, "inventory", "-rudy", "v0.1.0")
	p := r.Projects[0]
	wantStatus(t, p, "inventoried", "replace_active")
	want := []difference{{rudyPath, "v0.0.1", "v0.1.0"}}
	if m := p.Modules[0]; r.code != 0 || m.After != nil || !slices.Equal(m.Differences, want) || p.Checks[0].Before.Status != "not_run" {
		t.Errorf("code=%d %+v", r.code, m)
	}
}

func processGone(t *testing.T, pidFile string) {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(readFile(t, pidFile)))
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("子程序 %d 仍在執行", pid)
}

func TestTimeoutKillsProcessGroup(t *testing.T) {
	t.Parallel()
	pid := filepath.Join(tempDir(t), "pid")
	// 子程序不理會 SIGTERM，仍須隨群組結束。
	c := shell("slow", `sh -c 'trap "" TERM; echo $$ > `+pid+`; while :; do sleep 1; done' & wait`)
	c.limit = time.Second
	res := runCheck(t.Context(), c, "/", os.Environ(), filepath.Join(tempDir(t), "log"))
	if res.Status != "timeout" || res.ExitCode != -1 || res.Seconds < 1 {
		t.Errorf("結果 %+v", res)
	}
	processGone(t, pid)
}

func TestInterruptKeepsFinishedProjects(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, rudyModule("app", "v0.1.0"))
	testGo(t, repo, "mod", "tidy")
	commitAll(t, repo)
	pid := filepath.Join(tempDir(t), "pid")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if data, _ := os.ReadFile(pid); len(data) > 0 {
				cancel()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	r := run(t, ctx, []projectConfig{
		{Name: "done", Repo: repo, Checks: []checkConfig{shell("ok", "true")}},
		{Name: "running", Repo: repo, Checks: []checkConfig{shell("slow", "echo $$ > "+pid+"; exec sleep 60"), shell("next", "true")}},
		{Name: "waiting", Repo: repo},
	}, "prepare", "-rudy", "v0.1.0")
	wantStatus(t, r.Projects[0], "passed")
	wantStatus(t, r.Projects[1], "failed", "interrupted")
	wantStatus(t, r.Projects[2], "failed", "interrupted")
	if r.code != 1 || r.Projects[0].Patch != "" || r.Projects[1].Checks[1].Before.Status != "not_run" {
		t.Errorf("code=%d", r.code)
	}
	processGone(t, pid)
}

func TestLegacyCorgiPath(t *testing.T) {
	for path, want := range map[string]bool{
		corgiPath:                                false,
		legacyCorgiPath:                          true,
		"example.org/example/corgi/sdks/go":      false,
		"github.com/example/tools/corgi/sdks/go": false,
		"github.com/example/corgi/sdks/go/v2":    false,
	} {
		if got := isLegacyCorgiPath(path); got != want {
			t.Errorf("isLegacyCorgiPath(%q) = %t, want %t", path, got, want)
		}
	}
}
