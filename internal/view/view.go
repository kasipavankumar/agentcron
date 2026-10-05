// Package view summarises jobs and runs for display. The CLI's list, show,
// status and digest commands and the TUI dashboard all build on it, and its
// JSON shapes are what `--json` prints.
package view

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/lockfile"
	"github.com/kasipavankumar/agentcron/internal/runner"
	"github.com/kasipavankumar/agentcron/internal/sched"
)

// JobView is the JSON shape shared by list, show, status and the dashboard.
type JobView struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Description  string      `json:"description,omitempty"`
	Project      string      `json:"project,omitempty"`
	Schedule     string      `json:"schedule"`
	TZ           string      `json:"tz,omitempty"`
	Runner       string      `json:"runner"`
	Model        string      `json:"model,omitempty"`
	Permissions  string      `json:"permissions"`
	Enabled      bool        `json:"enabled"`
	Running      bool        `json:"running"`
	NextRun      *time.Time  `json:"next_run,omitempty"`
	LastRun      *RunSummary `json:"last_run,omitempty"`
	PendingNotes int         `json:"pending_notes"`
	Attention    []string    `json:"attention"`
	Dir          string      `json:"dir"`

	// show only
	Health     *Health           `json:"health,omitempty"`
	RecentRuns []RunSummary      `json:"recent_runs,omitempty"`
	Current    *runner.Record    `json:"current_run,omitempty"`
	Prompt     *string           `json:"prompt,omitempty"`
	State      *string           `json:"state,omitempty"`
	Inbox      *string           `json:"inbox,omitempty"`
	Files      map[string]string `json:"files,omitempty"`
	Settings   *job.Job          `json:"settings,omitempty"`
}

type RunSummary struct {
	RunID       string    `json:"run_id"`
	StartedAt   time.Time `json:"started_at"`
	DurationSec float64   `json:"duration_sec"`
	Trigger     string    `json:"trigger"`
	Status      string    `json:"status"`
	Summary     string    `json:"summary,omitempty"`
	Error       string    `json:"error,omitempty"`
	Notify      string    `json:"notify,omitempty"`
	CostUSD     float64   `json:"cost_usd,omitempty"`
	Warnings    []string  `json:"warnings,omitempty"`
	Resume      string    `json:"resume_command,omitempty"`
}

type Health struct {
	Last10     string  `json:"last_10"` // oldest -> newest, ✓ healthy, ✗ not
	OKStreak   int     `json:"ok_streak"`
	TotalRuns  int     `json:"total_runs"`
	Cost7dUSD  float64 `json:"cost_7d_usd"`
	Runs7d     int     `json:"runs_7d"`
	Failures7d int     `json:"failures_7d"`
}

func Summarize(r runner.Record) RunSummary {
	return RunSummary{
		RunID: r.RunID, StartedAt: r.StartedAt, DurationSec: r.DurationSec, Trigger: r.Trigger,
		Status: r.Status, Summary: r.Summary, Error: r.Error, Notify: r.Notify,
		CostUSD: r.CostUSD, Warnings: r.Warnings, Resume: r.ResumeCommand,
	}
}

// Build summarises a job; recent > 0 adds show-level detail (health,
// recent runs, state, inbox, prompt).
func Build(j *job.Job, recent int) *JobView {
	v := &JobView{
		ID: j.ID, Name: j.Name, Description: j.Description, Project: j.Project,
		Schedule: j.Schedule, TZ: j.TZ, Runner: j.Runner, Model: j.Model, Permissions: j.Permissions,
		Enabled: j.Enabled, Running: lockfile.IsLocked(j.LockPath()), Dir: j.Dir, Attention: []string{},
	}
	if err := j.Validate(); err != nil {
		v.Attention = append(v.Attention, "invalid job.yaml: "+err.Error())
	} else if j.Enabled {
		if s, err := j.ParsedSchedule(); err == nil {
			st, _ := sched.LoadState(j.SchedPath())
			now := time.Now()
			if d := sched.Decide(s, j.Anchor(st.LastScheduled), now, j.Catchup); d.Fire {
				v.NextRun = &now // due; the daemon fires it within a second
			} else if next := s.Next(now); !next.IsZero() {
				v.NextRun = &next
			}
		}
	}
	if !j.IsGlobal() {
		if st, err := os.Stat(j.Project); err != nil || !st.IsDir() {
			v.Attention = append(v.Attention, "project directory missing: "+j.Project)
		}
	}
	inbox, _ := fsutil.ReadFileOr(j.InboxPath(), "")
	for _, l := range strings.Split(inbox, "\n") {
		if strings.HasPrefix(l, "- [") {
			v.PendingNotes++
		}
	}

	n := recent
	if n < 10 {
		n = 10
	}
	runs, _ := runner.ReadIndex(j, n)
	if len(runs) > 0 {
		last := Summarize(runs[len(runs)-1])
		v.LastRun = &last
		if !runner.IsHealthy(last.Status) {
			v.Attention = append(v.Attention, fmt.Sprintf("last run %s: %s", last.Status, FirstOf(last.Error, last.Summary)))
		}
		for _, w := range last.Warnings {
			v.Attention = append(v.Attention, "last run warning: "+w)
		}
	}
	if recent <= 0 {
		return v
	}

	// show-level detail
	h := &Health{TotalRuns: runner.CountRuns(j)}
	for _, r := range runs {
		if runner.IsHealthy(r.Status) {
			h.Last10 += "✓"
		} else {
			h.Last10 += "✗"
		}
	}
	if len([]rune(h.Last10)) > 10 {
		h.Last10 = string([]rune(h.Last10)[len([]rune(h.Last10))-10:])
	}
	for i := len(runs) - 1; i >= 0 && runner.IsHealthy(runs[i].Status); i-- {
		h.OKStreak++
	}
	week := time.Now().AddDate(0, 0, -7)
	all, _ := runner.ReadIndex(j, 0)
	for _, r := range all {
		if r.StartedAt.After(week) {
			h.Runs7d++
			h.Cost7dUSD += r.CostUSD
			if !runner.IsHealthy(r.Status) {
				h.Failures7d++
			}
		}
	}
	h.Cost7dUSD = float64(int(h.Cost7dUSD*100+0.5)) / 100
	v.Health = h
	start := len(runs) - recent
	if start < 0 {
		start = 0
	}
	for i := len(runs) - 1; i >= start; i-- {
		v.RecentRuns = append(v.RecentRuns, Summarize(runs[i]))
	}
	if v.Running {
		v.Current = runner.Current(j)
	}
	prompt, _ := fsutil.ReadFileOr(j.PromptPath(), "")
	state, _ := fsutil.ReadFileOr(j.StatePath(), "")
	v.Prompt, v.State, v.Inbox = &prompt, &state, &inbox
	v.Files = map[string]string{
		"job": j.DefPath(), "prompt": j.PromptPath(), "state": j.StatePath(),
		"inbox": j.InboxPath(), "runs": j.RunsDir(), "workdir": j.WorkDir(),
	}
	v.Settings = j
	return v
}

func FirstOf(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return strings.Join(strings.Fields(s), " ")
		}
	}
	return "(no details)"
}

func FmtTime(t time.Time) string {
	t = t.Local()
	now := time.Now()
	d := t.Sub(now)
	rel := ""
	switch {
	case d > -time.Minute && d < time.Minute:
		rel = "now"
	case d > 0:
		rel = "in " + RoundDur(d)
	default:
		rel = RoundDur(-d) + " ago"
	}
	layout := "Mon 15:04"
	if d > 6*24*time.Hour || d < -6*24*time.Hour {
		layout = "2006-01-02 15:04"
	}
	return fmt.Sprintf("%s (%s)", t.Format(layout), rel)
}

func RoundDur(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()+0.5))
	case d < 48*time.Hour:
		h := int(d.Hours())
		m := int(d.Minutes()) - h*60
		if m == 0 || h >= 10 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func StatusMark(s string) string {
	switch s {
	case runner.StatusOK:
		return "✓"
	case runner.StatusNothingToDo:
		return "·"
	case runner.StatusRunning:
		return "▶"
	case runner.StatusNeedsAttention:
		return "!"
	default:
		return "✗"
	}
}

// RenderTranscript condenses Claude stream-json or Codex --json events into
// readable lines.
func RenderTranscript(lines []string) []string {
	var out []string
	add := func(prefix, s string, max int) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if max > 0 && len(s) > max {
			s = s[:max] + "…"
		}
		out = append(out, prefix+strings.ReplaceAll(s, "\n", "\n"+strings.Repeat(" ", len([]rune(prefix)))))
	}
	for _, l := range lines {
		var ev map[string]json.RawMessage
		if json.Unmarshal([]byte(l), &ev) != nil {
			continue
		}
		switch jsonStr(ev["type"]) {
		// Claude
		case "assistant", "user":
			var m struct {
				Message struct {
					Content []struct {
						Type    string          `json:"type"`
						Text    string          `json:"text"`
						Name    string          `json:"name"`
						Input   json.RawMessage `json:"input"`
						Content json.RawMessage `json:"content"`
						IsError bool            `json:"is_error"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(l), &m) != nil {
				continue
			}
			for _, c := range m.Message.Content {
				switch c.Type {
				case "text":
					add("agent: ", c.Text, 0)
				case "tool_use":
					add("→ "+c.Name+" ", string(c.Input), 300)
				case "tool_result":
					res := jsonStr(c.Content)
					if res == "" {
						res = string(c.Content)
					}
					p := "← "
					if c.IsError {
						p = "← error: "
					}
					add(p, res, 300)
				}
			}
		case "result":
			add("result: ", jsonStr(ev["subtype"])+" "+string(ev["structured_output"]), 600)
		// Codex
		case "item.completed":
			var m struct {
				Item struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Command  string `json:"command"`
					Output   string `json:"aggregated_output"`
					ExitCode *int   `json:"exit_code"`
				} `json:"item"`
			}
			if json.Unmarshal([]byte(l), &m) != nil {
				continue
			}
			switch m.Item.Type {
			case "agent_message":
				add("agent: ", m.Item.Text, 0)
			case "reasoning":
				add("thinking: ", m.Item.Text, 300)
			case "command_execution":
				add("→ $ ", m.Item.Command, 300)
				add("← ", m.Item.Output, 300)
			default:
				add("· "+m.Item.Type+" ", m.Item.Text, 200)
			}
		case "error", "turn.failed":
			add("error: ", l, 500)
		}
	}
	return out
}

func jsonStr(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}
