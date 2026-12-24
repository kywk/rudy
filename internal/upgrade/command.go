package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// command 描述一個外部命令。它自成程序群組，取消或結束時一併結束整個群組。
type command struct {
	dir    string
	env    []string
	args   []string
	stdout io.Writer
	stderr io.Writer
}

func (c command) run(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, c.args[0], c.args[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = c.dir, c.env, c.stdout, c.stderr
	isolateGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	err := cmd.Wait()
	// 主程序結束後，群組內可能還有背景程序或不理會 SIGTERM 的子程序。
	killGroup(cmd)
	return err
}

// goFlags 讓模組快取可寫，使用者才能直接刪除輸出目錄。
const goFlags = "GOFLAGS=-modcacherw"

// goSettings 是檢查命令也會取得的 Go 代理、校驗與工具鏈設定。
var goSettings = []string{"GOPROXY", "GOSUMDB", "GONOSUMDB", "GONOPROXY", "GOPRIVATE", "GOVCS", "GOTOOLCHAIN"}

// readGoSettings 讀取執行者有效的 Go 設定，包含以 go env -w 儲存的值。
func readGoSettings(ctx context.Context, environ []string) (map[string]string, error) {
	var out bytes.Buffer
	args := append([]string{"go", "env", "-json", "GOAUTH", "GOINSECURE"}, goSettings...)
	// 在根目錄執行，避免目前目錄的 go.mod 影響工具鏈選擇。
	err := command{dir: "/", env: withoutEnv(environ, "GOFLAGS", "GOWORK", "GOROOT"), args: args, stdout: &out}.run(ctx)
	if err != nil {
		return nil, err
	}
	settings := map[string]string{}
	return settings, json.Unmarshal(out.Bytes(), &settings)
}

// goEnv 是工具自己執行 go 的環境。保留連線與憑證設定，隔離快取與工作區。
func goEnv(environ []string, settings map[string]string, isolated []string) []string {
	env := withoutEnv(environ, "GOFLAGS", "GOWORK", "GOROOT", "GOCACHEPROG",
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX", "GIT_NAMESPACE",
		"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES")
	env = append(env, goFlags)
	for name, value := range settings {
		env = append(env, name+"="+value)
	}
	return append(env, isolated...)
}

// checkEnv 是檢查命令的環境，只含約定的基底與設定列出的變數。同名變數以後者為準，因此列出 GOFLAGS 時採執行者的值。
func checkEnv(environ []string, settings map[string]string, names, isolated []string) []string {
	allowed := map[string]bool{"PATH": true, "HOME": true, "USER": true, "LANG": true, "LC_ALL": true, "TZ": true}
	env := []string{goFlags}
	for _, name := range goSettings {
		env = append(env, name+"="+settings[name])
	}
	for _, name := range names {
		allowed[name] = true
	}
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); allowed[name] && name != "GOWORK" {
			env = append(env, kv)
		}
	}
	return append(env, isolated...)
}

func isolatedEnv(base string) []string {
	return []string{
		"TMPDIR=" + filepath.Join(base, "tmp"),
		"GOTMPDIR=" + filepath.Join(base, "tmp"),
		"GOCACHE=" + filepath.Join(base, "gocache"),
		"GOPATH=" + filepath.Join(base, "gopath"),
		"GOMODCACHE=" + filepath.Join(base, "gopath", "pkg", "mod"),
		"GOENV=off",
	}
}

func withoutEnv(environ []string, names ...string) []string {
	drop := map[string]bool{}
	for _, name := range names {
		drop[name] = true
	}
	var env []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if !drop[name] && !strings.HasPrefix(name, "GOTOOLCHAIN_INTERNAL_") {
			env = append(env, kv)
		}
	}
	return env
}

// gitEnv 不讀取系統與使用者的 Git 設定，並停用掛鉤、檔案監看、背景整理、延遲下載與選用鎖。
// extra 的鍵值會覆寫儲存庫設定。
func gitEnv(extra ...[2]string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir(), "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
		"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0",
	}
	pairs := append([][2]string{
		{"core.hooksPath", "/dev/null"}, {"core.fsmonitor", "false"}, {"core.untrackedCache", "false"},
		{"core.attributesFile", "/dev/null"}, {"gc.auto", "0"}, {"maintenance.auto", "false"},
	}, extra...)
	for i, kv := range pairs {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(pairs)))
}

func git(ctx context.Context, dir string, env []string, stderr io.Writer, args ...string) (string, error) {
	var out bytes.Buffer
	err := command{dir: dir, env: env, stdout: &out, stderr: stderr,
		args: append([]string{"git", "--no-optional-locks"}, args...)}.run(ctx)
	return out.String(), err
}
