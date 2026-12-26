package upgrade

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const legacyCorgiPath = "github.com/example/corgi/sdks/go"

// 環境只在 TestMain 設定一次，讓各測試可平行執行。
func TestMain(m *testing.M) { os.Exit(runTests(m)) }

func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "rudy-upgrade-proxy-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	writeProxy(dir)
	for name, value := range map[string]string{
		"GOPROXY": "file://" + dir, "GOSUMDB": "off", "GONOPROXY": "", "GOPRIVATE": "", "GOENV": "off",
		// 以下不得傳入工具執行的命令。
		"GOFLAGS": "-mod=invalid", "GOWORK": "/nonexistent/go.work", "GIT_DIR": "/nonexistent",
		"UPGRADE_TEST_SECRET": "secret-value", "UPGRADE_TEST_LISTED": "listed-value",
	} {
		os.Setenv(name, value)
	}
	return m.Run()
}

func writeProxy(dir string) {
	add := func(path, version, requires string, files map[string]string) {
		gomod := "module " + path + "\n\ngo 1.26.0\n" + requires
		var archive bytes.Buffer
		z := zip.NewWriter(&archive)
		files["go.mod"] = gomod
		for name, content := range files {
			w, err := z.Create(path + "@" + version + "/" + name)
			if err != nil {
				panic(err)
			}
			w.Write([]byte(content))
		}
		z.Close()
		base := filepath.Join(dir, filepath.FromSlash(path), "@v", version)
		os.MkdirAll(filepath.Dir(base), 0o755)
		for ext, content := range map[string][]byte{".mod": []byte(gomod), ".info": []byte(`{"Version":"` + version + `"}`), ".zip": archive.Bytes()} {
			if err := os.WriteFile(base+ext, content, 0o644); err != nil {
				panic(err)
			}
		}
	}
	for _, v := range []string{"v0.1.0", "v0.2.0"} {
		add(corgiPath, v, "", map[string]string{"corgi.go": "package corgi\n\nconst Version = \"" + v + "\"\n"})
	}
	for _, v := range []string{"v0.0.1", "v0.1.0", "v0.2.0"} {
		add(rudyPath, v, "\nrequire "+corgiPath+" v0.1.0\n", map[string]string{
			"rudy.go":        "package rudy\n\nconst Version = \"" + v + "\"\n",
			"corgi/corgi.go": "package corgi\n\nimport _ \"" + corgiPath + "\"\n",
			// 檔名符合測試專案的忽略規則，用來確認 vendor 的新檔不會遺漏。
			"new_" + strings.ReplaceAll(v, ".", "_") + ".go": "package rudy\n",
		})
	}
	add(legacyCorgiPath, "v0.1.0", "", map[string]string{"corgi.go": "package corgi\n"})
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "upgrade-")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ = filepath.EvalSymlinks(dir)
	t.Cleanup(func() {
		// 模組快取為唯讀，刪除前恢復寫入權限。
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(path, 0o755)
			}
			return nil
		})
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

type files map[string]string

func writeFiles(t *testing.T, dir string, list files) {
	t.Helper()
	for name, content := range list {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func testCommand(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v：%v\n%s", args, err, out)
	}
	return string(out)
}

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	args = append([]string{"git", "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)
	return testCommand(t, dir, gitEnv(), args...)
}

func commitAll(t *testing.T, repo string) {
	t.Helper()
	testGit(t, repo, "add", "-A", "-f")
	testGit(t, repo, "commit", "-q", "-m", "synthetic")
}

func newRepo(t *testing.T, list files) string {
	t.Helper()
	repo := filepath.Join(tempDir(t), "source")
	writeFiles(t, repo, list)
	testGit(t, repo, "init", "-q", "-b", "main")
	commitAll(t, repo)
	return repo
}

// testGo 以隔離快取在測試專案執行 go，用來產生 go.sum 與 vendor。
func testGo(t *testing.T, dir string, args ...string) {
	t.Helper()
	env := goEnv(os.Environ(), nil, isolatedEnv(tempDir(t)))
	os.MkdirAll(strings.TrimPrefix(env[len(env)-6], "TMPDIR="), 0o755)
	testCommand(t, dir, env, append([]string{"go"}, args...)...)
}

func goMod(name, extra string) string {
	return "module example.com/" + name + "\n\ngo 1.26.0\n\n" + extra
}

const useRudy = "package app\n\nimport _ \"" + rudyPath + "\"\n"

func rudyModule(name, version string) files {
	return files{"go.mod": goMod(name, "require "+rudyPath+" "+version+"\n"), "app.go": useRudy}
}

func under(dir string, list files) files {
	moved := files{}
	for name, content := range list {
		moved[dir+"/"+name] = content
	}
	return moved
}

func merge(lists ...files) files {
	all := files{}
	for _, list := range lists {
		for name, content := range list {
			all[name] = content
		}
	}
	return all
}

func shell(name, script string) checkConfig {
	return checkConfig{Name: name, Command: []string{"sh", "-c", script}}
}

type result struct {
	report
	code int
	out  string
}

func run(t *testing.T, ctx context.Context, projects []projectConfig, args ...string) result {
	t.Helper()
	base := tempDir(t)
	data, err := json.Marshal(config{projects})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, base, files{"projects.json": string(data)})
	r := result{out: filepath.Join(base, "out")}
	var stderr bytes.Buffer
	r.code = Main(ctx, append(args, "-config", filepath.Join(base, "projects.json"), "-out", r.out), &bytes.Buffer{}, &stderr)
	data, err = os.ReadFile(filepath.Join(r.out, "report.json"))
	if err != nil {
		t.Fatalf("沒有報告：%v\n%s", err, stderr.String())
	}
	if err := json.Unmarshal(data, &r.report); err != nil {
		t.Fatal(err)
	}
	if len(r.Projects) != len(projects) {
		t.Fatalf("報告有 %d 案，預期 %d", len(r.Projects), len(projects))
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("%s", data)
			logs, _ := filepath.Glob(filepath.Join(r.out, "*", "logs", "*"))
			for _, log := range logs {
				t.Logf("%s\n%s", log, readFile(t, log))
			}
		}
	})
	return r
}

func prepare(t *testing.T, repo string, p projectConfig, version string, extra ...string) (result, *projectReport) {
	t.Helper()
	p.Name, p.Repo = "app", repo
	r := run(t, t.Context(), []projectConfig{p}, append([]string{"prepare", "-rudy", version}, extra...)...)
	return r, r.Projects[0]
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return string(data)
}

func wantStatus(t *testing.T, p *projectReport, status string, codes ...string) {
	t.Helper()
	var got []string
	for _, r := range p.Reasons {
		got = append(got, r.Code)
	}
	if p.Status != status || strings.Join(got, ",") != strings.Join(codes, ",") {
		t.Errorf("%s 結果為 %s %v，預期 %s %v", p.Name, p.Status, got, status, codes)
	}
}
