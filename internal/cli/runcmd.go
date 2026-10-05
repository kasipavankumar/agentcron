package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/daemon"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/lockfile"
	"github.com/kasipavankumar/agentcron/internal/runner"
)

func runCmd() *cobra.Command {
	var detach bool
	var trigger, scheduledFor string
	c := &cobra.Command{
		Use:   "run <job>",
		Short: "Run a job now (in the foreground, or --detach)",
		Long: `Run a job now, outside its schedule. In the foreground this blocks until the
agent finishes (up to the job's timeout). From an agent session prefer
--detach, then check on it with 'agentcron show <job>'.

Exit status: 0 for ok / nothing_to_do / needs_attention, 1 otherwise,
75 if the job is already running.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			// The daemon never runs with AGENT_CRON_JOB set, so this only
			// stops scheduled runs from starting jobs, whatever --trigger says.
			if err := guard("start runs", j, false); err != nil {
				return err
			}
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if detach {
				if lockfile.IsLocked(j.LockPath()) {
					return fmt.Errorf("%s is already running", j.ID)
				}
				exe, err := os.Executable()
				if err != nil {
					return err
				}
				child := exec.Command(exe, "run", j.ID, "--trigger", "manual")
				child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
				if err := os.MkdirAll(config.Home(), 0o755); err != nil {
					return err
				}
				logf, err := os.OpenFile(runnerLogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
				if err != nil {
					return err
				}
				defer logf.Close()
				child.Stdout, child.Stderr = logf, logf
				if err := child.Start(); err != nil {
					return err
				}
				pid := child.Process.Pid
				child.Process.Release()
				if jsonOut {
					printJSON(map[string]any{"job": j.ID, "started": true, "pid": pid})
					return nil
				}
				fmt.Printf("Started %s in the background (pid %d).\nCheck on it with: agentcron show %s\n", j.ID, pid, j.ID)
				return nil
			}

			opts := runner.Options{Trigger: trigger}
			if scheduledFor != "" {
				t, err := time.Parse(time.RFC3339, scheduledFor)
				if err != nil {
					return fmt.Errorf("--scheduled-for: %w", err)
				}
				opts.ScheduledFor = &t
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			if !jsonOut && trigger != "schedule" {
				fmt.Fprintf(os.Stderr, "Running %s with %s (timeout %s)...\n", j.ID, j.Runner, j.TimeoutDuration())
			}
			rec, err := runner.Execute(ctx, j, cfg, opts)
			if errors.Is(err, runner.ErrAlreadyRunning) {
				fmt.Fprintf(os.Stderr, "agentcron: %s is already running\n", j.ID)
				return exitCode(75)
			}
			if err != nil {
				return err
			}
			if jsonOut {
				printJSON(rec)
			} else {
				printRecord(rec)
			}
			if rec.Status == runner.StatusOK || rec.Status == runner.StatusNothingToDo || rec.Status == runner.StatusNeedsAttention {
				return nil
			}
			return exitCode(1)
		},
	}
	c.Flags().BoolVar(&detach, "detach", false, "start the run in the background and return immediately")
	c.Flags().StringVar(&trigger, "trigger", "manual", "recorded trigger (used by the daemon)")
	c.Flags().StringVar(&scheduledFor, "scheduled-for", "", "scheduled fire time, RFC 3339 (used by the daemon)")
	c.Flags().MarkHidden("trigger")
	c.Flags().MarkHidden("scheduled-for")
	return c
}

func runnerLogPath() string { return filepath.Join(config.Home(), "runner.log") }

func printRecord(r *runner.Record) {
	fmt.Printf("%s %s  run %s (%.0fs", statusMark(r.Status), r.Status, r.RunID, r.DurationSec)
	if r.CostUSD > 0 {
		fmt.Printf(", $%.2f", r.CostUSD)
	}
	fmt.Println(")")
	if r.Summary != "" {
		fmt.Println("  summary: " + r.Summary)
	}
	if r.Error != "" {
		fmt.Println("  error:   " + strings.ReplaceAll(r.Error, "\n", "\n           "))
	}
	if r.Notify != "" {
		fmt.Println("  notify:  " + r.Notify)
	}
	for _, w := range r.Warnings {
		fmt.Println("  warning: " + w)
	}
	if r.ResumeCommand != "" {
		fmt.Println("  resume:  " + r.ResumeCommand)
	}
}

func logsCmd() *cobra.Command {
	var runID string
	var tail int
	var raw, stderr, prompt bool
	c := &cobra.Command{
		Use:   "logs <job>",
		Short: "Show a run's transcript (default: the latest run)",
		Long: `Show what an agent did during a run. By default the transcript is condensed
to the agent's messages, tool calls and results; --raw prints the agent CLI's
JSON event stream, --stderr its stderr, and --prompt the exact prompt it got.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			ids := runner.RunIDs(j)
			if len(ids) == 0 {
				return fmt.Errorf("%s has no runs with logs yet", j.ID)
			}
			if runID == "" || runID == "last" {
				runID = ids[len(ids)-1]
			}
			rec, err := runner.ReadRecord(j, runID)
			if err != nil {
				return fmt.Errorf("no run %s for %s (runs with logs: %s)", runID, j.ID, strings.Join(lastN(ids, 5), ", "))
			}
			var lines []string
			switch {
			case prompt:
				lines, err = fsutil.TailLines(runner.PromptPath(j, runID), 0)
			case stderr:
				lines, err = fsutil.TailLines(runner.ErrPath(j, runID), tail)
			case raw:
				lines, err = fsutil.TailLines(runner.LogPath(j, runID), tail)
			default:
				var all []string
				all, err = fsutil.TailLines(runner.LogPath(j, runID), 0)
				lines = lastN(renderTranscript(all), tail)
			}
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if jsonOut {
				printJSON(map[string]any{"record": rec, "lines": lines})
				return nil
			}
			printRecord(rec)
			fmt.Println()
			for _, l := range lines {
				fmt.Println(l)
			}
			return nil
		},
	}
	c.Flags().StringVar(&runID, "run", "last", "run ID")
	c.Flags().IntVarP(&tail, "tail", "n", 60, "show only the last N lines (0 for all)")
	c.Flags().BoolVar(&raw, "raw", false, "print the raw JSON event stream")
	c.Flags().BoolVar(&stderr, "stderr", false, "print the agent's stderr")
	c.Flags().BoolVar(&prompt, "prompt", false, "print the prompt the agent was given")
	return c
}

func lastN(s []string, n int) []string {
	if n > 0 && len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// renderTranscript condenses Claude stream-json or Codex --json events into
// readable lines.
func renderTranscript(lines []string) []string {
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

func daemonCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "daemon",
		Short: "Run the scheduler in the foreground (what the service runs)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := guard("start a daemon", nil, false); err != nil {
				return err
			}
			if err := config.EnsureHome(); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return daemon.Run(ctx, buildVersion().Version)
		},
	}
}
