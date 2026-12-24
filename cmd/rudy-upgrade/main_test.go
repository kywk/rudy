//go:build unix

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 測試程式以子程序重新執行自己時，直接進入 main。
func TestMain(m *testing.M) {
	if os.Getenv("RUDY_UPGRADE_TEST_MAIN") == "1" {
		main()
	}
	os.Exit(m.Run())
}

func TestSignalsWriteReport(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			repo, started, out := filepath.Join(dir, "repo"), filepath.Join(dir, "started"), filepath.Join(dir, "out")
			proxy := filepath.Join(dir, "proxy", "github.com", "kywk", "rudy", "@v")
			write := func(path, content string) {
				os.MkdirAll(filepath.Dir(path), 0o755)
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(proxy, "v0.1.0.mod"), "module github.com/kywk/rudy\n\ngo 1.26.0\n")
			write(filepath.Join(proxy, "v0.1.0.info"), `{"Version":"v0.1.0"}`)
			write(filepath.Join(repo, "go.mod"), "module example.com/app\n\ngo 1.26.0\n\nrequire github.com/kywk/rudy v0.1.0\n")
			for _, args := range [][]string{{"init", "-q"}, {"add", "."},
				{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "synthetic"}} {
				if msg, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("%v：%s", err, msg)
				}
			}
			config := filepath.Join(dir, "projects.json")
			write(config, fmt.Sprintf(`{"projects":[{"name":"app","repo":%q,"checks":[{"name":"slow","command":["sh","-c","touch %s; exec sleep 60"]}]}]}`, repo, started))

			cmd := exec.Command(os.Args[0], "prepare", "-config", config, "-out", out, "-rudy", "v0.1.0")
			cmd.Env = append(os.Environ(), "RUDY_UPGRADE_TEST_MAIN=1", "GOPROXY=file://"+filepath.Join(dir, "proxy"), "GOSUMDB=off", "GONOPROXY=none", "GOPRIVATE=")
			var output strings.Builder
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(started); err == nil || time.Now().After(deadline) {
					break
				}
			}
			cmd.Process.Signal(sig)
			cmd.Wait()
			report, err := os.ReadFile(filepath.Join(out, "report.json"))
			if code := cmd.ProcessState.ExitCode(); code != 1 || err != nil || !strings.Contains(string(report), `"interrupted"`) {
				t.Errorf("結束代碼 %d，報告錯誤 %v\n%s\n%s", code, err, output.String(), report)
			}
		})
	}
}
