// Package upgrade 盤點使用 Rudy 的專案，並在隔離副本準備逐案升級。介面約定見 docs/tracking/p7.md。
package upgrade

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const usage = `用法：
  rudy-upgrade inventory -config projects.json -out <新目錄> [-rudy 版本] [-corgi 版本]
  rudy-upgrade prepare -config projects.json -out <新目錄> -rudy 版本 [-corgi 版本]
  rudy-upgrade help

命令：
  inventory  盤點各專案採用的版本、差異與阻礙，不執行檢查
  prepare    在隔離副本更新相依、執行檢查，產生修補檔與報告

參數：
  -config    專案設定檔（JSON），列出儲存庫、模組與檢查命令
  -out       輸出目錄，須不存在或為空，且不在任何專案儲存庫內
  -rudy      目標 Rudy 版本，例如 v0.2.0。prepare 必填，不接受 latest 或分支
  -corgi     目標 Corgi SDK 版本。省略時由 Go 選擇

結束代碼：0 全部通過、略過或已盤點，1 有專案未通過或遭中斷，2 參數或設定錯誤
設定格式與規則：https://github.com/kywk/rudy/blob/main/docs/release.md#跨專案批次升級
`

// Main 執行命令並回傳結束代碼。參數或設定錯誤、平台不支援為 2，任一案未通過或遭中斷為 1。
// 結果寫入 stdout，進度與錯誤寫入 stderr。
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if !processGroups {
		fmt.Fprintf(stderr, "rudy-upgrade 不支援 %s：無法在逾時或中斷時結束所有子程序，請改用 macOS 或 Linux\n", runtime.GOOS)
		return 2
	}
	r, projects, err := setup(ctx, args)
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "執行遭中斷")
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "錯誤：%v\n執行 rudy-upgrade help 查看用法\n", err)
		return 2
	}
	result := &report{Command: r.command, StartedAt: time.Now().Format(time.RFC3339), Target: r.target, Projects: []*projectReport{}}
	exit := 0
	for i, c := range projects {
		r.progress = func(stage string) { fmt.Fprintf(stderr, "[%d/%d] %s：%s…\n", i+1, len(projects), c.Name, stage) }
		p := r.project(ctx, c)
		result.Projects = append(result.Projects, p)
		fmt.Fprintf(stdout, "%s：%s\n", p.Name, status(p.Status))
		for _, reason := range p.Reasons {
			fmt.Fprintf(stdout, "  - %s\n", reason.Message)
		}
		switch p.Status {
		case "passed", "skipped", "inventoried":
		default:
			exit = 1
		}
	}
	if err := result.write(r.out); err != nil {
		fmt.Fprintf(stderr, "無法寫入報告：%v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "報告：%s\n", filepath.Join(r.out, "report.md"))
	return exit
}

// wantsHelp 只辨識單獨的 help，以及命令後第一個 -h 或 --help。
func wantsHelp(args []string) bool {
	help := func(s string) bool { return s == "-h" || s == "-help" || s == "--help" }
	return len(args) > 0 && (args[0] == "help" || help(args[0])) || len(args) > 1 && help(args[1])
}

// setup 完成所有參數與設定檢查後才建立輸出目錄。
func setup(ctx context.Context, args []string) (*runner, []projectConfig, error) {
	if len(args) == 0 || args[0] != "inventory" && args[0] != "prepare" {
		return nil, nil, errors.New("須指定 inventory 或 prepare")
	}
	r := &runner{command: args[0], environ: os.Environ(), progress: func(string) {}}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", "", "")
	out := flags.String("out", "", "")
	flags.StringVar(&r.target.Rudy, "rudy", "", "")
	flags.StringVar(&r.target.Corgi, "corgi", "", "")
	if err := flags.Parse(args[1:]); err != nil {
		return nil, nil, fmt.Errorf("參數錯誤：%w", err)
	}
	if flags.NArg() > 0 {
		return nil, nil, errors.New("有多餘的參數")
	}
	if *configPath == "" || *out == "" {
		return nil, nil, errors.New("須指定 -config 與 -out")
	}
	if r.command == "prepare" && r.target.Rudy == "" {
		return nil, nil, errors.New("prepare 須指定 -rudy")
	}
	for _, v := range []string{r.target.Rudy, r.target.Corgi} {
		if v != "" && !versionPattern.MatchString(v) {
			return nil, nil, fmt.Errorf("版本 %q 須為精確的語意版本或虛擬版本", v)
		}
	}
	c, err := loadConfig(*configPath)
	if err != nil {
		return nil, nil, fmt.Errorf("設定錯誤：%w", err)
	}
	for _, name := range []string{"go", "git"} {
		if _, err := exec.LookPath(name); err != nil {
			return nil, nil, fmt.Errorf("找不到 %s 命令", name)
		}
	}
	var forbidden []string
	for _, p := range c.Projects {
		dirs, err := validateRepo(ctx, p.Repo)
		if err != nil {
			return nil, nil, fmt.Errorf("設定錯誤：專案 %s：%w", p.Name, err)
		}
		forbidden = append(forbidden, dirs...)
	}
	if r.settings, err = readGoSettings(ctx, r.environ); err != nil {
		return nil, nil, errors.New("無法讀取 Go 設定")
	}
	if r.out, err = createOut(*out, forbidden); err != nil {
		return nil, nil, fmt.Errorf("-out：%w", err)
	}
	return r, c.Projects, nil
}
