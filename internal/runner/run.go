// Package runner executes a single run of a job: it assembles the prompt,
// starts a fresh agent process, parses its structured answer, saves the new
// state, clears the consumed inbox, records the run and sends notifications.
package runner

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/lockfile"
	"github.com/kasipavankumar/agentcron/internal/notify"
)

// ErrAlreadyRunning is returned when another run of the job holds its lock.
var ErrAlreadyRunning = errors.New("job is already running")

// Options describe why a run was started.
type Options struct {
	Trigger      string // "schedule" or "manual"
	ScheduledFor *time.Time
}

// killGrace is how long an agent gets to exit after SIGTERM before SIGKILL.
const killGrace = 10 * time.Second

// Execute runs the job once. It returns the final record; err is only
// non-nil when no run could be recorded at all (e.g. already running).
// Cancelling ctx interrupts the agent.
func Execute(ctx context.Context, j *job.Job, cfg *config.Config, opts Options) (*Record, error) {
	lock, err := lockfile.TryLock(j.LockPath())
	if errors.Is(err, lockfile.ErrLocked) {
		return nil, ErrAlreadyRunning
	}
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	if err := os.MkdirAll(j.RunsDir(), 0o755); err != nil {
		return nil, err
	}
	history, _ := ReadIndex(j, 3)
	var prev *Record
	if len(history) > 0 {
		prev = &history[len(history)-1]
	}
	if opts.Trigger == "" {
		opts.Trigger = "manual"
	}
	start := time.Now()
	id := newRunID(j, start)
	rec := &Record{
		RunID:        id,
		Job:          j.ID,
		RunNumber:    CountRuns(j) + 1,
		Trigger:      opts.Trigger,
		ScheduledFor: opts.ScheduledFor,
		StartedAt:    start,
		Runner:       j.Runner,
		Model:        j.Model,
		PID:          os.Getpid(),
		Status:       StatusRunning,
		WorkDir:      j.WorkDir(),
	}

	if msg := preflight(j); msg != "" {
		rec.Status, rec.Error = StatusBroken, msg
		return finish(cfg, j, rec, prev), nil
	}

	task, _ := fsutil.ReadFileOr(j.PromptPath(), "")
	state, _ := fsutil.ReadFileOr(j.StatePath(), "")
	inbox, _ := fsutil.ReadFileOr(j.InboxPath(), "")
	prompt := buildPrompt(promptInput{
		Job: j, RunNumber: rec.RunNumber, Trigger: opts.Trigger, Now: start,
		Task: task, State: state, Inbox: inbox, History: history, StateMaxChars: cfg.StateMaxChars,
	})
	if err := fsutil.WriteFileAtomic(PromptPath(j, id), []byte(prompt), 0o644); err != nil {
		return nil, err
	}
	if err := fsutil.WriteJSONAtomic(RecordPath(j, id), rec); err != nil {
		return nil, err
	}

	ad, _ := adapterFor(j.Runner) // runner validated in preflight
	schemaPath := filepath.Join(config.Home(), "output-schema.json")
	if err := fsutil.WriteFileAtomic(schemaPath, []byte(OutputSchema+"\n"), 0o644); err != nil {
		return nil, err
	}
	inv := invocation{Job: j, Cfg: cfg, SessionID: newUUID(), SchemaPath: schemaPath, LastPath: lastMsgPath(j, id)}

	exitCode, outcome, runErr := spawn(ctx, cfg.Binary(j.Runner), ad.args(inv), prompt, j, cfg, id)
	p := ad.parse(LogPath(j, id), ErrPath(j, id), inv.LastPath)

	rec.ExitCode = exitCode
	rec.SessionID = p.SessionID
	if rec.SessionID == "" && j.Runner == "claude" {
		rec.SessionID = inv.SessionID // we chose it with --session-id
	}
	rec.CostUSD = p.CostUSD
	rec.InputTokens, rec.OutputTokens = p.InputTokens, p.OutputTokens
	rec.PermissionDenials = p.PermissionDenials
	rec.ResumeCommand = ad.resumeCommand(rec.SessionID, j.WorkDir())

	switch {
	case runErr != nil:
		rec.Status, rec.Error = StatusFailed, "could not start agent: "+runErr.Error()
	case outcome == outcomeInterrupted:
		rec.Status, rec.Error = StatusFailed, "interrupted"
	case outcome == outcomeTimeout:
		rec.Status, rec.Error = StatusTimeout, fmt.Sprintf("killed after timeout of %s", j.TimeoutDuration())
	case p.AuthError:
		rec.Status, rec.Error = StatusAuthFailed, firstNonEmpty(p.ErrorText, "agent is not logged in")
	case p.Output == nil:
		rec.Status, rec.Error = StatusFailed, firstNonEmpty(p.ErrorText, "agent returned no structured answer")
	case !validAgentStatus(p.Output.Status):
		rec.Status, rec.Error = StatusFailed, fmt.Sprintf("agent returned invalid status %q", p.Output.Status)
	default:
		rec.Status = p.Output.Status
		if p.IsError && p.ErrorText != "" {
			rec.Warnings = append(rec.Warnings, "agent reported an error: "+p.ErrorText)
		}
		if exitCode != 0 {
			rec.Warnings = append(rec.Warnings, fmt.Sprintf("agent exited with code %d", exitCode))
		}
	}

	if p.Output != nil && outcome == outcomeDone {
		rec.Summary = strings.TrimSpace(p.Output.Summary)
		rec.Notify = strings.TrimSpace(p.Output.Notify)
		saveState(j, cfg, rec, p.Output.State)
		consumed, err := j.ConsumeInbox(inbox)
		switch {
		case err != nil:
			rec.Warnings = append(rec.Warnings, "could not clear inbox: "+err.Error())
		case !consumed:
			rec.Warnings = append(rec.Warnings, "inbox.md was edited during the run, so it was not cleared")
		default:
			rec.InboxConsumed = strings.TrimSpace(inbox) != ""
		}
	}
	if len(rec.PermissionDenials) > 0 {
		rec.Warnings = append(rec.Warnings, fmt.Sprintf("%d tool call(s) were denied: %s", len(rec.PermissionDenials), strings.Join(uniq(rec.PermissionDenials), ", ")))
	}
	return finish(cfg, j, rec, prev), nil
}

// preflight returns a reason the job can't run, or "".
func preflight(j *job.Job) string {
	if err := j.Validate(); err != nil {
		return "invalid job.yaml: " + err.Error()
	}
	if j.IsGlobal() {
		if err := os.MkdirAll(j.Workspace(), 0o755); err != nil {
			return "cannot create workspace: " + err.Error()
		}
	} else if st, err := os.Stat(j.Project); err != nil || !st.IsDir() {
		return fmt.Sprintf("project directory %s is missing (use 'agentcron relink %s <new-path>')", j.Project, j.ID)
	}
	task, _ := fsutil.ReadFileOr(j.PromptPath(), "")
	if strings.TrimSpace(task) == "" {
		return "prompt.md is empty"
	}
	return ""
}

func saveState(j *job.Job, cfg *config.Config, rec *Record, newState string) {
	if strings.TrimSpace(newState) == "" {
		rec.Warnings = append(rec.Warnings, "agent returned an empty state, so the previous state was kept")
		return
	}
	if !strings.HasSuffix(newState, "\n") {
		newState += "\n"
	}
	if err := fsutil.WriteFileAtomic(j.StatePath(), []byte(newState), 0o644); err != nil {
		rec.Warnings = append(rec.Warnings, "could not save state: "+err.Error())
		return
	}
	rec.StateUpdated = true
	if n := len(newState); n > cfg.StateMaxChars*3/2 {
		rec.Warnings = append(rec.Warnings, fmt.Sprintf("state is %d chars, over the %d limit", n, cfg.StateMaxChars))
	}
}

// finish notifies, writes the final record and index line, and prunes old runs.
func finish(cfg *config.Config, j *job.Job, rec *Record, prev *Record) *Record {
	now := time.Now()
	rec.FinishedAt = &now
	rec.DurationSec = now.Sub(rec.StartedAt).Round(100 * time.Millisecond).Seconds()
	if err := sendRunNotification(cfg, j, rec, prev); err != nil {
		rec.Warnings = append(rec.Warnings, "notification failed: "+err.Error())
	}
	if err := fsutil.WriteJSONAtomic(RecordPath(j, rec.RunID), rec); err != nil {
		fmt.Fprintf(os.Stderr, "agentcron: write run record: %v\n", err)
	}
	if err := fsutil.AppendJSONLine(j.IndexPath(), rec); err != nil {
		fmt.Fprintf(os.Stderr, "agentcron: append index: %v\n", err)
	}
	prune(j, cfg.Retention.Days, cfg.Retention.MaxRuns, rec.RunID)
	return rec
}

var statusTags = map[string]string{
	StatusFailed: "x", StatusTimeout: "hourglass", StatusAuthFailed: "key",
	StatusNeedsAttention: "warning", StatusBroken: "construction",
}

func sendRunNotification(cfg *config.Config, j *job.Job, rec *Record, prev *Record) error {
	byStatus := contains(cfg.Notify.On, rec.Status)
	// A broken job fails the same way every time; only notify on the first.
	if rec.Status == StatusBroken && prev != nil && prev.Status == StatusBroken {
		byStatus = false
	}
	if !byStatus && rec.Notify == "" {
		return nil
	}
	n := notify.Notification{Job: j.ID, RunID: rec.RunID, Status: rec.Status, Title: j.ID, Priority: 3, Tags: []string{"robot"}}
	var body []string
	if rec.Notify != "" {
		body = append(body, rec.Notify)
	}
	if byStatus {
		n.Title = fmt.Sprintf("%s: %s", j.ID, strings.ReplaceAll(rec.Status, "_", " "))
		n.Priority = 4
		n.Tags = []string{statusTags[rec.Status]}
		if detail := firstNonEmpty(rec.Error, rec.Summary); detail != "" && detail != rec.Notify {
			body = append(body, detail)
		}
	}
	if len(body) == 0 {
		body = append(body, "run "+rec.RunID)
	}
	n.Message = strings.Join(body, "\n\n")
	return notify.Send(cfg, n)
}

type outcome int

const (
	outcomeDone outcome = iota
	outcomeTimeout
	outcomeInterrupted
)

// spawn runs the agent in its own process group with the prompt on stdin.
// On timeout or cancellation the whole group gets SIGTERM, then SIGKILL.
func spawn(ctx context.Context, bin string, args []string, prompt string, j *job.Job, cfg *config.Config, runID string) (int, outcome, error) {
	stdout, err := os.Create(LogPath(j, runID))
	if err != nil {
		return -1, outcomeDone, err
	}
	defer stdout.Close()
	stderr, err := os.Create(ErrPath(j, runID))
	if err != nil {
		return -1, outcomeDone, err
	}
	defer stderr.Close()

	cmd := exec.Command(bin, args...)
	cmd.Dir = j.WorkDir()
	cmd.Env = childEnv(cfg, j, runID)
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return -1, outcomeDone, err
	}
	pgid := cmd.Process.Pid

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(j.TimeoutDuration())
	defer timer.Stop()
	res := outcomeDone
	var waitErr error
	select {
	case waitErr = <-done:
	case <-timer.C:
		res = outcomeTimeout
		waitErr = terminate(pgid, done)
	case <-ctx.Done():
		res = outcomeInterrupted
		waitErr = terminate(pgid, done)
	}
	// Reap anything the agent left running in its process group.
	syscall.Kill(-pgid, syscall.SIGKILL)

	code := 0
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code = exitErr.ExitCode()
	} else if waitErr != nil {
		code = -1
	}
	return code, res, nil
}

func terminate(pgid int, done <-chan error) error {
	syscall.Kill(-pgid, syscall.SIGTERM)
	select {
	case err := <-done:
		return err
	case <-time.After(killGrace):
		syscall.Kill(-pgid, syscall.SIGKILL)
		return <-done
	}
}

// sessionEnv are variables set by an interactive Claude Code session. They
// must not leak into a scheduled run started from inside one.
var sessionEnv = map[string]bool{
	"CLAUDECODE": true, "CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_SESSION_ID": true,
	"CLAUDE_CODE_CHILD_SESSION": true, "CLAUDE_CODE_SESSION_ATTENDED": true,
	"CLAUDE_CODE_MESSAGING_SOCKET": true, "CLAUDE_CODE_MESSAGING_TOKEN": true,
	"CLAUDE_CODE_EXECPATH": true, "CLAUDE_PID": true, "CLAUDE_EFFORT": true,
}

func childEnv(cfg *config.Config, j *job.Job, runID string) []string {
	env := map[string]string{}
	var order []string
	set := func(k, v string) {
		if _, ok := env[k]; !ok {
			order = append(order, k)
		}
		env[k] = v
	}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if !sessionEnv[k] {
			set(k, v)
		}
	}
	for k, v := range cfg.Env {
		set(k, v)
	}
	for k, v := range j.Env {
		set(k, v)
	}
	// Fail fast instead of hanging on interactive credential prompts.
	set("GIT_TERMINAL_PROMPT", "0")
	if _, ok := env["GIT_SSH_COMMAND"]; !ok {
		set("GIT_SSH_COMMAND", "ssh -o BatchMode=yes")
	}
	set("AGENT_CRON_HOME", config.Home())
	set("AGENT_CRON_JOB", j.ID)
	set("AGENT_CRON_RUN_ID", runID)
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+env[k])
	}
	return out
}

func newRunID(j *job.Job, t time.Time) string {
	base := t.Format("20060102-150405")
	id := base
	for i := 2; fsutil.Exists(RecordPath(j, id)); i++ {
		id = fmt.Sprintf("%s-%d", base, i)
	}
	return id
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func validAgentStatus(s string) bool { return contains(AgentStatuses, s) }

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func uniq(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range list {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
