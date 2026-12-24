package upgrade_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A25：多專案中注入各類失敗，逐案結果互不影響。
func TestPrepareMixedProjects(t *testing.T) {
	t.Parallel()
	broken := repoSpec{files: map[string]string{"go.mod": "module example.invalid/bad\n\nrequire (\n"}}
	noRudy := repoSpec{files: map[string]string{
		"go.mod": "module example.invalid/plain\n\ngo 1.26.0\n",
		"app.go": "package app\n",
	}}
	notTarget := sh("not-target", `while read -r line; do case "$line" in *"rudy v0.1.0"*) exit 7;; esac; done < go.mod`)
	projects := []project{
		{Name: "broken", Repo: makeRepo(t, broken), Checks: []check{sh("true", "exit 0")}},
		{Name: "ok", Repo: makeRepo(t, single("v0.0.1")), Checks: []check{goBuild()}},
		{Name: "fail-before", Repo: makeRepo(t, single("v0.0.1")), Checks: []check{sh("always", "exit 3")}},
		{Name: "fail-after", Repo: makeRepo(t, single("v0.0.1")), Checks: []check{notTarget, goBuild()}},
		{Name: "no-checks", Repo: makeRepo(t, single("v0.0.1"))},
		{Name: "no-rudy", Repo: makeRepo(t, noRudy), Checks: []check{sh("true", "exit 0")}},
		{Name: "current", Repo: makeRepo(t, single(target)), Checks: []check{goBuild()}},
	}
	// 不得繼承 GOFLAGS、GOWORK；快取須每案獨立，不寫入執行者的快取。
	sentinel := tempDir(t)
	env := baseEnv("GOFLAGS=-tags=leaked -mod=vendor", "GOWORK="+filepath.Join(sentinel, "missing.work"),
		"GOMODCACHE="+filepath.Join(sentinel, "mod"), "GOCACHE="+filepath.Join(sentinel, "cache"))
	r := upgrade(t, env, "prepare", projects, "-rudy", target)
	if r.code != 1 {
		t.Errorf("結束代碼 %d，應為 1\n%s", r.code, r.output)
	}
	if r.report.Target.Rudy != target || r.report.Target.Corgi != "" {
		t.Errorf("target=%+v", r.report.Target)
	}
	if entries, _ := os.ReadDir(sentinel); len(entries) != 0 {
		t.Errorf("寫入了執行者的快取：%v", entries)
	}

	p := r.project(t, "broken")
	expect(t, p, "failed", "prepare_failed", "update_failed")
	expectNoPatch(t, p)

	p = r.project(t, "ok")
	expect(t, p, "passed")
	expectChecks(t, p, [2]string{"passed", "passed"})
	if len(p.Commit) != 40 || p.SourceDirty {
		t.Errorf("commit=%q sourceDirty=%v", p.Commit, p.SourceDirty)
	}
	if len(p.Modules) != 1 {
		t.Fatalf("modules=%+v", p.Modules)
	}
	m := p.Modules[0]
	if m.Dir != "." || m.Path != "example.invalid/app" || m.Workspace || m.Source != "module" || m.Before == nil || m.After == nil {
		t.Fatalf("module=%+v", m)
	}
	for _, s := range []struct {
		state       *moduleState
		rudy, corgi string
	}{{m.Before, "v0.0.1", "v0.0.1"}, {m.After, target, target}} {
		if s.state.Go != "1.26.0" || s.state.Rudy == nil || s.state.Corgi == nil {
			t.Fatalf("state=%+v", s.state)
		}
		if s.state.Rudy.Actual != s.rudy || s.state.Rudy.Declared != s.rudy || s.state.Rudy.Indirect || s.state.Rudy.Replace != "" {
			t.Errorf("rudy=%+v，應為 %s", s.state.Rudy, s.rudy)
		}
		if s.state.Corgi.Actual != s.corgi || !s.state.Corgi.Indirect {
			t.Errorf("corgi=%+v，應為間接 %s", s.state.Corgi, s.corgi)
		}
	}
	for _, c := range p.Checks {
		for _, run := range []*checkRun{c.Before, c.After} {
			if run == nil {
				continue
			}
			if filepath.IsAbs(run.Log) || !strings.HasPrefix(filepath.Clean(run.Log), filepath.Join(p.Name, "logs")+string(filepath.Separator)) {
				t.Errorf("log=%q 應為 %s/logs/ 下的相對路徑", run.Log, p.Name)
			} else if _, err := os.Stat(filepath.Join(r.out, run.Log)); err != nil {
				t.Errorf("log：%v", err)
			}
		}
	}

	p = r.project(t, "fail-before")
	expect(t, p, "failed", "checks_failed")
	expectChecks(t, p, [2]string{"failed", "failed"})
	if len(p.Checks) == 1 && p.Checks[0].Before != nil && p.Checks[0].Before.ExitCode != 3 {
		t.Errorf("exitCode=%d，應為 3", p.Checks[0].Before.ExitCode)
	}

	p = r.project(t, "fail-after")
	expect(t, p, "failed", "checks_failed")
	expectChecks(t, p, [2]string{"passed", "failed"}, [2]string{"passed", "passed"})

	p = r.project(t, "no-checks")
	expect(t, p, "unverified", "checks_missing")
	if p.Patch == "" {
		t.Error("no-checks：更新成功應有修補檔")
	}

	p = r.project(t, "no-rudy")
	expect(t, p, "skipped")
	expectNoPatch(t, p)

	p = r.project(t, "current")
	expect(t, p, "passed")
	expectNoPatch(t, p)
}

// A25：生效的替換、舊路徑與降版擋下；未生效的限定版本替換只提醒。
func TestReplacementsAndBlocked(t *testing.T) {
	t.Parallel()
	local := func(dir string) map[string]string {
		m := map[string]string{}
		for name, body := range rudyFiles("v0.0.1", "v0.0.1") {
			m[filepath.Join(dir, name)] = body
		}
		return m
	}
	localSDK := map[string]string{
		"sdk/go.mod": "module " + corgiPath + "\n\ngo 1.26.0\n",
		"sdk/sdk.go": "package corgi\n\nconst Version = \"local\"\n",
	}
	app := func(requires []string, extra string, more ...map[string]string) repoSpec {
		return repoSpec{files: merge(append(more, consumer(".", "example.invalid/app", requires, extra))...), tidy: []string{"."}}
	}
	work := func(extra string, more ...map[string]string) repoSpec {
		s := app(rudyAt("v0.0.1"), "", more...)
		s.files["go.work"] = "go 1.26.0\n\nuse .\n" + extra
		return s
	}
	multi := repoSpec{
		files: merge(local("local"),
			consumer("a", "example.invalid/a", rudyAt("v0.0.1"), ""),
			consumer("b", "example.invalid/b", rudyAt("v0.0.1"), "\nreplace "+rudyPath+" => ../local\n")),
		tidy: []string{"a", "b"},
	}
	cases := []struct {
		name    string
		spec    repoSpec
		modules []string
		code    string // 空字串代表不應擋下
	}{
		{"gomod-replace", app(rudyAt("v0.0.1"), "\nreplace "+rudyPath+" => ./local\n", local("local")), nil, "replace_active"},
		{"gomod-versioned-active", app(rudyAt("v0.0.1"), "\nreplace "+rudyPath+" v0.0.1 => ./local\n", local("local")), nil, "replace_active"},
		{"gowork-replace", work("\nreplace "+rudyPath+" => ./local\n", local("local")), nil, "replace_active"},
		{"corgi-replace", app(rudyAt("v0.0.1"), "\nreplace "+corgiPath+" => ./sdk\n", localSDK), nil, "replace_active"},
		{"second-module", multi, []string{"a", "b"}, "replace_active"},
		{"legacy-corgi", app([]string{rudyPath + " v0.0.1", legacyPath + " v0.0.1"}, ""), nil, "legacy_corgi_path"},
		{"downgrade", app(rudyAt("v0.2.0"), ""), nil, "downgrade"},
		{"gomod-target-only", app(rudyAt("v0.0.1"), "\nreplace "+rudyPath+" "+target+" => ./local\n", local("local")), nil, "replace_active"},
		{"gowork-target-only", work("\nreplace "+rudyPath+" "+target+" => ./local\n", local("local")), nil, "replace_active"},
		{"gomod-inactive", app(rudyAt("v0.0.1"), "\nreplace "+rudyPath+" v0.0.9 => ./local\n", local("local")), nil, ""},
		{"gowork-inactive", work("\nreplace "+rudyPath+" v0.0.9 => ./local\n", local("local")), nil, ""},
	}
	var projects []project
	for _, c := range cases {
		projects = append(projects, project{Name: c.name, Repo: makeRepo(t, c.spec), Modules: c.modules, Checks: []check{sh("true", "exit 0")}})
	}
	for _, sub := range []string{"inventory", "prepare"} {
		t.Run(sub, func(t *testing.T) {
			t.Parallel()
			r := upgrade(t, baseEnv(), sub, projects, "-rudy", target)
			wantCode := map[string]int{"inventory": 0, "prepare": 1}[sub]
			if r.code != wantCode {
				t.Errorf("結束代碼 %d，應為 %d\n%s", r.code, wantCode, r.output)
			}
			for _, c := range cases {
				p := r.project(t, c.name)
				targetOnly := strings.HasSuffix(c.name, "-target-only")
				if targetOnly && sub == "inventory" {
					// 目標版本的替換約定在更新前判定，盤點只核對不產生變更。
					expect(t, p, "inventoried")
					expectNoPatch(t, p)
					continue
				}
				switch {
				case sub == "inventory":
					expect(t, p, "inventoried")
					expectNoPatch(t, p)
				case c.code != "":
					expect(t, p, "blocked")
					expectNoPatch(t, p)
				default:
					expect(t, p, "passed")
					applyPatch(t, r, p, projects[slices.IndexFunc(projects, func(x project) bool { return x.Name == c.name })].Repo)
				}
				if c.code != "" && !slices.Contains(p.codes(), c.code) {
					t.Errorf("%s：reasons=%v，應含 %s", c.name, p.codes(), c.code)
				}
				if c.code == "" {
					if slices.Contains(p.codes(), "replace_active") {
						t.Errorf("%s：未生效的替換不應擋下", c.name)
					}
					if len(p.Warnings) == 0 {
						t.Errorf("%s：未生效的替換應列提醒", c.name)
					}
				}
				if c.code == "replace_active" && !targetOnly {
					found := false
					for _, m := range p.Modules {
						if m.Before != nil {
							for _, v := range []*versionInfo{m.Before.Rudy, m.Before.Corgi} {
								found = found || (v != nil && v.Replace != "")
							}
						}
					}
					if !found {
						t.Errorf("%s：modules 未列出替換來源", c.name)
					}
				}
			}
		})
	}
}

// -corgi 指定版本、降版與省略時由 Go 選定。
func TestCorgiTarget(t *testing.T) {
	t.Parallel()
	direct := func(rudy, corgi string) repoSpec {
		return repoSpec{files: consumer(".", "example.invalid/app", []string{rudyPath + " " + rudy, corgiPath + " " + corgi}, ""), tidy: []string{"."}}
	}
	projects := []project{
		{Name: "raise", Repo: makeRepo(t, direct("v0.0.1", "v0.0.1")), Checks: []check{goBuild()}},
		{Name: "lower", Repo: makeRepo(t, direct("v0.0.1", "v0.2.0")), Checks: []check{goBuild()}},
	}
	for _, tc := range []struct {
		name, flag, raise, lowerStatus, lower string
	}{
		{"explicit", "v0.1.0", "v0.1.0", "blocked", ""},
		{"selected", "", "v0.1.0", "passed", "v0.2.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := []string{"-rudy", target}
			if tc.flag != "" {
				args = append(args, "-corgi", tc.flag)
			}
			r := upgrade(t, baseEnv(), "prepare", projects, args...)
			after := func(name string) string {
				p := r.project(t, name)
				if len(p.Modules) != 1 || p.Modules[0].After == nil || p.Modules[0].After.Corgi == nil {
					t.Fatalf("%s：沒有升級後的 corgi：%+v", name, p)
				}
				return p.Modules[0].After.Corgi.Actual
			}
			expect(t, r.project(t, "raise"), "passed")
			if got := after("raise"); got != tc.raise {
				t.Errorf("raise corgi=%s", got)
			}
			expect(t, r.project(t, "lower"), tc.lowerStatus)
			if tc.lower == "" {
				expect(t, r.project(t, "lower"), "blocked", "downgrade")
				expectNoPatch(t, r.project(t, "lower"))
			} else if got := after("lower"); got != tc.lower {
				t.Errorf("lower corgi=%s", got)
			}
		})
	}
}

// A25：vendor 與多模組，含新增、刪除、二進位檔；修補檔只含版本更新。
func TestVendorAndMultiModulePatch(t *testing.T) {
	t.Parallel()
	vendored := single("v0.0.1")
	vendored.vendor = true
	plain := map[string]string{"c/go.mod": "module example.invalid/c\n\ngo 1.26.0\n", "c/app.go": "package c\n"}
	workspace := repoSpec{
		files: merge(consumer("a", "example.invalid/a", rudyAt("v0.0.1"), ""),
			consumer("b", "example.invalid/b", rudyAt("v0.0.1"), ""), plain,
			map[string]string{"go.work": "go 1.26.0\n\nuse (\n\t./a\n\t./b\n\t./c\n)\n"}),
		tidy:   []string{"a", "b"},
		vendor: true,
	}
	separate := repoSpec{
		files: merge(consumer("services/a", "example.invalid/a", rudyAt("v0.0.1"), ""),
			consumer("services/b", "example.invalid/b", rudyAt("v0.0.1"), ""), plain),
		tidy: []string{"services/a", "services/b"},
	}
	for _, s := range []*repoSpec{&vendored, &workspace, &separate} {
		s.files["README.md"] = "原始內容\n"
	}
	// 檢查在升級前後都會改動追蹤中的檔案並產生新檔，均不得進入修補檔。
	dirtying := `echo generated >> README.md; echo x > generated.txt; echo "// gen" >> go.mod; echo ok`
	projects := []project{
		{Name: "vendored", Repo: makeRepo(t, vendored), Checks: []check{goBuild(), sh("dirty", dirtying)}},
		{Name: "workspace", Repo: makeRepo(t, workspace), Modules: []string{"a", "b", "c"}, Checks: []check{
			{Name: "build", Command: []string{"go", "build", "./..."}},
		}},
		{Name: "separate", Repo: makeRepo(t, separate), Modules: []string{"services/a", "services/b", "c"}, Checks: []check{
			{Name: "a", Command: []string{"go", "build", "./..."}},
			{Name: "b", Dir: "services/b", Command: []string{"go", "build", "./..."}},
		}},
	}
	// 執行者的 Git 顯示設定不得讓修補檔無法套用。
	cfg := filepath.Join(tempDir(t), "gitconfig")
	write(t, filepath.Dir(cfg), map[string]string{"gitconfig": "[diff]\n\tnoprefix = true\n[color]\n\tui = always\n"})
	r := upgrade(t, baseEnv("GIT_CONFIG_GLOBAL="+cfg), "prepare", projects, "-rudy", target)
	if r.code != 0 {
		t.Errorf("結束代碼 %d\n%s", r.code, r.output)
	}

	p := r.project(t, "vendored")
	expect(t, p, "passed")
	if len(p.Modules) != 1 || p.Modules[0].Source != "vendor" {
		t.Errorf("modules=%+v，source 應為 vendor", p.Modules)
	}
	dir := applyPatch(t, r, p, projects[0].Repo)
	vendorDir := filepath.Join(dir, "vendor", rudyPath)
	if !strings.Contains(read(t, filepath.Join(dir, "vendor/modules.txt")), rudyPath+" "+target) {
		t.Error("vendor/modules.txt 未更新")
	}
	if _, err := os.Stat(filepath.Join(vendorDir, "removed.go")); !os.IsNotExist(err) {
		t.Errorf("removed.go 應刪除：%v", err)
	}
	if _, err := os.Stat(filepath.Join(vendorDir, "added.go")); err != nil {
		t.Errorf("added.go 應新增：%v", err)
	}
	if got := read(t, filepath.Join(vendorDir, "blob.bin")); got != "\x00\x01\x02\xff"+target {
		t.Errorf("二進位檔內容 %q", got)
	}
	if read(t, filepath.Join(dir, "README.md")) != "原始內容\n" || strings.Contains(read(t, filepath.Join(dir, "go.mod")), "// gen") {
		t.Error("檢查的改動混入修補檔")
	}
	if slices.Contains(p.ChangedFiles, "generated.txt") || slices.Contains(p.ChangedFiles, "README.md") {
		t.Errorf("changedFiles=%v", p.ChangedFiles)
	}
	goCmd(t, dir, "off", "build", "-mod=vendor", "./...")

	for i, name := range []string{"workspace", "separate"} {
		p := r.project(t, name)
		expect(t, p, "passed")
		if len(p.Modules) != 3 {
			t.Fatalf("%s：modules=%+v", name, p.Modules)
		}
		for j, m := range p.Modules {
			if m.Dir != projects[i+1].Modules[j] || m.Workspace != (name == "workspace") {
				t.Errorf("%s：module=%+v", name, m)
			}
			if j < 2 && (m.After == nil || m.After.Rudy == nil || m.After.Rudy.Actual != target) {
				t.Errorf("%s/%s：after=%+v", name, m.Dir, m.After)
			}
			if j == 2 && m.Before != nil && m.Before.Rudy != nil && name == "separate" {
				t.Errorf("%s/c 不應有 rudy", name)
			}
		}
		applied := applyPatch(t, r, p, projects[i+1].Repo)
		if slices.ContainsFunc(p.ChangedFiles, func(f string) bool { return strings.HasPrefix(f, "c/") }) {
			t.Errorf("%s：未使用 Rudy 的模組被修改：%v", name, p.ChangedFiles)
		}
		if name == "workspace" {
			goCmd(t, applied, filepath.Join(applied, "go.work"), "build", "-mod=vendor", "./a", "./b")
			if !strings.Contains(read(t, filepath.Join(applied, "vendor/modules.txt")), rudyPath+" "+target) {
				t.Error("工作區 vendor 未更新")
			}
		}
	}
}

// 來源有未提交修改：只處理指定提交，來源前後完全相同，副本不共用物件也無遠端。
func TestSourceUntouched(t *testing.T) {
	t.Parallel()
	repo := makeRepo(t, single("v0.0.1"))
	git(t, repo, "branch", "release")
	releaseCommit := strings.TrimSpace(git(t, repo, "rev-parse", "release"))
	write(t, repo, map[string]string{"later.txt": "main 後續提交\n"})
	commit(t, repo)
	git(t, repo, "worktree", "add", "-q", "-b", "side", filepath.Join(tempDir(t), "side"))
	head := strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
	write(t, repo, map[string]string{"staged.txt": "已暫存\n"})
	git(t, repo, "add", "staged.txt")
	write(t, repo, map[string]string{
		"go.mod":        "module example.invalid/dirty\n", // 未提交，不得採用
		"untracked.txt": "未追蹤\n",
	})
	before := snapshot(t, repo)
	projects := []project{
		{Name: "head", Repo: repo, Checks: []check{sh("clean", `test ! -e untracked.txt && test ! -e staged.txt`)}},
		{Name: "branch", Repo: repo, Ref: "release", Checks: []check{sh("ref", `test ! -e later.txt`)}},
	}
	r := upgrade(t, baseEnv(), "prepare", projects, "-rudy", target)
	if got := snapshot(t, repo); got != before {
		t.Errorf("來源被改動\n前：\n%s\n後：\n%s", before, got)
	}
	if r.code != 0 {
		t.Errorf("結束代碼 %d\n%s", r.code, r.output)
	}
	for name, want := range map[string]string{"head": head, "branch": releaseCommit} {
		p := r.project(t, name)
		expect(t, p, "passed")
		if p.Commit != want || !p.SourceDirty || len(p.Warnings) == 0 {
			t.Errorf("%s：commit=%s（應為 %s）sourceDirty=%v warnings=%v", name, p.Commit, want, p.SourceDirty, p.Warnings)
		}
		applyPatch(t, r, p, repo)

		copyDir := filepath.Join(r.out, name, "repo")
		if remotes := git(t, copyDir, "remote"); remotes != "" {
			t.Errorf("副本保留遠端 %q", remotes)
		}
		if _, err := os.Stat(filepath.Join(copyDir, ".git/objects/info/alternates")); !os.IsNotExist(err) {
			t.Errorf("副本使用 alternates：%v", err)
		}
		_ = filepath.WalkDir(filepath.Join(copyDir, ".git/objects"), func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil && info.Sys().(*syscall.Stat_t).Nlink > 1 {
					t.Errorf("副本與來源共用物件檔 %s", path)
					return filepath.SkipAll
				}
			}
			return nil
		})
	}
}

func TestInventory(t *testing.T) {
	t.Parallel()
	marker := filepath.Join(tempDir(t), "ran")
	mark := []check{sh("mark", "echo x > "+marker)}
	projects := []project{
		{Name: "app", Repo: makeRepo(t, single("v0.0.1")), Checks: mark},
		{Name: "current", Repo: makeRepo(t, single(target)), Checks: mark},
	}
	rudyDiff := difference{rudyPath, "v0.0.1", target}
	corgiDiff := difference{corgiPath, "v0.0.1", target}
	for _, tc := range []struct {
		name string
		args []string
		want []difference // app 模組應列的差異
	}{
		{"no-target", nil, nil},
		{"rudy", []string{"-rudy", target}, []difference{rudyDiff}},
		{"rudy-corgi", []string{"-rudy", target, "-corgi", target}, []difference{rudyDiff, corgiDiff}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := upgrade(t, baseEnv(), "inventory", projects, tc.args...)
			if r.code != 0 {
				t.Errorf("結束代碼 %d\n%s", r.code, r.output)
			}
			for _, name := range []string{"app", "current"} {
				p := r.project(t, name)
				expect(t, p, "inventoried")
				expectNoPatch(t, p)
				if len(p.Modules) != 1 || p.Modules[0].Before == nil || p.Modules[0].Before.Rudy == nil || p.Modules[0].After != nil {
					t.Fatalf("%s：modules=%+v", name, p.Modules)
				}
			}
			app, current := r.project(t, "app").Modules[0], r.project(t, "current").Modules[0]
			if app.Before.Rudy.Actual != "v0.0.1" || !strings.Contains(r.rawMD, "v0.0.1") {
				t.Errorf("未列現用版本：%+v", app.Before.Rudy)
			}
			if tc.args == nil {
				return
			}
			if r.report.Target.Rudy != target || !strings.Contains(r.rawMD, target) {
				t.Errorf("未列目標版本：target=%+v", r.report.Target)
			}
			order := func(a, b difference) int { return strings.Compare(a.Module, b.Module) }
			got := slices.Clone(app.Differences)
			slices.SortFunc(got, order)
			slices.SortFunc(tc.want, order)
			if !slices.Equal(got, tc.want) {
				t.Errorf("differences=%+v，應為 %+v", got, tc.want)
			}
			// 沒有差異時為空陣列，不是省略或 null。
			if current.Differences == nil || len(current.Differences) != 0 {
				t.Errorf("current differences=%#v，應為 []", current.Differences)
			}
		})
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("inventory 執行了檢查：%v", err)
	}
}

// ref、模組或 dir 在指定提交中不存在或經由符號連結，只有該案失敗。
func TestPerProjectSetupFailures(t *testing.T) {
	t.Parallel()
	spec := single("v0.0.1")
	spec.files["sub/keep"] = ""
	repo := makeRepo(t, spec)
	outside := tempDir(t)
	write(t, outside, map[string]string{"go.mod": "module example.invalid/outside\n\ngo 1.26.0\n"})
	for name, dest := range map[string]string{"escape": outside, "inner": "sub", "self": "."} {
		if err := os.Symlink(dest, filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
	}
	commit(t, repo)
	before := snapshot(t, repo)
	dirCheck := func(dir string) []check {
		return []check{{Name: "d", Dir: dir, Command: []string{"/bin/sh", "-c", "exit 0"}}}
	}
	projects := []project{
		{Name: "no-ref", Repo: repo, Ref: "no-such-ref"},
		{Name: "no-module", Repo: repo, Modules: []string{"absent"}},
		{Name: "no-dir", Repo: repo, Checks: dirCheck("absent")},
		{Name: "module-escape", Repo: repo, Modules: []string{"escape"}},
		{Name: "module-self", Repo: repo, Modules: []string{"self"}},
		{Name: "dir-escape", Repo: repo, Checks: dirCheck("escape")},
		{Name: "dir-inner", Repo: repo, Checks: dirCheck("inner")},
		{Name: "ok", Repo: repo, Checks: []check{sh("true", "exit 0")}},
	}
	r := upgrade(t, baseEnv(), "prepare", projects, "-rudy", target)
	if r.code != 1 {
		t.Errorf("結束代碼 %d，應為 1\n%s", r.code, r.output)
	}
	for _, p := range r.report.Projects {
		if p.Name == "ok" {
			expect(t, p, "passed")
			continue
		}
		expect(t, p, "failed", "prepare_failed")
		expectNoPatch(t, p)
	}
	if got := read(t, filepath.Join(outside, "go.mod")); strings.Contains(got, "require") {
		t.Errorf("儲存庫外的模組被修改：%s", got)
	}
	if snapshot(t, repo) != before {
		t.Error("來源被改動")
	}
}

// Q7：只有 Corgi SDK 的模組，僅在指定 -corgi 且專案另有模組使用 Rudy 時更新。
func TestCorgiOnlyModule(t *testing.T) {
	t.Parallel()
	sdkOnly := consumer("b", "example.invalid/b", []string{corgiPath + " v0.0.1"}, "")
	mixed := repoSpec{files: merge(consumer("a", "example.invalid/a", rudyAt("v0.0.1"), ""), sdkOnly), tidy: []string{"a", "b"}}
	alone := repoSpec{files: sdkOnly, tidy: []string{"b"}}
	projects := []project{
		{Name: "mixed", Repo: makeRepo(t, mixed), Modules: []string{"a", "b"}, Checks: []check{sh("true", "exit 0")}},
		{Name: "alone", Repo: makeRepo(t, alone), Modules: []string{"b"}, Checks: []check{sh("true", "exit 0")}},
	}
	for _, tc := range []struct {
		name, flag, want string
	}{{"with-corgi", target, target}, {"without-corgi", "", "v0.0.1"}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := []string{"-rudy", target}
			if tc.flag != "" {
				args = append(args, "-corgi", tc.flag)
			}
			r := upgrade(t, baseEnv(), "prepare", projects, args...)
			p := r.project(t, "mixed")
			expect(t, p, "passed")
			applied := applyPatch(t, r, p, projects[0].Repo)
			if got := read(t, filepath.Join(applied, "b/go.mod")); !strings.Contains(got, corgiPath+" "+tc.want) || strings.Contains(got, rudyPath) {
				t.Errorf("b/go.mod：%s", got)
			}
			if tc.flag == "" && slices.ContainsFunc(p.ChangedFiles, func(f string) bool { return strings.HasPrefix(f, "b/") }) {
				t.Errorf("changedFiles=%v", p.ChangedFiles)
			}
			p = r.project(t, "alone")
			expect(t, p, "skipped")
			expectNoPatch(t, p)
		})
	}
}

// 逾時須結束整個程序群組，之後的檢查照常執行。
func TestTimeoutKillsProcessGroup(t *testing.T) {
	t.Parallel()
	pids := filepath.Join(tempDir(t), "pids")
	slow := sh("slow", `trap "" TERM INT HUP; /bin/sleep 40 & echo $! >> `+pids+`; echo $$ >> `+pids+`; wait`)
	slow.Timeout = "1s"
	projects := []project{{Name: "slow", Repo: makeRepo(t, single("v0.0.1")), Checks: []check{slow, sh("next", "exit 0")}}}
	started := time.Now()
	r := upgrade(t, baseEnv(), "prepare", projects, "-rudy", target)
	if elapsed := time.Since(started); elapsed > 25*time.Second {
		t.Errorf("耗時 %v", elapsed)
	}
	p := r.project(t, "slow")
	expect(t, p, "failed", "checks_failed")
	expectChecks(t, p, [2]string{"timeout", "timeout"}, [2]string{"passed", "passed"})
	if r.code != 1 {
		t.Errorf("結束代碼 %d", r.code)
	}
	expectDead(t, read(t, pids))
}

// 中斷時結束子程序，保留已完成結果，其餘記為 interrupted。
func TestInterrupt(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			dir := tempDir(t)
			pids := filepath.Join(dir, "pids")
			projects := []project{
				{Name: "done", Repo: makeRepo(t, single("v0.0.1")), Checks: []check{sh("true", "exit 0")}},
				{Name: "running", Repo: makeRepo(t, single("v0.0.1")), Checks: []check{
					sh("slow", "/bin/sleep 40 & echo $! $$ > "+pids+"; wait")}},
				{Name: "pending", Repo: makeRepo(t, single("v0.0.1")), Checks: []check{sh("true", "exit 0")}},
			}
			out := filepath.Join(dir, "out")
			slots <- struct{}{}
			defer func() { <-slots }()
			c, wait := start(t, baseEnv(), "prepare", "-config", writeConfig(t, projects), "-out", out, "-rudy", target)
			running := waitFile(t, pids)
			if err := c.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			r := &result{out: out}
			r.code, r.output = wait()
			expectDead(t, running)
			readReport(t, r)
			if r.code != 1 {
				t.Errorf("結束代碼 %d，應為 1\n%s", r.code, r.output)
			}
			if len(r.report.Projects) != 3 {
				t.Fatalf("projects=%+v", r.report.Projects)
			}
			expect(t, r.project(t, "done"), "passed")
			applyPatch(t, r, r.project(t, "done"), projects[0].Repo)
			expect(t, r.project(t, "running"), "failed", "interrupted")
			expect(t, r.project(t, "pending"), "failed", "interrupted")
		})
	}
}

// 只傳列出的環境變數，數值與網址憑證不得進入報告。
func TestSecretsAndEnv(t *testing.T) {
	t.Parallel()
	const listed, unlisted, password = "listed-value-8c1f", "unlisted-value-4b2e", "proxy-pass-9d7a"
	repo := makeRepo(t, single("v0.0.1"))
	clean := func(t *testing.T, r *result) {
		t.Helper()
		for _, secret := range []string{listed, unlisted, password} {
			if strings.Contains(r.rawJSON, secret) || strings.Contains(r.rawMD, secret) {
				t.Errorf("報告含有 %s", secret)
			}
		}
	}
	t.Run("env", func(t *testing.T) {
		t.Parallel()
		// 檢查把值印出並以失敗結束，數值只可留在記錄檔。
		script := `case "$QA_LISTED" in listed-*) ;; *) exit 11;; esac; test -z "${QA_UNLISTED+x}" || exit 12; echo "$QA_LISTED"; echo "$QA_LISTED" >&2`
		projects := []project{
			{Name: "pass", Repo: repo, Env: []string{"QA_LISTED"}, Checks: []check{sh("env", script)}},
			{Name: "echo-fail", Repo: repo, Env: []string{"QA_LISTED"}, Checks: []check{sh("env", `echo "$QA_LISTED" >&2; exit 1`)}},
			{Name: "none", Repo: repo, Checks: []check{sh("env", `test -z "${QA_LISTED+x}${QA_UNLISTED+x}"`)}},
		}
		// 基底只含約定的變數；Go 代理與校驗設定沿用執行者。
		base := `test -n "$PATH" && test -n "$HOME" && test "$GOPROXY" = "` + proxyURL + `" && test "$GOSUMDB" = off && test "$GOTOOLCHAIN" = local && ` +
			`test -n "$GOCACHE" && test -n "$GOMODCACHE" && test -z "${GOWORK+x}${GOENV+x}${GIT_AUTHOR_NAME+x}${QA_UNLISTED+x}" && case "$GOFLAGS" in *leaked*) false;; esac`
		projects = append(projects, project{Name: "base", Repo: repo, Checks: []check{sh("base", base)}})
		r := upgrade(t, baseEnv("QA_LISTED="+listed, "QA_UNLISTED="+unlisted, "GOFLAGS=-tags=leaked"), "prepare", projects, "-rudy", target)
		expect(t, r.project(t, "base"), "passed")
		expect(t, r.project(t, "pass"), "passed")
		expect(t, r.project(t, "echo-fail"), "failed", "checks_failed")
		expect(t, r.project(t, "none"), "passed")
		clean(t, r)
	})
	t.Run("proxy-credential", func(t *testing.T) {
		t.Parallel()
		env := baseEnv("GOPROXY=https://qa-user:" + password + "@127.0.0.1:1")
		r := upgrade(t, env, "prepare", []project{{Name: "app", Repo: repo}}, "-rudy", target)
		expect(t, r.project(t, "app"), "failed", "prepare_failed", "update_failed")
		clean(t, r)
		if strings.Contains(r.output, password) {
			t.Error("終端輸出含有代理密碼")
		}
	})
}

// 參數或設定錯誤回 2，且在任何動作之前拒絕。
func TestUsageErrors(t *testing.T) {
	t.Parallel()
	repo := makeRepo(t, repoSpec{files: map[string]string{"go.mod": "module example.invalid/x\n\ngo 1.26.0\n", "sub/keep": ""}})
	outside := tempDir(t)
	write(t, outside, map[string]string{"go.mod": "module example.invalid/outside\n"})
	marker := filepath.Join(tempDir(t), "ran")

	q := func(s string) string { return `"` + s + `"` }
	good := `{"name":"first","repo":` + q(repo) + `,"checks":[{"name":"m","command":["/bin/sh","-c","echo x > ` + marker + `"]}]}`
	second := func(fields string) string {
		return `{"projects":[` + good + `,{"name":"second","repo":` + q(repo) + fields + `}]}`
	}
	valid := `{"projects":[` + good + `]}`
	configs := map[string]string{
		"not-json":          `{`,
		"trailing-data":     valid + `{}`,
		"unknown-top":       `{"projects":[` + good + `],"extra":1}`,
		"unknown-project":   second(`,"extra":1`),
		"unknown-check":     second(`,"checks":[{"name":"a","command":["true"],"shell":true}]`),
		"duplicate-name":    `{"projects":[` + good + `,{"name":"FIRST","repo":` + q(repo) + `}]}`,
		"bad-name":          `{"projects":[` + good + `,{"name":"../x","repo":` + q(repo) + `}]}`,
		"relative-repo":     `{"projects":[` + good + `,{"name":"second","repo":"src"}]}`,
		"missing-repo":      `{"projects":[` + good + `,{"name":"second","repo":` + q(filepath.Join(outside, "nope")) + `}]}`,
		"not-git-repo":      `{"projects":[` + good + `,{"name":"second","repo":` + q(outside) + `}]}`,
		"module-escape":     second(`,"modules":["../x"]`),
		"module-absolute":   second(`,"modules":[` + q(outside) + `]`),
		"dir-escape":        second(`,"checks":[{"name":"a","dir":"sub/../../x","command":["true"]}]`),
		"bad-timeout":       second(`,"checks":[{"name":"a","command":["true"],"timeout":"soon"}]`),
		"empty-command":     second(`,"checks":[{"name":"a","command":[]}]`),
		"command-not-array": second(`,"checks":[{"name":"a","command":"true"}]`),
	}
	rejected := func(t *testing.T, args ...string) {
		t.Helper()
		slots <- struct{}{}
		defer func() { <-slots }()
		_, wait := start(t, baseEnv(), args...)
		if code, output := wait(); code != 2 {
			t.Errorf("結束代碼 %d，應為 2\n%s", code, output)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Error("拒絕前已執行檢查")
		}
	}
	cfgFile := func(t *testing.T, body string) string {
		dir := tempDir(t)
		write(t, dir, map[string]string{"projects.json": body})
		return filepath.Join(dir, "projects.json")
	}
	untouched := snapshot(t, repo)
	for name, body := range configs {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(tempDir(t), "out")
			rejected(t, "prepare", "-config", cfgFile(t, body), "-out", out, "-rudy", target)
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("拒絕前已建立輸出目錄：%v", err)
			}
		})
	}
	cfg := cfgFile(t, valid)
	for name, args := range map[string][]string{
		"no-command":       {},
		"unknown-command":  {"deploy", "-config", cfg},
		"no-rudy":          {"prepare", "-config", cfg},
		"latest":           {"prepare", "-config", cfg, "-rudy", "latest"},
		"branch":           {"prepare", "-config", cfg, "-rudy", "main"},
		"partial":          {"prepare", "-config", cfg, "-rudy", "v0.1"},
		"corgi-latest":     {"prepare", "-config", cfg, "-rudy", target, "-corgi", "latest"},
		"inventory-latest": {"inventory", "-config", cfg, "-rudy", "latest"},
		"unknown-flag":     {"prepare", "-config", cfg, "-rudy", target, "-push"},
		"extra-argument":   {"prepare", "-config", cfg, "-rudy", target, "extra"},
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(tempDir(t), "out")
			if len(args) > 0 {
				args = slices.Insert(slices.Clone(args), 1, "-out", out)
			}
			rejected(t, args...)
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("拒絕前已建立輸出目錄：%v", err)
			}
		})
	}
	nonEmpty := tempDir(t)
	write(t, nonEmpty, map[string]string{"keep": "既有資料"})
	link := filepath.Join(tempDir(t), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"out-not-empty":   nonEmpty,
		"out-is-file":     filepath.Join(nonEmpty, "keep"),
		"out-in-source":   filepath.Join(repo, "out"),
		"out-is-source":   repo,
		"out-via-symlink": filepath.Join(link, "out"),
	} {
		t.Run(name, func(t *testing.T) {
			rejected(t, "prepare", "-config", cfg, "-out", out, "-rudy", target)
		})
	}
	if entries, _ := os.ReadDir(nonEmpty); len(entries) != 1 || read(t, filepath.Join(nonEmpty, "keep")) != "既有資料" {
		t.Errorf("非空輸出目錄被改動：%v", entries)
	}
	if snapshot(t, repo) != untouched {
		t.Error("來源被改動")
	}
}
