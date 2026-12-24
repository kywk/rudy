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
`

// Main 執行命令並回傳結束代碼。參數或設定錯誤、平台不支援為 2，任一案未通過或遭中斷為 1。
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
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
		fmt.Fprintf(stderr, "%v\n%s", err, usage)
		return 2
	}
	result := &report{Command: r.command, StartedAt: time.Now().Format(time.RFC3339), Target: r.target, Projects: []*projectReport{}}
	exit := 0
	for _, c := range projects {
		p := r.project(ctx, c)
		result.Projects = append(result.Projects, p)
		fmt.Fprintf(stdout, "%s：%s\n", p.Name, status(p.Status))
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

// setup 完成所有參數與設定檢查後才建立輸出目錄。
func setup(ctx context.Context, args []string) (*runner, []projectConfig, error) {
	if len(args) == 0 || args[0] != "inventory" && args[0] != "prepare" {
		return nil, nil, errors.New("須指定 inventory 或 prepare")
	}
	r := &runner{command: args[0], environ: os.Environ()}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", "", "")
	out := flags.String("out", "", "")
	flags.StringVar(&r.target.Rudy, "rudy", "", "")
	flags.StringVar(&r.target.Corgi, "corgi", "", "")
	if err := flags.Parse(args[1:]); err != nil {
		return nil, nil, err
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
