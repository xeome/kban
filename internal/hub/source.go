package hub

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type source struct {
	Project string `json:"project"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Task    string `json:"task"`
}

// A worktree's .git is a file naming its repository's: gitdir: <repo>/.git/worktrees/<id>.
func projectOf(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		git := filepath.Join(d, ".git")
		if fi, err := os.Stat(git); err == nil {
			src := []byte{}
			if !fi.IsDir() {
				src, _ = os.ReadFile(git)
			}
			if gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(src)), "gitdir: "); ok {
				if !filepath.IsAbs(gitdir) {
					gitdir = filepath.Join(d, gitdir)
				}
				if repo, _, ok := strings.Cut(filepath.ToSlash(gitdir), "/.git/worktrees/"); ok {
					return filepath.Base(repo)
				}
			}
			return filepath.Base(d)
		}
		if filepath.Dir(d) == d {
			return filepath.Base(dir)
		}
	}
}

// where is read at each ask: branches move.
func where(cwd string) source {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "git", "-C", cwd, "branch", "--show-current").Output()
	path := cwd
	if home, err := os.UserHomeDir(); err == nil && (cwd == home || strings.HasPrefix(cwd, home+string(filepath.Separator))) {
		path = "~" + cwd[len(home):]
	}
	return source{Project: projectOf(cwd), Path: path, Branch: strings.TrimSpace(string(out))}
}
