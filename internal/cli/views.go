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
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/runner"
	"github.com/kasipavankumar/agentcron/internal/view"
)

func printViewHeader(v *view.JobView) {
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
		fmt.Printf("  next run:    %s\n", view.FmtTime(*v.NextRun))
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
			views := make([]*view.JobView, 0, len(jobs))
			for _, j := range jobs {
				views = append(views, view.Build(j, 0))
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
						last = fmt.Sprintf("%s %s", view.StatusMark(v.LastRun.Status), view.FmtTime(v.LastRun.StartedAt))
					}
					if v.Running {
						last = "▶ running"
					}
					next := "-"
					if !v.Enabled {
						next = "paused"
					} else if v.NextRun != nil {
						next = view.FmtTime(*v.NextRun)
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

func showCmd() *cobra.Command {
	var runs int
	c := &cobra.Command{
		Use:   "show <job>",
		Short: "Show a job: view.Health, recent runs, current state, inbox and prompt",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if runs < 1 {
				runs = 1
			}
			v := view.Build(j, runs)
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
			fmt.Printf("  view.Health:      %s  %s ok in a row, %d runs / $%.2f / %d failed in 7d\n",
				orDash(h.Last10), fmt.Sprint(h.OKStreak), h.Runs7d, h.Cost7dUSD, h.Failures7d)
			if v.Current != nil {
				fmt.Printf("  running:     run %s started %s\n", v.Current.RunID, view.FmtTime(v.Current.StartedAt))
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
					fmt.Printf("  %s %s  %-15s %s%s\n", view.StatusMark(r.Status), r.StartedAt.Local().Format("2006-01-02 15:04"), r.Status, view.FirstOf(r.Summary, r.Error), cost)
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
	Job       string            `json:"job"`
	Runs      []view.RunSummary `json:"runs"`
	Attention []string          `json:"attention"`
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
				v := view.Build(j, 0)
				all, _ := runner.ReadIndex(j, 0)
				e := digestEntry{Job: j.ID, Attention: v.Attention}
				for i := len(all) - 1; i >= 0; i-- {
					if all[i].StartedAt.Before(cutoff) {
						break
					}
					e.Runs = append(e.Runs, view.Summarize(all[i]))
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
				fmt.Printf("No runs in the last %s.\n", view.RoundDur(since))
				return nil
			}
			for _, e := range entries {
				fmt.Printf("%s (%s)\n", e.Job, plural(len(e.Runs), "run"))
				for _, a := range e.Attention {
					fmt.Println("  ! " + a)
				}
				for _, r := range e.Runs {
					fmt.Printf("  %s %s  %s\n", view.StatusMark(r.Status), r.StartedAt.Local().Format("Mon 15:04"), view.FirstOf(r.Summary, r.Error))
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
			var attention []*view.JobView
			enabled, running := 0, 0
			for _, j := range jobs {
				v := view.Build(j, 0)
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
				fmt.Printf("Daemon: running (pid %d, since %s)\n", info.PID, view.FmtTime(info.StartedAt))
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
