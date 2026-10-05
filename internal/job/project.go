package job

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DetectProject maps a directory to its project root. Inside a git repo that
// is the main worktree's top level (so linked worktrees map to the same
// project); otherwise it is the directory itself. Symlinks are resolved so
// the same project always gets the same slug.
func DetectProject(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	out, err := exec.Command("git", "-C", abs, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return abs, nil // not a git repo (or no git): the directory is the project
	}
	common := strings.TrimSpace(string(out))
	root := ""
	if filepath.Base(common) == ".git" {
		root = filepath.Dir(common)
	} else {
		// Bare repo or unusual layout: fall back to this worktree's top level.
		top, err := exec.Command("git", "-C", abs, "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return abs, nil
		}
		root = strings.TrimSpace(string(top))
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return root, nil
}

// CurrentProject detects the project for the process's working directory,
// returning "" if it can't be determined.
func CurrentProject() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	p, err := DetectProject(wd)
	if err != nil {
		return ""
	}
	return p
}
