// Package job defines scheduled jobs and their on-disk layout:
//
//	<home>/jobs/<project-slug>/<name>/
//	  job.yaml     definition (written by the CLI)
//	  prompt.md    the task (written by the user)
//	  state.md     the agent's memory (written by the runner from the agent's answer)
//	  inbox.md     messages for the next run (appended by the CLI, cleared by the runner)
//	  sched.json   scheduling state (written by the daemon)
//	  runs/        run records, logs and index.jsonl (written by the runner)
//	  workspace/   working directory for global jobs
package job

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/sched"
)

// GlobalSlug is the project slug for jobs that don't belong to a project.
const GlobalSlug = "_global"

var (
	Runners     = []string{"claude", "codex"}
	Permissions = []string{"read", "edit", "full"}
	Catchups    = []string{"once", "skip"}
	MCPModes    = []string{"inherit", "job-only"}
)

// Job is the definition stored in job.yaml.
type Job struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Absolute project directory; empty for global jobs. Runs start here.
	Project  string `yaml:"project,omitempty" json:"project,omitempty"`
	Schedule string `yaml:"schedule" json:"schedule"`
	// IANA timezone for the schedule; empty means the machine's local zone.
	TZ     string `yaml:"tz,omitempty" json:"tz,omitempty"`
	Runner string `yaml:"runner" json:"runner"`
	Model  string `yaml:"model,omitempty" json:"model,omitempty"`
	// read | edit | full; see the runner adapters for what each maps to.
	Permissions string `yaml:"permissions" json:"permissions"`
	// Extra tools pre-approved for Claude runs, e.g. "Bash(git log:*)".
	AllowedTools []string `yaml:"allowed_tools,omitempty" json:"allowed_tools,omitempty"`
	Timeout      string   `yaml:"timeout" json:"timeout"`
	MaxBudgetUSD float64  `yaml:"max_budget_usd,omitempty" json:"max_budget_usd,omitempty"`
	// once: after downtime, run once for all missed fires. skip: don't catch up.
	Catchup string `yaml:"catchup" json:"catchup"`
	// inherit: the agent's normal MCP config. job-only: only <job>/mcp.json.
	MCP       string            `yaml:"mcp" json:"mcp"`
	Enabled   bool              `yaml:"enabled" json:"enabled"`
	Env       map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	ExtraArgs []string          `yaml:"extra_args,omitempty" json:"extra_args,omitempty"`
	CreatedAt time.Time         `yaml:"created_at" json:"created_at"`
	// Set when a paused job is resumed, so fires missed while paused are not
	// caught up.
	ResumedAt *time.Time `yaml:"resumed_at,omitempty" json:"resumed_at,omitempty"`

	ID  string `yaml:"-" json:"id"` // <slug>/<name>
	Dir string `yaml:"-" json:"dir"`
}

func (j *Job) Slug() string       { return filepath.Base(filepath.Dir(j.Dir)) }
func (j *Job) DefPath() string    { return filepath.Join(j.Dir, "job.yaml") }
func (j *Job) PromptPath() string { return filepath.Join(j.Dir, "prompt.md") }
func (j *Job) StatePath() string  { return filepath.Join(j.Dir, "state.md") }
func (j *Job) InboxPath() string  { return filepath.Join(j.Dir, "inbox.md") }
func (j *Job) SchedPath() string  { return filepath.Join(j.Dir, "sched.json") }
func (j *Job) LockPath() string   { return filepath.Join(j.Dir, "run.lock") }
func (j *Job) RunsDir() string    { return filepath.Join(j.Dir, "runs") }
func (j *Job) IndexPath() string  { return filepath.Join(j.Dir, "runs", "index.jsonl") }
func (j *Job) MCPPath() string    { return filepath.Join(j.Dir, "mcp.json") }
func (j *Job) Workspace() string  { return filepath.Join(j.Dir, "workspace") }
func (j *Job) IsGlobal() bool     { return j.Project == "" }

// WorkDir is where the agent runs: the project, or the job's workspace.
func (j *Job) WorkDir() string {
	if j.IsGlobal() {
		return j.Workspace()
	}
	return j.Project
}

// TimeoutDuration parses Timeout, defaulting to 30 minutes.
func (j *Job) TimeoutDuration() time.Duration {
	if d, err := time.ParseDuration(j.Timeout); err == nil && d > 0 {
		return d
	}
	return 30 * time.Minute
}

// ParsedSchedule parses the schedule in the job's timezone.
func (j *Job) ParsedSchedule() (sched.Schedule, error) {
	return sched.Parse(j.Schedule, j.TZ)
}

// Anchor is the time after which fires count as due: the later of the last
// scheduled fire, creation, and the last resume.
func (j *Job) Anchor(lastScheduled time.Time) time.Time {
	a := j.CreatedAt
	if j.ResumedAt != nil && j.ResumedAt.After(a) {
		a = *j.ResumedAt
	}
	if lastScheduled.After(a) {
		a = lastScheduled
	}
	return a
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ValidateName checks a job name is a safe directory name.
func ValidateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("invalid job name %q: use lowercase letters, digits, '-' and '_' (max 63 chars)", name)
	}
	return nil
}

func oneOf(field, v string, allowed []string) error {
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return fmt.Errorf("invalid %s %q (allowed: %s)", field, v, strings.Join(allowed, ", "))
}

// Validate checks every field that would otherwise fail at run time.
func (j *Job) Validate() error {
	if err := ValidateName(j.Name); err != nil {
		return err
	}
	if j.Project != "" && !filepath.IsAbs(j.Project) {
		return fmt.Errorf("project must be an absolute path, got %q", j.Project)
	}
	if _, err := j.ParsedSchedule(); err != nil {
		return err
	}
	if err := oneOf("runner", j.Runner, Runners); err != nil {
		return err
	}
	if err := oneOf("permissions", j.Permissions, Permissions); err != nil {
		return err
	}
	if err := oneOf("catchup", j.Catchup, Catchups); err != nil {
		return err
	}
	if err := oneOf("mcp", j.MCP, MCPModes); err != nil {
		return err
	}
	if j.Timeout != "" {
		if d, err := time.ParseDuration(j.Timeout); err != nil || d <= 0 {
			return fmt.Errorf("invalid timeout %q (use e.g. 30m, 1h)", j.Timeout)
		}
	}
	if j.MaxBudgetUSD < 0 {
		return errors.New("max_budget_usd must be >= 0")
	}
	return nil
}

// ApplyDefaults fills unset fields.
func (j *Job) ApplyDefaults(defaultRunner string) {
	if j.Runner == "" {
		j.Runner = defaultRunner
	}
	if j.Runner == "" {
		j.Runner = "claude"
	}
	if j.Permissions == "" {
		j.Permissions = "read"
	}
	if j.Catchup == "" {
		j.Catchup = "once"
	}
	if j.MCP == "" {
		j.MCP = "inherit"
	}
	if j.Timeout == "" {
		j.Timeout = "30m"
	}
	if j.CreatedAt.IsZero() {
		j.CreatedAt = time.Now().Truncate(time.Second)
	}
}

// ProjectSlug names the directory holding a project's jobs: the project's
// base name plus a short hash of its full path, so two repos named "web"
// don't collide.
func ProjectSlug(project string) string {
	if project == "" {
		return GlobalSlug
	}
	base := strings.ToLower(filepath.Base(project))
	base = regexp.MustCompile(`[^a-z0-9_-]+`).ReplaceAllString(base, "-")
	base = strings.Trim(base, "-")
	if base == "" {
		base = "project"
	}
	sum := sha1.Sum([]byte(project))
	return base + "-" + hex.EncodeToString(sum[:])[:4]
}

// DirFor returns the job directory for a project and name.
func DirFor(jobsDir, project, name string) string {
	return filepath.Join(jobsDir, ProjectSlug(project), name)
}

// Load reads job.yaml from dir.
func Load(dir string) (*Job, error) {
	data, err := os.ReadFile(filepath.Join(dir, "job.yaml"))
	if err != nil {
		return nil, err
	}
	j := &Job{}
	if err := yaml.Unmarshal(data, j); err != nil {
		return nil, fmt.Errorf("parse %s: %w", filepath.Join(dir, "job.yaml"), err)
	}
	j.Dir = dir
	j.ID = filepath.Base(filepath.Dir(dir)) + "/" + filepath.Base(dir)
	if j.Name == "" {
		j.Name = filepath.Base(dir)
	}
	return j, nil
}

// Save writes job.yaml atomically.
func (j *Job) Save() error {
	data, err := yaml.Marshal(j)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(j.DefPath(), data, 0o644)
}

// LoadError records a job directory whose job.yaml could not be loaded.
type LoadError struct {
	Dir string
	Err error
}

// LoadAll loads every job under jobsDir, sorted by ID.
func LoadAll(jobsDir string) ([]*Job, []LoadError) {
	var jobs []*Job
	var errs []LoadError
	paths, _ := filepath.Glob(filepath.Join(jobsDir, "*", "*", "job.yaml"))
	for _, p := range paths {
		j, err := Load(filepath.Dir(p))
		if err != nil {
			errs = append(errs, LoadError{Dir: filepath.Dir(p), Err: err})
			continue
		}
		jobs = append(jobs, j)
	}
	return jobs, errs // Glob returns paths in lexical order, i.e. sorted by ID
}

// Resolve finds a job by reference. A reference is either "<slug>/<name>" or
// a bare name, which is matched in this order: the current project, global
// jobs, then any project if the name is unique.
func Resolve(jobsDir, ref, currentProject string) (*Job, error) {
	if strings.Contains(ref, "/") {
		dir := filepath.Join(jobsDir, filepath.Clean(ref))
		if !strings.HasPrefix(dir, filepath.Clean(jobsDir)+string(filepath.Separator)) {
			return nil, fmt.Errorf("invalid job reference %q", ref)
		}
		j, err := Load(dir)
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no job %q", ref)
		}
		return j, err
	}
	if currentProject != "" {
		if j, err := Load(DirFor(jobsDir, currentProject, ref)); err == nil {
			return j, nil
		}
	}
	if j, err := Load(DirFor(jobsDir, "", ref)); err == nil {
		return j, nil
	}
	jobs, _ := LoadAll(jobsDir)
	var matches []*Job
	for _, j := range jobs {
		if j.Name == ref {
			matches = append(matches, j)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("no job named %q (see 'agentcron list --all')", ref)
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = m.ID
		}
		return nil, fmt.Errorf("job name %q is ambiguous, use one of: %s", ref, strings.Join(ids, ", "))
	}
}
