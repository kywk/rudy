package upgrade

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type report struct {
	Command   string           `json:"command"`
	StartedAt string           `json:"startedAt"`
	Target    target           `json:"target"`
	Projects  []*projectReport `json:"projects"`
}

type target struct {
	Rudy  string `json:"rudy"`
	Corgi string `json:"corgi"`
}

type projectReport struct {
	Name         string          `json:"name"`
	Status       string          `json:"status"`
	Reasons      []reason        `json:"reasons"`
	Commit       string          `json:"commit"`
	SourceDirty  bool            `json:"sourceDirty"`
	Modules      []*moduleReport `json:"modules"`
	Checks       []*checkReport  `json:"checks"`
	Patch        string          `json:"patch"`
	ChangedFiles []string        `json:"changedFiles"`
	Warnings     []string        `json:"warnings"`
}

type reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type moduleReport struct {
	Dir         string       `json:"dir"`
	Path        string       `json:"path"`
	Workspace   bool         `json:"workspace"`
	Source      string       `json:"source"`
	Before      *moduleState `json:"before"`
	After       *moduleState `json:"after"`
	Differences []difference `json:"differences"`
}

type moduleState struct {
	Go        string      `json:"go"`
	Toolchain string      `json:"toolchain"`
	Rudy      *dependency `json:"rudy"`
	Corgi     *dependency `json:"corgi"`
}

type dependency struct {
	Declared string `json:"declared"`
	Actual   string `json:"actual"`
	Indirect bool   `json:"indirect"`
	Replace  string `json:"replace"`
}

type difference struct {
	Module string `json:"module"`
	Actual string `json:"actual"`
	Target string `json:"target"`
}

type checkReport struct {
	Name   string      `json:"name"`
	Before checkResult `json:"before"`
	After  checkResult `json:"after"`
}

// checkResult 沒有正常結束代碼時（未執行、逾時、無法啟動），ExitCode 為 -1。
type checkResult struct {
	Status   string  `json:"status"`
	ExitCode int     `json:"exitCode"`
	Seconds  float64 `json:"seconds"`
	Log      string  `json:"log"`
}

func newProjectReport(p projectConfig) *projectReport {
	r := &projectReport{Name: p.Name, Reasons: []reason{}, Modules: []*moduleReport{},
		Checks: []*checkReport{}, ChangedFiles: []string{}, Warnings: []string{}}
	for _, c := range p.Checks {
		notRun := checkResult{Status: "not_run", ExitCode: -1}
		r.Checks = append(r.Checks, &checkReport{Name: c.Name, Before: notRun, After: notRun})
	}
	return r
}

func (r *report) write(out string) error {
	var js bytes.Buffer
	enc := json.NewEncoder(&js)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "report.json"), js.Bytes(), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "report.md"), []byte(r.markdown()), 0o644)
}

var statusText = map[string]string{
	"passed": "通過", "failed": "失敗", "blocked": "受阻", "unverified": "未驗證", "skipped": "略過",
	"inventoried": "已盤點", "timeout": "逾時", "not_run": "未執行",
}

func status(code string) string { return fmt.Sprintf("%s（`%s`）", statusText[code], code) }

func yesNo(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

// code 以行內程式碼呈現外部名稱，避免破壞表格或產生標記。
func code(s string) string {
	if s == "" {
		return "－"
	}
	return "`" + strings.NewReplacer("`", "'", "|", `\|`, "\n", " ", "\r", " ").Replace(s) + "`"
}

func (r *report) markdown() string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("# Rudy 批次升級報告\n")
	p("- 命令：%s", code(r.Command))
	p("- 開始時間：%s", r.StartedAt)
	p("- 目標 Rudy：%s", code(r.Target.Rudy))
	p("- 目標 Corgi SDK：%s\n", code(r.Target.Corgi))
	p("| 專案 | 結果 | 提交 |\n| --- | --- | --- |")
	for _, x := range r.Projects {
		p("| %s | %s | %s |", code(x.Name), status(x.Status), code(x.Commit))
	}
	for _, x := range r.Projects {
		p("\n## %s\n", x.Name)
		p("- 結果：%s", status(x.Status))
		p("- 提交：%s", code(x.Commit))
		p("- 來源有未提交修改：%s", yesNo(x.SourceDirty))
		p("- 修補檔：%s", code(x.Patch))
		list := func(title string, items []string) {
			if len(items) > 0 {
				p("\n### %s\n", title)
				for _, item := range items {
					p("- %s", item)
				}
			}
		}
		var reasons, files []string
		for _, y := range x.Reasons {
			reasons = append(reasons, code(y.Code)+"："+y.Message)
		}
		for _, f := range x.ChangedFiles {
			files = append(files, code(f))
		}
		list("原因", reasons)
		list("提醒", x.Warnings)
		if len(x.Modules) > 0 {
			p("\n### 模組\n")
			p("| 目錄 | 模組 | 受 go.work 影響 | 取得方式 | 階段 | Go | 工具鏈 | Rudy | Corgi SDK |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
			var differences []string
			for _, m := range x.Modules {
				m.row(p, "升級前", m.Before)
				m.row(p, "升級後", m.After)
				for _, d := range m.Differences {
					differences = append(differences, fmt.Sprintf("%s：%s 目前為 %s，目標為 %s", code(m.Dir), code(d.Module), code(d.Actual), code(d.Target)))
				}
			}
			list("版本差異", differences)
		}
		if len(x.Checks) > 0 {
			p("\n### 檢查\n")
			p("| 名稱 | 階段 | 結果 | 結束代碼 | 秒數 | 記錄 |\n| --- | --- | --- | --- | --- | --- |")
			for _, c := range x.Checks {
				c.Before.row(p, c.Name, "升級前")
				c.After.row(p, c.Name, "升級後")
			}
		}
		list("變更檔案", files)
	}
	return b.String()
}

func (m *moduleReport) row(p func(string, ...any), stage string, s *moduleState) {
	if s == nil {
		return
	}
	p("| %s | %s | %s | %s | %s | %s | %s | %s | %s |", code(m.Dir), code(m.Path), yesNo(m.Workspace), code(m.Source),
		stage, code(s.Go), code(s.Toolchain), s.Rudy.text(), s.Corgi.text())
}

func (d *dependency) text() string {
	if d == nil {
		return "未使用"
	}
	text := fmt.Sprintf("宣告 %s，實際 %s", code(d.Declared), code(d.Actual))
	if d.Indirect {
		text += "，間接"
	}
	if d.Replace != "" {
		text += "，替換為 " + code(d.Replace)
	}
	return text
}

func (c checkResult) row(p func(string, ...any), name, stage string) {
	p("| %s | %s | %s | %d | %.3f | %s |", code(name), stage, status(c.Status), c.ExitCode, c.Seconds, code(c.Log))
}
