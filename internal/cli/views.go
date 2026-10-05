package cli

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/daemon"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/lockfile"
	"github.com/kasipavankumar/agentcron/internal/runner"
	"github.com/kasipavankumar/agentcron/internal/sched"
)

// jobView is the JSON shape shared by list, show and status.
type jobView struct {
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
	LastRun      *runSummary `json:"last_run,omitempty"`
	PendingNotes int         `json:"pending_notes"`
	Attention    []string    `json:"attention"`
	Dir          string      `json:"dir"`

	// show only
	Health     *health           `json:"health,omitempty"`
	RecentRuns []runSummary      `json:"recent_runs,omitempty"`
	Current    *runner.Record    `json:"current_run,omitempty"`
	Prompt     *string           `json:"prompt,omitempty"`
	State      *string           `json:"state,omitempty"`
	Inbox      *string           `json:"inbox,omitempty"`
	Files      map[string]string `json:"files,omitempty"`
	Settings   *job.Job          `json:"settings,omitempty"`
}

type runSummary struct {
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

type health struct {
	Last10     string  `json:"last_10"` // oldest -> newest, ✓ healthy, ✗ not
	OKStreak   int     `json:"ok_streak"`
	TotalRuns  int     `json:"total_runs"`
	Cost7dUSD  float64 `json:"cost_7d_usd"`
	Runs7d     int     `json:"runs_7d"`
	Failures7d int     `json:"failures_7d"`
}

func summarize(r runner.Record) runSummary {
	return runSummary{
		RunID: r.RunID, StartedAt: r.StartedAt, DurationSec: r.DurationSec, Trigger: r.Trigger,
		Status: r.Status, Summary: r.Summary, Error: r.Error, Notify: r.Notify,
		CostUSD: r.CostUSD, Warnings: r.Warnings, Resume: r.ResumeCommand,
	}
}

// buildView summarises a job; recent > 0 adds show-level detail.
func buildView(j *job.Job, recent int) *jobView {
	v := &jobView{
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
		last := summarize(runs[len(runs)-1])
		v.LastRun = &last
		if !runner.IsHealthy(last.Status) {
			v.Attention = append(v.Attention, fmt.Sprintf("last run %s: %s", last.Status, firstOf(last.Error, last.Summary)))
		}
		for _, w := range last.Warnings {
			v.Attention = append(v.Attention, "last run warning: "+w)
		}
	}
	if recent <= 0 {
		return v
	}

	// show-level detail
	h := &health{TotalRuns: runner.CountRuns(j)}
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
		v.RecentRuns = append(v.RecentRuns, summarize(runs[i]))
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

func firstOf(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return strings.Join(strings.Fields(s), " ")
		}
	}
	return "(no details)"
}

func fmtTime(t time.Time) string {
	t = t.Local()
	now := time.Now()
	d := t.Sub(now)
	rel := ""
	switch {
	case d > -time.Minute && d < time.Minute:
		rel = "now"
	case d > 0:
		rel = "in " + roundDur(d)
	default:
		rel = roundDur(-d) + " ago"
	}
	layout := "Mon 15:04"
	if d > 6*24*time.Hour || d < -6*24*time.Hour {
		layout = "2006-01-02 15:04"
	}
	return fmt.Sprintf("%s (%s)", t.Format(layout), rel)
}

func roundDur(d time.Duration) string {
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

func printViewHeader(v *jobView) {
	where := v.Project
	if where == "" {
		where = "(global)"
	}
	fmt.Printf("  project:     %s\n", where)
	sch := v.Schedule
	if v.TZ != "" {
		sch += " (" + v.TZ + ")"
	}
	fmt.Printf("  schedule:    %s\n", sch)
	runnerDesc := v.Runner
	if v.Model != "" {
		runnerDesc += " / " + v.Model
	}
	fmt.Printf("  runner:      %s, permissions: %s\n", runnerDesc, v.Permissions)
	switch {
	case !v.Enabled:
		fmt.Printf("  next run:    paused\n")
	case v.NextRun != nil:
		fmt.Printf("  next run:    %s\n", fmtTime(*v.NextRun))
	}
	fmt.Printf("  dir:         %s\n", v.Dir)
}

// scopeJobs filters jobs: --all, --project <dir>, or by default the current
// directory's project plus global jobs.
func scopeJobs(all bool, projectFlag string) ([]*job.Job, []job.LoadError, error) {
	jobs, errs := job.LoadAll(config.JobsDir())
	if all {
		return jobs, errs, nil
	}
	proj := ""
	if projectFlag != "" {
		p, err := job.DetectProject(projectFlag)
		if err != nil {
			return nil, nil, err
		}
		proj = p
	} else {
		proj = job.CurrentProject()
	}
	var out []*job.Job
	for _, j := range jobs {
		if j.Project == proj || (projectFlag == "" && j.IsGlobal()) {
			out = append(out, j)
		}
	}
	return out, errs, nil
}

func listCmd() *cobra.Command {
	var all bool
	var project string
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List jobs (current project + global; --all for every project)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			jobs, errs, err := scopeJobs(all, project)
			if err != nil {
				return err
			}
			views := make([]*jobView, 0, len(jobs))
			for _, j := range jobs {
				views = append(views, buildView(j, 0))
			}
			if jsonOut {
				printJSON(map[string]any{"jobs": views, "load_errors": loadErrStrings(errs)})
				return nil
			}
			if len(views) == 0 {
				if all {
					fmt.Println("No jobs yet. Create one with 'agentcron create'.")
				} else {
					fmt.Println("No jobs for this project. Use --all to see every project's jobs.")
				}
			} else {
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "JOB\tSCHEDULE\tRUNNER\tLAST RUN\tNEXT RUN")
				for _, v := range views {
					last := "-"
					if v.LastRun != nil {
						last = fmt.Sprintf("%s %s", statusMark(v.LastRun.Status), fmtTime(v.LastRun.StartedAt))
					}
					if v.Running {
						last = "▶ running"
					}
					next := "-"
					if !v.Enabled {
						next = "paused"
					} else if v.NextRun != nil {
						next = fmtTime(*v.NextRun)
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", v.ID, v.Schedule, v.Runner, last, next)
				}
				tw.Flush()
			}
			for _, e := range errs {
				fmt.Fprintf(os.Stderr, "warning: cannot load %s: %v\n", e.Dir, e.Err)
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&all, "all", "a", false, "show jobs from every project")
	c.Flags().StringVar(&project, "project", "", "show only this project's jobs")
	return c
}

func loadErrStrings(errs []job.LoadError) []string {
	out := []string{}
	for _, e := range errs {
		out = append(out, fmt.Sprintf("%s: %v", e.Dir, e.Err))
	}
	return out
}

func statusMark(s string) string {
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

func showCmd() *cobra.Command {
	var runs int
	c := &cobra.Command{
		Use:   "show <job>",
		Short: "Show a job: health, recent runs, current state, inbox and prompt",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if runs < 1 {
				runs = 1
			}
			v := buildView(j, runs)
			if jsonOut {
				printJSON(v)
				return nil
			}
			fmt.Println(j.ID)
			if v.Description != "" {
				fmt.Println("  " + v.Description)
			}
			printViewHeader(v)
			h := v.Health
			fmt.Printf("  health:      %s  %s ok in a row, %d runs / $%.2f / %d failed in 7d\n",
				orDash(h.Last10), fmt.Sprint(h.OKStreak), h.Runs7d, h.Cost7dUSD, h.Failures7d)
			if v.Current != nil {
				fmt.Printf("  running:     run %s started %s\n", v.Current.RunID, fmtTime(v.Current.StartedAt))
			}
			if len(v.Attention) > 0 {
				fmt.Println("\nNeeds attention:")
				for _, a := range v.Attention {
					fmt.Println("  ! " + a)
				}
			}
			if len(v.RecentRuns) > 0 {
				fmt.Println("\nRecent runs:")
				for _, r := range v.RecentRuns {
					cost := ""
					if r.CostUSD > 0 {
						cost = fmt.Sprintf(" $%.2f", r.CostUSD)
					}
					fmt.Printf("  %s %s  %-15s %s%s\n", statusMark(r.Status), r.StartedAt.Local().Format("2006-01-02 15:04"), r.Status, firstOf(r.Summary, r.Error), cost)
				}
				if r := v.RecentRuns[0]; r.Resume != "" {
					fmt.Printf("  resume last: %s\n", r.Resume)
				}
			}
			if strings.TrimSpace(*v.Inbox) != "" {
				fmt.Printf("\nInbox (for the next run):\n%s\n", indent(*v.Inbox, "  "))
			}
			fmt.Printf("\nState:\n%s\n", indent(orDash(strings.TrimSpace(*v.State)), "  "))
			fmt.Printf("\nPrompt:\n%s\n", indent(strings.TrimSpace(*v.Prompt), "  "))
			return nil
		},
	}
	c.Flags().IntVarP(&runs, "runs", "n", 5, "number of recent runs to include")
	return c
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

type digestEntry struct {
	Job       string       `json:"job"`
	Runs      []runSummary `json:"runs"`
	Attention []string     `json:"attention"`
}

func digestCmd() *cobra.Command {
	var since time.Duration
	var project string
	c := &cobra.Command{
		Use:   "digest",
		Short: "Summarise recent runs across all jobs (problems first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			jobs, errs, err := scopeJobs(project == "", project)
			if err != nil {
				return err
			}
			cutoff := time.Now().Add(-since)
			var entries []digestEntry
			for _, j := range jobs {
				v := buildView(j, 0)
				all, _ := runner.ReadIndex(j, 0)
				e := digestEntry{Job: j.ID, Attention: v.Attention}
				for i := len(all) - 1; i >= 0; i-- {
					if all[i].StartedAt.Before(cutoff) {
						break
					}
					e.Runs = append(e.Runs, summarize(all[i]))
				}
				if len(e.Runs) > 0 || len(e.Attention) > 0 {
					entries = append(entries, e)
				}
			}
			sort.SliceStable(entries, func(a, b int) bool {
				return len(entries[a].Attention) > 0 && len(entries[b].Attention) == 0
			})
			if jsonOut {
				printJSON(map[string]any{"since": cutoff, "jobs": entries, "load_errors": loadErrStrings(errs)})
				return nil
			}
			if len(entries) == 0 {
				fmt.Printf("No runs in the last %s.\n", roundDur(since))
				return nil
			}
			for _, e := range entries {
				fmt.Printf("%s (%s)\n", e.Job, plural(len(e.Runs), "run"))
				for _, a := range e.Attention {
					fmt.Println("  ! " + a)
				}
				for _, r := range e.Runs {
					fmt.Printf("  %s %s  %s\n", statusMark(r.Status), r.StartedAt.Local().Format("Mon 15:04"), firstOf(r.Summary, r.Error))
					if r.Notify != "" {
						fmt.Printf("      notified: %s\n", r.Notify)
					}
				}
			}
			return nil
		},
	}
	c.Flags().DurationVar(&since, "since", 24*time.Hour, "how far back to look")
	c.Flags().StringVar(&project, "project", "", "only this project's jobs (default: all jobs)")
	return c
}

func daemonAlive() bool {
	_, alive := daemon.ReadInfo()
	return alive
}

func statusCmd() *cobra.Command {
	var brief bool
	var project string
	c := &cobra.Command{
		Use:   "status",
		Short: "Daemon status and jobs that need attention",
		Long: `Show whether the daemon is running and which jobs need attention.
With --brief, print a single line only when something needs attention (and
nothing otherwise), which suits a SessionStart hook.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			jobs, errs, err := scopeJobs(project == "", project)
			if err != nil {
				return err
			}
			info, alive := daemon.ReadInfo()
			var attention []*jobView
			enabled, running := 0, 0
			for _, j := range jobs {
				v := buildView(j, 0)
				if v.Enabled {
					enabled++
				}
				if v.Running {
					running++
				}
				if len(v.Attention) > 0 {
					attention = append(attention, v)
				}
			}
			if jsonOut {
				printJSON(map[string]any{
					"daemon_running": alive, "daemon": info, "jobs": len(jobs), "enabled": enabled,
					"running": running, "attention": attention, "load_errors": loadErrStrings(errs),
				})
				return nil
			}
			if brief {
				var parts []string
				if !alive && enabled > 0 {
					parts = append(parts, "daemon not running")
				}
				for _, v := range attention {
					parts = append(parts, fmt.Sprintf("%s: %s", v.ID, v.Attention[0]))
				}
				if len(errs) > 0 {
					parts = append(parts, plural(len(errs), "unreadable job"))
				}
				if len(parts) > 0 {
					fmt.Println("⚠ agentcron: " + strings.Join(parts, "; "))
				}
				return nil
			}
			switch {
			case alive:
				fmt.Printf("Daemon: running (pid %d, since %s)\n", info.PID, fmtTime(info.StartedAt))
			case info != nil:
				fmt.Println("Daemon: not running (start it with 'agentcron install' or 'agentcron daemon')")
			default:
				fmt.Println("Daemon: never started (see 'agentcron install')")
			}
			fmt.Printf("Jobs: %d (%d enabled, %d running)\n", len(jobs), enabled, running)
			if len(attention) == 0 && len(errs) == 0 {
				fmt.Println("Nothing needs attention.")
				return nil
			}
			fmt.Println("\nNeeds attention:")
			for _, v := range attention {
				for _, a := range v.Attention {
					fmt.Printf("  %s: %s\n", v.ID, a)
				}
			}
			for _, e := range errs {
				fmt.Printf("  %s: cannot load: %v\n", e.Dir, e.Err)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&brief, "brief", false, "one line, only if something needs attention")
	c.Flags().StringVar(&project, "project", "", "only this project's jobs (default: all jobs)")
	return c
}
