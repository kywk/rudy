package upgrade

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// validateRepo 確認 repo 是 Git 儲存庫的根目錄，回傳所有不可放置輸出的目錄。
func validateRepo(ctx context.Context, repo string) ([]string, error) {
	notRepo := errors.New("repo 不存在或不是 Git 儲存庫的根目錄")
	if info, err := os.Stat(repo); err != nil || !info.IsDir() {
		return nil, notRepo
	}
	root, err := git(ctx, repo, gitEnv(), io.Discard, "rev-parse", "--show-toplevel")
	if err != nil { // 裸儲存庫沒有工作樹。
		root, err = git(ctx, repo, gitEnv(), io.Discard, "rev-parse", "--absolute-git-dir")
	}
	if err != nil || !sameFile(repo, strings.TrimSuffix(root, "\n")) {
		return nil, notRepo
	}
	common, err := git(ctx, repo, gitEnv(), io.Discard, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, notRepo
	}
	dirs := []string{repo, strings.TrimSuffix(common, "\n")}
	list, err := git(ctx, repo, gitEnv(), io.Discard, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, notRepo
	}
	for _, line := range strings.Split(list, "\x00") {
		if dir, ok := strings.CutPrefix(line, "worktree "); ok {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// createOut 建立輸出目錄並回傳實體路徑。目錄須不存在或為空，且不在 forbidden 之內。
func createOut(out string, forbidden []string) (string, error) {
	out, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(out)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if len(entries) > 0 {
		return "", errors.New("輸出目錄不是空的")
	}
	existing := out
	for {
		if _, err := os.Stat(existing); err == nil {
			break
		}
		existing = filepath.Dir(existing)
	}
	if existing, err = filepath.EvalSymlinks(existing); err != nil {
		return "", err
	}
	for dir := existing; ; dir = filepath.Dir(dir) {
		for _, f := range forbidden {
			if sameFile(dir, f) {
				return "", errors.New("輸出目錄不可位於專案儲存庫內")
			}
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(out)
}

// sourceDirty 判斷來源是否有未提交修改，不更新索引，也不執行來源設定的篩選程式。
func sourceDirty(ctx context.Context, repo string, log io.Writer) (bool, error) {
	if bare, err := git(ctx, repo, gitEnv(), log, "rev-parse", "--is-bare-repository"); err != nil || strings.TrimSpace(bare) == "true" {
		return false, err
	}
	// 沒有符合的設定時 git config 會回 1，後續命令仍會回報真正的錯誤。
	names, _ := git(ctx, repo, gitEnv(), log, "config", "--name-only", "-z", "--get-regexp", `^filter\..*\.(clean|smudge|process|required)$`)
	var disable [][2]string
	for _, name := range strings.Split(names, "\x00") {
		if strings.HasSuffix(name, ".required") {
			disable = append(disable, [2]string{name, "false"})
		} else if name != "" {
			disable = append(disable, [2]string{name, ""})
		}
	}
	out, err := git(ctx, repo, gitEnv(disable...), log, "status", "--porcelain", "--no-renames", "--ignore-submodules=dirty")
	return out != "", err
}

// copyCommit 只取得指定提交及標籤，建立沒有遠端、掛鉤與共用物件的獨立儲存庫。
func copyCommit(ctx context.Context, source, commit, dst string, log io.Writer) error {
	if _, err := git(ctx, "/", gitEnv(), log, "init", "-q", "--template=", dst); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"fetch", "-q", "--no-tags", "--update-shallow", "--no-write-fetch-head", source, commit, "+refs/tags/*:refs/tags/*"},
		{"checkout", "-q", "--detach", commit},
	} {
		if _, err := git(ctx, dst, gitEnv(), log, args...); err != nil {
			return err
		}
	}
	return nil
}

// writePatch 以暫用索引比對工作樹與 HEAD，包含被忽略的新檔。沒有變更時不留下檔案。
func writePatch(ctx context.Context, repo, index, patch string, log io.Writer) ([]string, error) {
	env := append(gitEnv(), "GIT_INDEX_FILE="+index)
	for _, args := range [][]string{{"read-tree", "HEAD"}, {"add", "-A", "-f", "."}} {
		if _, err := git(ctx, repo, env, log, args...); err != nil {
			return nil, err
		}
	}
	names, err := git(ctx, repo, env, log, "diff", "--cached", "--no-renames", "--name-only", "-z", "HEAD")
	if err != nil || names == "" {
		return nil, err
	}
	f, err := os.Create(patch)
	if err != nil {
		return nil, err
	}
	err = command{dir: repo, env: env, stdout: f, stderr: log, args: []string{"git", "diff", "--cached", "--no-renames",
		"--binary", "--full-index", "--no-color", "--no-ext-diff", "--no-textconv", "HEAD"}}.run(ctx)
	return strings.Split(strings.TrimSuffix(names, "\x00"), "\x00"), errors.Join(err, f.Close())
}

// checkPath 確認 rel 逐層都是實際目錄，沒有經由符號連結。
func checkPath(root, rel string) error {
	dir := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil {
			return errors.New("不存在")
		}
		if !info.IsDir() {
			return errors.New("不是目錄，或經由符號連結")
		}
	}
	return nil
}

// checkRegular 避免 go 命令透過符號連結讀寫副本以外的檔案。
func checkRegular(dir string, names ...string) error {
	for _, name := range names {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New(name + " 為符號連結")
		}
	}
	return nil
}
