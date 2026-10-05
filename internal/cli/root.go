// Package cli implements the agentcron command line.
package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/job"
)

// Version is set at build time with -ldflags "-X github.com/kasipavankumar/agentcron/internal/cli.Version=...".
var Version = "dev"

var jsonOut bool

// Main runs the CLI and returns the process exit code.
func Main() int {
	root := &cobra.Command{
		Use:   "agentcron",
		Short: "Schedule AI agent runs (Claude Code, Codex) that persist outside agent sessions",
		Long: `agentcron schedules recurring agent jobs. Each run starts a fresh headless agent
(claude -p or codex exec) with the job's prompt, its saved state from previous
runs, and any messages left in its inbox. The agent's answer becomes the next
state. A daemon fires jobs on their cron schedules; jobs live as plain files
under ` + "`" + config.Home() + "`" + `.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       buildVersion().Version,
	}
	root.SetVersionTemplate("agentcron {{.Version}}\n")
	root.PersistentFlags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	root.AddGroup(
		&cobra.Group{ID: "jobs", Title: "Manage jobs:"},
		&cobra.Group{ID: "inspect", Title: "Inspect jobs and runs:"},
		&cobra.Group{ID: "system", Title: "Daemon and setup:"},
	)
	for _, c := range []*cobra.Command{createCmd(), updateCmd(), noteCmd(), runCmd(), pauseCmd(), resumeCmd(), editCmd(), relinkCmd(), deleteCmd()} {
		c.GroupID = "jobs"
		root.AddCommand(c)
	}
	for _, c := range []*cobra.Command{dashCmd(), listCmd(), showCmd(), digestCmd(), logsCmd(), statusCmd()} {
		c.GroupID = "inspect"
		root.AddCommand(c)
	}
	for _, c := range []*cobra.Command{initCmd(), daemonCmd(), installCmd(), uninstallCmd(), notifyCmd(), skillCmd(), doctorCmd(), versionCmd()} {
		c.GroupID = "system"
		root.AddCommand(c)
	}

	if err := root.Execute(); err != nil {
		if code, ok := err.(exitCode); ok {
			return int(code)
		}
		if jsonOut {
			printJSON(map[string]string{"error": err.Error()})
		} else {
			fmt.Fprintln(os.Stderr, "agentcron:", err)
		}
		return 1
	}
	return 0
}

// exitCode lets a command exit non-zero after printing its own output.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func loadConfig() (*config.Config, error) {
	return config.Load()
}

func resolve(ref string) (*job.Job, error) {
	return job.Resolve(config.JobsDir(), ref, job.CurrentProject())
}

// insideJob returns the ID of the job whose run is invoking us, if any.
func insideJob() string { return os.Getenv("AGENT_CRON_JOB") }

// guard stops a scheduled run from changing other jobs (or creating new
// ones), so an unattended agent can't schedule more unattended agents.
// selfOK allows the action on the run's own job (e.g. pausing itself).
func guard(action string, j *job.Job, selfOK bool) error {
	self := insideJob()
	if self == "" {
		return nil
	}
	if selfOK && j != nil && j.ID == self {
		return nil
	}
	return fmt.Errorf("refusing to %s from inside scheduled run of %s (AGENT_CRON_JOB is set)", action, self)
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}
