package upgrade

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type config struct {
	Projects []projectConfig `json:"projects"`
}

type projectConfig struct {
	Name    string        `json:"name"`
	Repo    string        `json:"repo"`
	Ref     string        `json:"ref"`
	Modules []string      `json:"modules"`
	Checks  []checkConfig `json:"checks"`
	Env     []string      `json:"env"`
}

type checkConfig struct {
	Name    string   `json:"name"`
	Dir     string   `json:"dir"`
	Command []string `json:"command"`
	Timeout string   `json:"timeout"`

	limit time.Duration
}

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	envPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func loadConfig(path string) (*config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var c config
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("JSON 尾端有多餘內容")
	}
	if len(c.Projects) == 0 {
		return nil, errors.New("projects 不可為空")
	}
	seen := map[string]bool{}
	for i := range c.Projects {
		p := &c.Projects[i]
		if err := uniqueName(seen, p.Name); err != nil {
			return nil, fmt.Errorf("projects[%d]：%w", i, err)
		}
		if err := p.normalize(); err != nil {
			return nil, fmt.Errorf("專案 %s：%w", p.Name, err)
		}
	}
	return &c, nil
}

// uniqueName 不分大小寫比對，避免在不分大小寫的檔案系統共用目錄或記錄檔。
func uniqueName(seen map[string]bool, name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("name %q 只能使用英數、-、_", name)
	}
	key := strings.ToLower(name)
	if seen[key] {
		return fmt.Errorf("name %q 重複", name)
	}
	seen[key] = true
	return nil
}

// normalize 補上預設值並檢查格式，不讀取儲存庫。
func (p *projectConfig) normalize() error {
	if !filepath.IsAbs(p.Repo) {
		return errors.New("repo 須為絕對路徑")
	}
	if p.Ref == "" {
		p.Ref = "HEAD"
	}
	if strings.HasPrefix(p.Ref, "-") || strings.ContainsAny(p.Ref, "\x00\n") {
		return errors.New("ref 格式錯誤")
	}
	if len(p.Modules) == 0 {
		p.Modules = []string{"."}
	}
	modules := map[string]bool{}
	for i, m := range p.Modules {
		dir, err := localPath(m)
		if err != nil {
			return fmt.Errorf("modules：%w", err)
		}
		if modules[dir] {
			return fmt.Errorf("模組 %q 重複", m)
		}
		modules[dir] = true
		p.Modules[i] = dir
	}
	for _, name := range p.Env {
		if !envPattern.MatchString(name) {
			return errors.New("env 只能列出變數名稱")
		}
	}
	checks := map[string]bool{}
	for i := range p.Checks {
		c := &p.Checks[i]
		if err := uniqueName(checks, c.Name); err != nil {
			return fmt.Errorf("checks[%d]：%w", i, err)
		}
		if err := c.normalize(p.Modules[0]); err != nil {
			return fmt.Errorf("檢查 %s：%w", c.Name, err)
		}
	}
	return nil
}

func (c *checkConfig) normalize(defaultDir string) (err error) {
	if c.Dir == "" {
		c.Dir = defaultDir
	}
	if c.Dir, err = localPath(c.Dir); err != nil {
		return fmt.Errorf("dir：%w", err)
	}
	if len(c.Command) == 0 || c.Command[0] == "" {
		return errors.New("command 不可為空")
	}
	c.limit = 10 * time.Minute
	if c.Timeout != "" {
		if c.limit, err = time.ParseDuration(c.Timeout); err != nil || c.limit <= 0 {
			return errors.New("timeout 須為正的時間長度，例如 10m")
		}
	}
	return nil
}

func localPath(p string) (string, error) {
	if !filepath.IsLocal(p) || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("%q 須為儲存庫內的相對路徑", p)
	}
	return filepath.Clean(p), nil
}
