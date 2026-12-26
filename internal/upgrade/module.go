package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	rudyPath  = "github.com/kywk/rudy"
	corgiPath = "github.com/kywk/corgi/sdks/go"
)

// 舊版 SDK 使用不同的 GitHub 擁有者。只比對同層的 Corgi SDK 路徑。
func isLegacyCorgiPath(path string) bool {
	rest, github := strings.CutPrefix(path, "github.com/")
	owner, repo, ok := strings.Cut(rest, "/")
	return github && ok && owner != "" && repo == "corgi/sdks/go" && path != corgiPath
}

type moduleVersion struct{ Path, Version string }

type replacement struct{ Old, New moduleVersion }

// modFile 是 go mod edit -json 與 go work edit -json 的共用欄位。
type modFile struct {
	Module    moduleVersion
	Go        string
	Toolchain string
	Require   []struct {
		Path, Version string
		Indirect      bool
	}
	Replace []replacement
	Use     []struct{ DiskPath string }
}

// module 是一個模組目前的狀態，以及判斷能否升級所需的宣告。
type module struct {
	dir       string // 相對於儲存庫根目錄
	path      string
	work      string // 生效的 go.work 絕對路徑，沒有時為空字串
	vendored  bool   // 實際建置使用 vendor
	ownVendor bool   // 模組目錄有 vendor，工作區內也可能存在
	legacy    string
	replaces  []replacement // 生效的 go.work 在前，其次為 go.mod
	state     moduleState
	err       error // 無法取得實際版本
}

// goRunner 在副本內執行工具自己的 go 命令。
type goRunner struct {
	root string
	env  []string
	log  io.Writer
}

func (g goRunner) run(ctx context.Context, dir string, args ...string) (string, error) {
	work, err := g.workEnv(ctx, dir)
	if err != nil {
		return "", err
	}
	return g.exec(ctx, dir, work, args...)
}

func (g goRunner) exec(ctx context.Context, dir string, extra []string, args ...string) (string, error) {
	var out strings.Builder
	fmt.Fprintf(g.log, "$ go %s\n", strings.Join(args, " "))
	env := append(append([]string{}, g.env...), extra...)
	err := command{dir: dir, env: env, stdout: &out, stderr: g.log, args: append([]string{"go"}, args...)}.run(ctx)
	return out.String(), err
}

func (g goRunner) edit(ctx context.Context, kind, file string) (f modFile, err error) {
	out, err := g.exec(ctx, filepath.Dir(file), []string{"GOWORK=off"}, kind, "edit", "-json", file)
	if err == nil {
		err = json.Unmarshal([]byte(out), &f)
	}
	return f, err
}

// findUp 從 dir 往上尋找檔案，stop 為最後檢查的目錄。
func findUp(dir, stop, name string) string {
	for {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return filepath.Join(dir, name)
		}
		if dir == stop || dir == filepath.Dir(dir) {
			return ""
		}
		dir = filepath.Dir(dir)
	}
}

// workspace 找出對 dir 生效的 go.work。目錄所屬模組未列入工作區時視為不生效。
func (g goRunner) workspace(ctx context.Context, dir string) (string, modFile, error) {
	work := findUp(dir, g.root, "go.work")
	if work == "" {
		return "", modFile{}, nil
	}
	if err := checkRegular(filepath.Dir(work), "go.work", "go.work.sum", "vendor"); err != nil {
		return "", modFile{}, err
	}
	f, err := g.edit(ctx, "work", work)
	if err != nil {
		return "", modFile{}, err
	}
	mod := findUp(dir, g.root, "go.mod")
	if mod == "" {
		return work, f, nil
	}
	for _, use := range f.Use {
		path := use.DiskPath
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(work), path)
		}
		if sameFile(path, filepath.Dir(mod)) {
			return work, f, nil
		}
	}
	return "", modFile{}, nil
}

// workEnv 只在自動尋找會得到不該生效的 go.work（副本之外，或不含該模組）時關閉工作區。
func (g goRunner) workEnv(ctx context.Context, dir string) ([]string, error) {
	work, _, err := g.workspace(ctx, dir)
	if err != nil || work != "" || findUp(dir, "", "go.work") == "" {
		return nil, err
	}
	return []string{"GOWORK=off"}, nil
}

func hasVendor(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "vendor", "modules.txt"))
	return err == nil
}

// inspect 讀取模組宣告與 Go 實際採用的版本。無法取得實際版本時仍回傳宣告，供辨識替換。
func (g goRunner) inspect(ctx context.Context, rel string) (*module, error) {
	dir := filepath.Join(g.root, rel)
	if err := checkPath(g.root, rel); err != nil {
		return nil, fmt.Errorf("模組 %s %w", code(rel), err)
	}
	if err := checkRegular(dir, "go.mod", "go.sum", "vendor"); err != nil {
		return nil, fmt.Errorf("模組 %s 的 %w", code(rel), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return nil, fmt.Errorf("模組 %s 沒有 go.mod", code(rel))
	}
	f, err := g.edit(ctx, "mod", filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, fmt.Errorf("無法解析模組 %s 的 go.mod", code(rel))
	}
	work, wf, err := g.workspace(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("無法讀取模組 %s 適用的 go.work", code(rel))
	}
	m := &module{dir: rel, path: f.Module.Path, work: work, ownVendor: hasVendor(dir)}
	m.vendored = m.ownVendor
	if work != "" {
		m.vendored = hasVendor(filepath.Dir(work))
	}
	m.replaces = append(wf.Replace, f.Replace...)
	m.state = moduleState{Go: f.Go, Toolchain: f.Toolchain}
	for _, r := range f.Require {
		d := &dependency{Declared: r.Version, Indirect: r.Indirect}
		switch r.Path {
		case rudyPath:
			m.state.Rudy = d
		case corgiPath:
			m.state.Corgi = d
		default:
			if isLegacyCorgiPath(r.Path) {
				m.legacy = r.Path
			}
		}
	}
	m.err = g.resolve(ctx, m)
	return m, nil
}

// resolve 填入 Go 實際採用的版本與替換。
func (g goRunner) resolve(ctx context.Context, m *module) error {
	out, listErr := g.run(ctx, filepath.Join(g.root, m.dir), "list", "-m", "-e", "-json", rudyPath, corgiPath)
	dec := json.NewDecoder(strings.NewReader(out))
	found := map[string]bool{}
	for {
		var info struct {
			Path, Version string
			Indirect      bool
			Replace       *moduleVersion
			Error         *struct{ Err string }
		}
		if err := dec.Decode(&info); err != nil {
			if !errors.Is(err, io.EOF) {
				listErr = errors.Join(listErr, err)
			}
			break
		}
		slot := &m.state.Rudy
		if info.Path == corgiPath {
			slot = &m.state.Corgi
		}
		if info.Error != nil {
			fmt.Fprintln(g.log, info.Error.Err)
			absent := strings.Contains(info.Error.Err, "not a known dependency") ||
				strings.Contains(info.Error.Err, "can't resolve module using the vendor directory")
			// go.mod 未宣告且 Go 也找不到，代表沒有使用。
			if *slot != nil || !absent {
				listErr = errors.Join(listErr, errors.New("go list 回報錯誤"))
			}
			continue
		}
		if *slot == nil {
			*slot = &dependency{Indirect: true}
		}
		(*slot).Actual = info.Version
		if info.Replace != nil {
			(*slot).Replace = info.Replace.String()
		}
		found[info.Path] = true
	}
	// go list 失敗時（例如替換目錄不在儲存庫內），依宣告版本辨識生效的替換。
	for _, x := range m.dependencies(target{}) {
		if x.dep == nil || found[x.path] {
			continue
		}
		for _, r := range m.replaces {
			if r.Old.Path == x.path && (r.Old.Version == "" || r.Old.Version == x.dep.Declared) {
				x.dep.Replace = r.New.String()
				break
			}
		}
	}
	return listErr
}

func (v moduleVersion) String() string {
	if v.Version == "" {
		return v.Path
	}
	return v.Path + "@" + v.Version
}

type namedDependency struct {
	label, path, target string
	dep                 *dependency
}

func (m *module) dependencies(t target) []namedDependency {
	return []namedDependency{
		{"Rudy", rudyPath, t.Rudy, m.state.Rudy},
		{"Corgi SDK", corgiPath, t.Corgi, m.state.Corgi},
	}
}

// declared 判斷模組本身是否使用該相依。只出現在模組圖或工作區其他模組的不算。
func (d *dependency) declared() bool { return d != nil && d.Declared != "" }

func (m *module) usesRudy() bool { return m.state.Rudy.declared() }

func (m *module) differences(t target) []difference {
	list := []difference{}
	for _, x := range m.dependencies(t) {
		if x.target == "" || !x.dep.declared() {
			continue
		}
		actual := x.dep.Actual
		if actual == x.target || actual == "" {
			actual = x.dep.Declared
		}
		if actual != x.target {
			list = append(list, difference{x.path, actual, x.target})
		}
	}
	return list
}

// obstacles 列出須由專案先處理的項目，以及沒有生效的替換宣告。
func (m *module) obstacles(t target) (reasons []reason, warnings []string) {
	where := "模組 " + code(m.dir)
	for _, x := range m.dependencies(t) {
		if x.dep != nil && x.dep.Replace != "" {
			reasons = append(reasons, reason{"replace_active", fmt.Sprintf("%s 的 %s 由 %s 替換", where, x.label, code(x.dep.Replace))})
			continue
		}
		for _, r := range m.replaces {
			if r.Old.Path != x.path {
				continue
			}
			if x.target != "" && (x.dep.declared() || m.usesRudy()) && (r.Old.Version == "" || r.Old.Version == x.target) {
				reasons = append(reasons, reason{"replace_active", fmt.Sprintf("%s 的 %s 升級到 %s 後會由 %s 替換", where, x.label, x.target, code(r.New.String()))})
				break
			}
			warnings = append(warnings, fmt.Sprintf("%s 有未生效的替換宣告：%s 替換為 %s", where, code(r.Old.String()), code(r.New.String())))
		}
		if x.target != "" && x.dep.declared() {
			for _, v := range []string{x.dep.Actual, x.dep.Declared} {
				if v != "" && compareVersions(x.target, v) < 0 {
					reasons = append(reasons, reason{"downgrade", fmt.Sprintf("%s 的 %s 目前為 %s，高於指定的 %s", where, x.label, v, x.target)})
					break
				}
			}
		}
	}
	if m.legacy != "" {
		reasons = append(reasons, reason{"legacy_corgi_path", where + " 仍引用舊模組路徑 " + code(m.legacy)})
	} else {
		for _, r := range m.replaces {
			if isLegacyCorgiPath(r.Old.Path) {
				warnings = append(warnings, fmt.Sprintf("%s 有未生效的替換宣告：%s 替換為 %s", where, code(r.Old.String()), code(r.New.String())))
			}
		}
	}
	return reasons, warnings
}

func (m *module) report(t target) *moduleReport {
	r := &moduleReport{Dir: filepath.ToSlash(m.dir), Path: m.path, Workspace: m.work != "", Source: "module",
		Before: &m.state, Differences: m.differences(t)}
	if m.vendored {
		r.Source = "vendor"
	}
	return r
}
