package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// runner 保存各專案共用的輸入。
type runner struct {
	command  string
	target   target
	out      string
	environ  []string
	settings map[string]string
	progress func(stage string) // 回報目前專案的階段。
}

// project 處理一個專案，所有變更都在 <out>/<name> 之內。
type project struct {
	*runner
	config   projectConfig
	report   *projectReport
	base     string
	repo     string
	isolated []string
	log      io.Writer
	gorun    goRunner
	modules  []*module
}

// failure 是讓單一專案停止處理的原因。
type failure reason

func (f failure) Error() string { return f.Message }

func (r *runner) project(ctx context.Context, c projectConfig) *projectReport {
	p := &project{runner: r, config: c, report: newProjectReport(c), base: filepath.Join(r.out, c.Name)}
	p.repo, p.isolated = filepath.Join(p.base, "repo"), isolatedEnv(p.base)
	err := ctx.Err()
	if err == nil {
		err = p.process(ctx)
	}
	if err != nil {
		f := failure{"prepare_failed", "無法準備專案的執行環境"}
		errors.As(err, &f)
		if ctx.Err() != nil {
			f = failure{"interrupted", "執行遭中斷，專案未完成"}
		}
		p.report.Status = "failed"
		p.report.Reasons = append(p.report.Reasons, reason(f))
	}
	return p.report
}

func (p *project) process(ctx context.Context) error {
	for _, dir := range []string{"logs", "tmp"} {
		if err := os.MkdirAll(filepath.Join(p.base, dir), 0o700); err != nil {
			return err
		}
	}
	logPath := p.config.Name + "/logs/prepare.log"
	log, err := os.OpenFile(filepath.Join(p.out, logPath), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	p.log = log
	p.gorun = goRunner{root: p.repo, env: goEnv(p.environ, p.settings, p.isolated), log: log}

	p.progress("複製並盤點")
	if err := p.copySource(ctx, logPath); err != nil {
		return err
	}
	blocked, err := p.inventory(ctx, logPath)
	if err != nil {
		return err
	}
	usesRudy := false
	for _, m := range p.modules {
		usesRudy = usesRudy || m.usesRudy()
	}
	switch {
	case p.command == "inventory":
		p.report.Status = "inventoried"
		return nil
	case !usesRudy:
		p.report.Status = "skipped"
		return nil
	case blocked:
		p.report.Status = "blocked"
		return nil
	}
	return p.upgrade(ctx, logPath)
}

func (p *project) copySource(ctx context.Context, logPath string) error {
	commit, err := git(ctx, p.config.Repo, gitEnv(), p.log, "rev-parse", "--verify", "-q", p.config.Ref+"^{commit}")
	if err != nil {
		return failure{"prepare_failed", "找不到指定的 ref " + code(p.config.Ref)}
	}
	p.report.Commit = strings.TrimSpace(commit)
	if p.report.SourceDirty, err = sourceDirty(ctx, p.config.Repo, p.log); err != nil {
		return failure{"prepare_failed", "無法讀取來源儲存庫的狀態，見 " + code(logPath)}
	}
	if p.report.SourceDirty {
		p.warn("來源有未提交修改，本次只處理已提交的內容")
	}
	if err := copyCommit(ctx, p.config.Repo, p.report.Commit, p.repo, p.log); err != nil {
		return failure{"prepare_failed", "無法複製指定提交，見 " + code(logPath)}
	}
	for _, c := range p.config.Checks {
		if err := checkPath(p.repo, c.Dir); err != nil {
			return failure{"prepare_failed", fmt.Sprintf("檢查 %s 的目錄 %s %v", c.Name, code(c.Dir), err)}
		}
	}
	return nil
}

// inventory 盤點所有模組，回傳是否有須由專案先處理的項目。
func (p *project) inventory(ctx context.Context, logPath string) (bool, error) {
	var failed error
	for _, dir := range p.config.Modules {
		m, err := p.gorun.inspect(ctx, dir)
		if err != nil {
			failed = firstError(failed, failure{"prepare_failed", err.Error()})
			continue
		}
		p.modules = append(p.modules, m)
		p.report.Modules = append(p.report.Modules, m.report(p.target))
		reasons, warnings := m.obstacles(p.target)
		p.report.Reasons = append(p.report.Reasons, reasons...)
		for _, w := range warnings {
			p.warn(w)
		}
		if m.err != nil {
			if len(reasons) > 0 {
				p.warn(fmt.Sprintf("模組 %s 有須先處理的項目，無法完整讀取實際採用的版本，見 %s", code(dir), code(logPath)))
			} else {
				failed = firstError(failed, failure{"prepare_failed", fmt.Sprintf("無法讀取模組 %s 實際採用的版本，見 %s", code(dir), code(logPath))})
			}
		}
	}
	// 工作區模式的 go list 可能補寫 go.work.sum，還原後才進行後續步驟。
	for _, args := range [][]string{{"reset", "-q", "--hard"}, {"clean", "-q", "-ffdx"}} {
		if _, err := git(ctx, p.repo, gitEnv(), p.log, args...); err != nil {
			failed = firstError(failed, failure{"prepare_failed", "無法還原隔離副本，見 " + code(logPath)})
		}
	}
	return len(p.report.Reasons) > 0, failed
}

func firstError(first, next error) error {
	if first != nil {
		return first
	}
	return next
}

func (p *project) upgrade(ctx context.Context, logPath string) error {
	before := func(c *checkReport) *checkResult { return &c.Before }
	after := func(c *checkReport) *checkResult { return &c.After }
	p.progress("升級前檢查")
	if err := p.runChecks(ctx, "before", before); err != nil {
		return err
	}
	for _, c := range p.report.Checks {
		if c.Before.Status != "passed" {
			p.warn(fmt.Sprintf("檢查 %s 在升級前就未通過：%s", c.Name, status(c.Before.Status)))
		}
	}
	p.progress("更新相依")
	updated, err := p.update(ctx)
	if err != nil {
		return failure{"update_failed", "更新相依失敗，見 " + code(logPath)}
	}
	if !updated {
		for _, m := range p.report.Modules {
			m.After = m.Before
		}
	} else if done, err := p.verify(ctx, logPath); err != nil || done {
		return err
	}
	if len(p.config.Checks) == 0 {
		p.report.Status = "unverified"
		p.report.Reasons = append(p.report.Reasons, reason{"checks_missing", "沒有設定檢查，升級結果未經驗證"})
		return nil
	}
	p.progress("升級後檢查")
	if err := p.runChecks(ctx, "after", after); err != nil {
		return err
	}
	p.report.Status = "passed"
	for _, c := range p.report.Checks {
		if c.After.Status == "passed" {
			continue
		}
		note := "升級前通過"
		if c.Before.Status != "passed" {
			note = "升級前就未通過"
		}
		p.report.Status = "failed"
		p.report.Reasons = append(p.report.Reasons, reason{"checks_failed",
			fmt.Sprintf("檢查 %s 升級後%s，%s，見 %s", c.Name, status(c.After.Status), note, code(c.After.Log))})
	}
	return nil
}

// update 更新需要變更的模組，回傳是否執行過更新。
func (p *project) update(ctx context.Context) (bool, error) {
	var changed []*module
	for _, m := range p.modules {
		if len(m.differences(p.target)) == 0 {
			continue
		}
		args := []string{"get"}
		if m.usesRudy() {
			args = append(args, rudyPath+"@"+p.target.Rudy)
		}
		if p.target.Corgi != "" {
			args = append(args, corgiPath+"@"+p.target.Corgi)
		}
		if _, err := p.gorun.run(ctx, filepath.Join(p.repo, m.dir), args...); err != nil {
			return true, err
		}
		changed = append(changed, m)
	}
	// 同一儲存庫的模組可能互相引用，全部更新版本後才整理。
	works := map[string]bool{}
	for _, m := range changed {
		if _, err := p.gorun.run(ctx, filepath.Join(p.repo, m.dir), "mod", "tidy"); err != nil {
			return true, err
		}
	}
	for _, m := range changed {
		if m.ownVendor {
			// go mod vendor 不支援工作區模式。
			if _, err := p.gorun.exec(ctx, filepath.Join(p.repo, m.dir), []string{"GOWORK=off"}, "mod", "vendor"); err != nil {
				return true, err
			}
		}
		if m.work == "" || works[m.work] {
			continue
		}
		works[m.work] = true
		dir := filepath.Dir(m.work)
		// 相依可能提高模組的 Go 下限，go.work 須同步提高。
		if _, err := p.gorun.run(ctx, dir, "work", "use"); err != nil {
			return true, err
		}
		if hasVendor(dir) {
			if _, err := p.gorun.run(ctx, dir, "work", "vendor"); err != nil {
				return true, err
			}
		}
	}
	return len(changed) > 0, nil
}

// verify 重新讀取實際版本並產生修補檔。有結論而不需執行升級後檢查時回傳 true。
func (p *project) verify(ctx context.Context, logPath string) (bool, error) {
	var mismatches, replaced []reason
	for i, old := range p.modules {
		m, err := p.gorun.inspect(ctx, old.dir)
		if err != nil {
			return false, failure{"update_failed", err.Error()}
		}
		p.report.Modules[i].After = &m.state
		for _, x := range m.dependencies(p.target) {
			where := fmt.Sprintf("模組 %s 的 %s ", code(m.dir), x.label)
			switch {
			case x.dep != nil && x.dep.Replace != "":
				replaced = append(replaced, reason{"replace_active", where + "更新後由 " + code(x.dep.Replace) + " 替換"})
			case x.target == "" || x.path == rudyPath && !old.usesRudy():
			case x.dep.declared() && x.dep.Actual != x.target:
				mismatches = append(mismatches, reason{"version_mismatch", fmt.Sprintf("%s實際採用 %s，不是指定的 %s", where, code(x.dep.Actual), x.target)})
			case x.path == rudyPath && !x.dep.declared():
				mismatches = append(mismatches, reason{"version_mismatch", where + "在整理相依後已不存在，可能沒有程式引用"})
			case x.dep != nil && x.dep.Actual != x.target:
				p.warn(fmt.Sprintf("%s沒有被引用，僅出現在模組圖（%s），不列入版本核對", where, code(x.dep.Actual)))
			}
		}
		if m.err != nil && len(replaced) == 0 {
			return false, failure{"update_failed", fmt.Sprintf("無法讀取模組 %s 更新後的版本，見 %s", code(m.dir), code(logPath))}
		}
	}
	files, err := writePatch(ctx, p.repo, filepath.Join(p.base, "tmp", "patch-index"), filepath.Join(p.base, "upgrade.patch"), p.log)
	if err != nil {
		return false, failure{"update_failed", "無法產生修補檔，見 " + code(logPath)}
	}
	if len(files) > 0 {
		p.report.Patch, p.report.ChangedFiles = p.config.Name+"/upgrade.patch", files
	}
	switch {
	case len(replaced) > 0:
		p.report.Status = "blocked"
	case len(mismatches) > 0:
		p.report.Status = "failed"
	}
	p.report.Reasons = append(p.report.Reasons, append(replaced, mismatches...)...)
	return p.report.Status != "", nil
}

// runChecks 在用完即刪的副本執行檢查，檢查的任何改動都不會影響更新結果與修補檔。
func (p *project) runChecks(ctx context.Context, stage string, result func(*checkReport) *checkResult) error {
	if len(p.config.Checks) == 0 {
		return nil
	}
	root := filepath.Join(p.base, "check-"+stage)
	defer os.RemoveAll(root)
	prepareFailed := failure{"prepare_failed", "無法建立執行檢查的副本，見 " + code(p.config.Name+"/logs/prepare.log")}
	if err := copyCommit(ctx, p.repo, p.report.Commit, root, p.log); err != nil {
		return prepareFailed
	}
	if stage == "after" && p.report.Patch != "" {
		if _, err := git(ctx, root, gitEnv(), p.log, "apply", "--whitespace=nowarn", filepath.Join(p.out, p.report.Patch)); err != nil {
			return failure{"update_failed", "修補檔無法套回指定提交，見 " + code(p.config.Name+"/logs/prepare.log")}
		}
	}
	copied := goRunner{root: root, env: p.gorun.env, log: p.log}
	env := checkEnv(p.environ, p.settings, p.config.Env, p.isolated)
	for i, c := range p.config.Checks {
		if ctx.Err() != nil {
			break
		}
		dir := filepath.Join(root, c.Dir)
		res := result(p.report.Checks[i])
		// 前面的檢查可能改動副本，無法判讀 go.work 時交由檢查命令自行回報。
		work, _ := copied.workEnv(ctx, dir)
		rel := p.config.Name + "/logs/" + stage + "-" + c.Name + ".log"
		*res = runCheck(ctx, c, dir, append(append([]string{}, env...), work...), filepath.Join(p.out, rel))
		res.Log = rel
	}
	return ctx.Err()
}

func runCheck(ctx context.Context, c checkConfig, dir string, env []string, logPath string) checkResult {
	res := checkResult{Status: "failed", ExitCode: -1}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return res
	}
	defer log.Close()
	limited, cancel := context.WithTimeout(ctx, c.limit)
	defer cancel()
	start := time.Now()
	err = command{dir: dir, env: env, args: c.Command, stdout: log, stderr: log}.run(limited)
	res.Seconds = float64(time.Since(start).Milliseconds()) / 1000
	var exit *exec.ExitError
	switch {
	case err == nil:
		res.Status, res.ExitCode = "passed", 0
	case ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded):
		res.Status = "timeout"
	case errors.As(err, &exit):
		res.ExitCode = exit.ExitCode()
	default:
		fmt.Fprintf(log, "無法執行命令：%v\n", err)
	}
	return res
}

func (p *project) warn(text string) { p.report.Warnings = append(p.report.Warnings, text) }
