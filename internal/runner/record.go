package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
)

// Run statuses. The first four come from the agent's answer; the rest are
// assigned by the runner.
const (
	StatusOK             = "ok"
	StatusNothingToDo    = "nothing_to_do"
	StatusNeedsAttention = "needs_attention"
	StatusFailed         = "failed"
	StatusTimeout        = "timeout"
	StatusAuthFailed     = "auth_failed"
	StatusBroken         = "broken" // project directory missing or job invalid
	StatusRunning        = "running"
)

// AgentStatuses are the values the agent may return.
var AgentStatuses = []string{StatusOK, StatusNothingToDo, StatusNeedsAttention, StatusFailed}

// IsHealthy reports whether a status needs no attention.
func IsHealthy(status string) bool {
	return status == StatusOK || status == StatusNothingToDo || status == StatusRunning
}

// Record describes one run. It is written to runs/<id>.json (at start with
// status "running", then on completion) and appended to runs/index.jsonl.
type Record struct {
	RunID        string     `json:"run_id"`
	Job          string     `json:"job"`
	RunNumber    int        `json:"run_number"`
	Trigger      string     `json:"trigger"`
	ScheduledFor *time.Time `json:"scheduled_for,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	DurationSec  float64    `json:"duration_sec,omitempty"`
	Runner       string     `json:"runner"`
	Model        string     `json:"model,omitempty"`
	PID          int        `json:"pid,omitempty"`

	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
	Notify  string `json:"notify,omitempty"`
	Error   string `json:"error,omitempty"`

	ExitCode          int      `json:"exit_code"`
	SessionID         string   `json:"session_id,omitempty"`
	CostUSD           float64  `json:"cost_usd,omitempty"`
	InputTokens       int      `json:"input_tokens,omitempty"`
	OutputTokens      int      `json:"output_tokens,omitempty"`
	PermissionDenials []string `json:"permission_denials,omitempty"`
	StateUpdated      bool     `json:"state_updated"`
	InboxConsumed     bool     `json:"inbox_consumed,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`

	WorkDir       string `json:"workdir,omitempty"`
	ResumeCommand string `json:"resume_command,omitempty"`
}

// Run file paths, relative to the job's runs/ directory.
func LogPath(j *job.Job, id string) string    { return filepath.Join(j.RunsDir(), id+".log") }
func ErrPath(j *job.Job, id string) string    { return filepath.Join(j.RunsDir(), id+".err") }
func PromptPath(j *job.Job, id string) string { return filepath.Join(j.RunsDir(), id+".prompt.md") }
func RecordPath(j *job.Job, id string) string { return filepath.Join(j.RunsDir(), id+".json") }
func lastMsgPath(j *job.Job, id string) string {
	return filepath.Join(j.RunsDir(), id+".last.json")
}

// ReadIndex returns the last n records from runs/index.jsonl (all if n <= 0),
// oldest first.
func ReadIndex(j *job.Job, n int) ([]Record, error) {
	lines, err := fsutil.TailLines(j.IndexPath(), n)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	recs := make([]Record, 0, len(lines))
	for _, l := range lines {
		var r Record
		if json.Unmarshal([]byte(l), &r) == nil {
			recs = append(recs, r)
		}
	}
	return recs, nil
}

// CountRuns returns the number of completed runs in the index.
func CountRuns(j *job.Job) int {
	lines, err := fsutil.TailLines(j.IndexPath(), 0)
	if err != nil {
		return 0
	}
	return len(lines)
}

// ReadRecord loads runs/<id>.json.
func ReadRecord(j *job.Job, id string) (*Record, error) {
	data, err := os.ReadFile(RecordPath(j, id))
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// RunIDs lists run IDs that have a record file, oldest first.
func RunIDs(j *job.Job) []string {
	paths, _ := filepath.Glob(filepath.Join(j.RunsDir(), "*.json"))
	var ids []string
	for _, p := range paths {
		base := filepath.Base(p)
		if strings.HasSuffix(base, ".last.json") {
			continue
		}
		ids = append(ids, strings.TrimSuffix(base, ".json"))
	}
	sort.Strings(ids)
	return ids
}

// Current returns the in-progress run record, if the job is running.
func Current(j *job.Job) *Record {
	ids := RunIDs(j)
	if len(ids) == 0 {
		return nil
	}
	r, err := ReadRecord(j, ids[len(ids)-1])
	if err != nil || r.Status != StatusRunning {
		return nil
	}
	return r
}

// prune deletes run files beyond the retention limits. index.jsonl is kept.
func prune(j *job.Job, days, maxRuns int, keep string) {
	ids := RunIDs(j)
	cutoff := time.Now().AddDate(0, 0, -days)
	for i, id := range ids {
		if id == keep {
			continue
		}
		tooMany := maxRuns > 0 && len(ids)-i > maxRuns
		tooOld := false
		if days > 0 {
			if st, err := os.Stat(RecordPath(j, id)); err == nil && st.ModTime().Before(cutoff) {
				tooOld = true
			}
		}
		if !tooMany && !tooOld {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(j.RunsDir(), id+".*"))
		for _, m := range matches {
			os.Remove(m)
		}
	}
}
