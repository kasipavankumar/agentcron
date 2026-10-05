package job

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectSlug(t *testing.T) {
	a := ProjectSlug("/home/k/code/web")
	b := ProjectSlug("/home/k/other/web")
	if !strings.HasPrefix(a, "web-") || a == b {
		t.Fatalf("slugs %q %q should share the base name but differ", a, b)
	}
	if ProjectSlug("") != GlobalSlug {
		t.Fatal("empty project should be global")
	}
	if s := ProjectSlug("/x/My Project!"); !strings.HasPrefix(s, "my-project-") {
		t.Fatalf("unsanitised slug %q", s)
	}
}

func newJob(t *testing.T, jobsDir, project, name string) *Job {
	t.Helper()
	j := &Job{Name: name, Project: project, Schedule: "@daily", Enabled: true, Dir: DirFor(jobsDir, project, name)}
	j.ApplyDefaults("claude")
	if err := j.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := j.Save(); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestResolve(t *testing.T) {
	jobs := t.TempDir()
	newJob(t, jobs, "/p/a", "audit")
	newJob(t, jobs, "/p/b", "audit")
	newJob(t, jobs, "", "brief")
	newJob(t, jobs, "/p/b", "only-b")

	if j, err := Resolve(jobs, "audit", "/p/a"); err != nil || j.Project != "/p/a" {
		t.Fatalf("current project should win: %v %v", j, err)
	}
	if _, err := Resolve(jobs, "audit", "/elsewhere"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("want ambiguity error, got %v", err)
	}
	if j, err := Resolve(jobs, "brief", "/p/a"); err != nil || !j.IsGlobal() {
		t.Fatalf("global fallback: %v %v", j, err)
	}
	if j, err := Resolve(jobs, "only-b", ""); err != nil || j.Project != "/p/b" {
		t.Fatalf("unique name anywhere: %v %v", j, err)
	}
	if j, err := Resolve(jobs, ProjectSlug("/p/b")+"/audit", ""); err != nil || j.Project != "/p/b" {
		t.Fatalf("full id: %v %v", j, err)
	}
	if _, err := Resolve(jobs, "../../etc", ""); err == nil {
		t.Fatal("path traversal must fail")
	}
	all, errs := LoadAll(jobs)
	if len(all) != 4 || len(errs) != 0 {
		t.Fatalf("LoadAll = %d jobs, %v", len(all), errs)
	}
}

func TestValidate(t *testing.T) {
	j := &Job{Name: "ok", Schedule: "0 9 * * *"}
	j.ApplyDefaults("")
	if err := j.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mut := range []func(*Job){
		func(j *Job) { j.Name = "Bad Name" },
		func(j *Job) { j.Schedule = "nope" },
		func(j *Job) { j.Runner = "gemini" },
		func(j *Job) { j.Permissions = "root" },
		func(j *Job) { j.Timeout = "soon" },
		func(j *Job) { j.Project = "relative/path" },
	} {
		c := *j
		mut(&c)
		if c.Validate() == nil {
			t.Errorf("expected invalid: %+v", c)
		}
	}
}

func TestAnchor(t *testing.T) {
	created := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	resumed := created.Add(48 * time.Hour)
	j := &Job{CreatedAt: created}
	if !j.Anchor(time.Time{}).Equal(created) {
		t.Fatal("no sched state: anchor is creation")
	}
	j.ResumedAt = &resumed
	if !j.Anchor(created.Add(time.Hour)).Equal(resumed) {
		t.Fatal("resume after last fire: anchor is resume time")
	}
	later := resumed.Add(time.Hour)
	if !j.Anchor(later).Equal(later) {
		t.Fatal("last fire after resume: anchor is last fire")
	}
}

func TestInbox(t *testing.T) {
	j := newJob(t, t.TempDir(), "", "x")
	now := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	if err := j.AppendNote("first\nsecond line", now); err != nil {
		t.Fatal(err)
	}
	snap, _ := os.ReadFile(j.InboxPath())
	if string(snap) != "- [2026-10-05 10:00] first\n  second line\n" {
		t.Fatalf("inbox = %q", snap)
	}
	// A note arriving during the run survives the clear.
	if err := j.AppendNote("late", now); err != nil {
		t.Fatal(err)
	}
	ok, err := j.ConsumeInbox(string(snap))
	if err != nil || !ok {
		t.Fatalf("consume: %v %v", ok, err)
	}
	rest, _ := os.ReadFile(j.InboxPath())
	if string(rest) != "- [2026-10-05 10:00] late\n" {
		t.Fatalf("after consume = %q", rest)
	}
	// An edit that rewrote the consumed part is left alone.
	os.WriteFile(j.InboxPath(), []byte("rewritten\n"), 0o644)
	if ok, _ := j.ConsumeInbox(string(rest)); ok {
		t.Fatal("should refuse to clear a rewritten inbox")
	}
}

func TestDetectProjectWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	repo := filepath.Join(root, "repo")
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	run(repo, "init", "-q")
	run(repo, "commit", "-q", "--allow-empty", "-m", "init")
	run(repo, "worktree", "add", "-q", filepath.Join(root, "wt"))

	for _, dir := range []string{repo, filepath.Join(repo, "sub"), filepath.Join(root, "wt")} {
		got, err := DetectProject(dir)
		if err != nil || got != repo {
			t.Errorf("DetectProject(%s) = %s, %v; want %s", dir, got, err, repo)
		}
	}
	plain := filepath.Join(root, "plain")
	os.Mkdir(plain, 0o755)
	if got, _ := DetectProject(plain); got != plain {
		t.Errorf("non-repo dir should be its own project, got %s", got)
	}
}
