package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/lockfile"
	"github.com/kasipavankumar/agentcron/internal/view"
)

// jobFlags are shared by create and update.
type jobFlags struct {
	schedule, prompt, promptFile, runner, model, permissions string
	timeout, tz, catchup, mcp, description                   string
	budget                                                   float64
	allow, env, extraArgs                                    []string
}

func (f *jobFlags) register(fs *pflag.FlagSet) {
	fs.StringVarP(&f.schedule, "schedule", "s", "", `cron expression ("15 9 * * 1-5") or descriptor (@daily, @hourly, "@every 2h")`)
	fs.StringVarP(&f.prompt, "prompt", "p", "", "the task, as text")
	fs.StringVarP(&f.promptFile, "prompt-file", "f", "", `read the task from a file ("-" for stdin)`)
	fs.StringVar(&f.runner, "runner", "", "agent to run: claude or codex (default from config)")
	fs.StringVar(&f.model, "model", "", "model passed to the agent (e.g. sonnet, opus, gpt-5.5)")
	fs.StringVar(&f.permissions, "permissions", "", "read (default), edit, or full (no sandbox, no permission checks)")
	fs.StringSliceVar(&f.allow, "allow", nil, `extra tools pre-approved for Claude, e.g. "Bash(git log:*)" (repeatable)`)
	fs.StringVar(&f.timeout, "timeout", "", "kill the run after this long (default 30m)")
	fs.Float64Var(&f.budget, "budget", 0, "max USD per run (Claude only)")
	fs.StringVar(&f.tz, "tz", "", "IANA timezone for the schedule (default: local)")
	fs.StringVar(&f.catchup, "catchup", "", "after downtime: once (default) runs once for missed fires, skip doesn't")
	fs.StringVar(&f.mcp, "mcp", "", "inherit (default): agent's normal MCP servers; job-only: only the job's mcp.json")
	fs.StringVarP(&f.description, "description", "d", "", "one-line description")
	fs.StringArrayVar(&f.env, "env", nil, "KEY=VALUE environment variable for runs (repeatable)")
	fs.StringArrayVar(&f.extraArgs, "extra-arg", nil, "extra argument passed to the agent CLI (repeatable)")
}

// apply copies flags that were set onto j and returns the new prompt text
// (nil if unchanged).
func (f *jobFlags) apply(fs *pflag.FlagSet, j *job.Job) (*string, error) {
	set := fs.Changed
	if set("schedule") {
		j.Schedule = f.schedule
	}
	if set("runner") {
		j.Runner = f.runner
	}
	if set("model") {
		j.Model = f.model
	}
	if set("permissions") {
		j.Permissions = f.permissions
	}
	if set("allow") {
		j.AllowedTools = f.allow
	}
	if set("timeout") {
		j.Timeout = f.timeout
	}
	if set("budget") {
		j.MaxBudgetUSD = f.budget
	}
	if set("tz") {
		j.TZ = f.tz
	}
	if set("catchup") {
		j.Catchup = f.catchup
	}
	if set("mcp") {
		j.MCP = f.mcp
	}
	if set("description") {
		j.Description = f.description
	}
	if set("extra-arg") {
		j.ExtraArgs = f.extraArgs
	}
	if set("env") {
		j.Env = map[string]string{}
		for _, kv := range f.env {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				return nil, fmt.Errorf("--env %q: want KEY=VALUE", kv)
			}
			j.Env[k] = v
		}
	}
	if set("prompt") && set("prompt-file") {
		return nil, errors.New("use either --prompt or --prompt-file, not both")
	}
	if set("prompt") {
		return &f.prompt, nil
	}
	if set("prompt-file") {
		var data []byte
		var err error
		if f.promptFile == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(f.promptFile)
		}
		if err != nil {
			return nil, err
		}
		s := string(data)
		return &s, nil
	}
	return nil, nil
}

func createCmd() *cobra.Command {
	var f jobFlags
	var project string
	var global, paused bool
	c := &cobra.Command{
		Use:   "create <name> --schedule <cron> (--prompt <text> | --prompt-file <file>)",
		Short: "Create a job",
		Long: `Create a job. The job belongs to the project containing the current directory
(the git repo's main checkout, or the directory itself) unless --project or
--global is given. Runs start in the project directory; global jobs run in
their own workspace directory.`,
		Example: `  agentcron create dep-audit -s "15 9 * * 1-5" -p "Check for outdated dependencies..."
  agentcron create morning-brief --global -s "0 7 * * *" -f brief.md --model sonnet
  agentcron create pr-sweeper -s "@every 2h" -f - --permissions edit --allow "Bash(gh pr:*)" < task.md`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := guard("create jobs", nil, false); err != nil {
				return err
			}
			name := args[0]
			if err := job.ValidateName(name); err != nil {
				return err
			}
			if !cmd.Flags().Changed("schedule") {
				return errors.New("--schedule is required")
			}
			if global && project != "" {
				return errors.New("use either --global or --project, not both")
			}
			if err := config.EnsureHome(); err != nil {
				return err
			}
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			proj := ""
			if !global {
				dir := project
				if dir == "" {
					dir, _ = os.Getwd()
				}
				if st, err := os.Stat(dir); err != nil || !st.IsDir() {
					return fmt.Errorf("project directory %s does not exist", dir)
				}
				if proj, err = job.DetectProject(dir); err != nil {
					return err
				}
			}
			dir := job.DirFor(config.JobsDir(), proj, name)
			if fsutil.Exists(dir) {
				return fmt.Errorf("job %s/%s already exists (use 'agentcron update')", job.ProjectSlug(proj), name)
			}
			j := &job.Job{Name: name, Project: proj, Enabled: !paused, Dir: dir}
			prompt, err := f.apply(cmd.Flags(), j)
			if err != nil {
				return err
			}
			if prompt == nil || strings.TrimSpace(*prompt) == "" {
				return errors.New("a prompt is required: --prompt <text> or --prompt-file <file>")
			}
			j.ApplyDefaults(cfg.DefaultRunner)
			if err := j.Validate(); err != nil {
				return err
			}
			// Write job.yaml last: the daemon only sees complete job directories.
			if err := os.MkdirAll(j.RunsDir(), 0o755); err != nil {
				return err
			}
			if err := fsutil.WriteFileAtomic(j.PromptPath(), []byte(ensureNewline(*prompt)), 0o644); err != nil {
				return err
			}
			for _, p := range []string{j.StatePath(), j.InboxPath()} {
				if err := fsutil.WriteFileAtomic(p, nil, 0o644); err != nil {
					return err
				}
			}
			if err := j.Save(); err != nil {
				return err
			}
			j, _ = job.Load(dir)
			v := view.Build(j, 0)
			if jsonOut {
				printJSON(v)
				return nil
			}
			fmt.Printf("Created %s\n", j.ID)
			printViewHeader(v)
			fmt.Printf("\nTry it now: agentcron run %s\n", j.ID)
			if !daemonAlive() {
				fmt.Println("Note: the daemon is not running, so scheduled runs won't fire (see 'agentcron install').")
			}
			return nil
		},
	}
	f.register(c.Flags())
	c.Flags().StringVar(&project, "project", "", "project directory (default: current directory's project)")
	c.Flags().BoolVar(&global, "global", false, "create a global job not tied to a project")
	c.Flags().BoolVar(&paused, "paused", false, "create the job paused")
	return c
}

func updateCmd() *cobra.Command {
	var f jobFlags
	c := &cobra.Command{
		Use:   "update <job> [flags]",
		Short: "Change a job's settings or prompt",
		Example: `  agentcron update dep-audit --schedule "0 10 * * 1-5" --model opus
  agentcron update dep-audit --prompt-file new-task.md`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if err := guard("update jobs", j, false); err != nil {
				return err
			}
			prompt, err := f.apply(cmd.Flags(), j)
			if err != nil {
				return err
			}
			if err := j.Validate(); err != nil {
				return err
			}
			if prompt != nil {
				if strings.TrimSpace(*prompt) == "" {
					return errors.New("prompt cannot be empty")
				}
				if err := fsutil.WriteFileAtomic(j.PromptPath(), []byte(ensureNewline(*prompt)), 0o644); err != nil {
					return err
				}
			}
			if err := j.Save(); err != nil {
				return err
			}
			v := view.Build(j, 0)
			if jsonOut {
				printJSON(v)
				return nil
			}
			fmt.Printf("Updated %s\n", j.ID)
			printViewHeader(v)
			return nil
		},
	}
	f.register(c.Flags())
	return c
}

func noteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "note <job> <message...>",
		Short: "Leave a message in the job's inbox for its next run",
		Long: `Append a message to the job's inbox.md. The next run sees it under "Messages
from the user", folds anything lasting into its state, and the inbox is
cleared after that run succeeds. Use "-" as the message to read it from stdin.`,
		Example: `  agentcron note dep-audit "lodash is pinned on purpose, don't upgrade it"`,
		Args:    cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if err := guard("leave notes", j, false); err != nil {
				return err
			}
			msg := strings.Join(args[1:], " ")
			if msg == "-" {
				data, err := io.ReadAll(os.Stdin)
				if err != nil {
					return err
				}
				msg = string(data)
			}
			if err := j.AppendNote(msg, time.Now()); err != nil {
				return err
			}
			inbox, _ := fsutil.ReadFileOr(j.InboxPath(), "")
			if jsonOut {
				printJSON(map[string]any{"job": j.ID, "inbox": inbox})
				return nil
			}
			fmt.Printf("Noted for the next run of %s.\n", j.ID)
			return nil
		},
	}
}

func pauseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pause <job>",
		Short: "Stop scheduling a job (a running run is not interrupted)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if err := guard("pause other jobs", j, true); err != nil {
				return err
			}
			j.Enabled = false
			if err := j.Save(); err != nil {
				return err
			}
			return printSimple(j, "Paused %s.\n")
		},
	}
}

func resumeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "resume <job>",
		Short: "Resume a paused job (fires missed while paused are not caught up)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if err := guard("resume jobs", j, false); err != nil {
				return err
			}
			if !j.Enabled {
				now := time.Now().Truncate(time.Second)
				j.Enabled = true
				j.ResumedAt = &now
				if err := j.Save(); err != nil {
					return err
				}
			}
			return printSimple(j, "Resumed %s.\n")
		},
	}
}

func printSimple(j *job.Job, format string) error {
	v := view.Build(j, 0)
	if jsonOut {
		printJSON(v)
		return nil
	}
	fmt.Printf(format, j.ID)
	if v.NextRun != nil {
		fmt.Printf("Next run: %s\n", view.FmtTime(*v.NextRun))
	}
	return nil
}

func editCmd() *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "edit <job>",
		Short: "Open the job's prompt (or another file) in $EDITOR",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if err := guard("edit jobs", j, false); err != nil {
				return err
			}
			paths := map[string]string{"prompt": j.PromptPath(), "job": j.DefPath(), "state": j.StatePath(), "inbox": j.InboxPath(), "mcp": j.MCPPath()}
			path, ok := paths[file]
			if !ok {
				return fmt.Errorf("--file must be one of prompt, job, state, inbox, mcp")
			}
			editor := firstEnv("VISUAL", "EDITOR")
			if editor == "" {
				editor = "vi"
			}
			ed := exec.Command("sh", "-c", editor+` "$1"`, "sh", path)
			ed.Stdin, ed.Stdout, ed.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := ed.Run(); err != nil {
				return err
			}
			if file == "job" {
				nj, err := job.Load(j.Dir)
				if err == nil {
					err = nj.Validate()
				}
				if err != nil {
					return fmt.Errorf("job.yaml is now invalid, the daemon will skip this job until it's fixed: %w", err)
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&file, "file", "prompt", "which file: prompt, job, state, inbox, mcp")
	return c
}

func relinkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "relink <job> <new-project-dir>",
		Short: "Point a job at a project that moved",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if err := guard("relink jobs", j, false); err != nil {
				return err
			}
			if lockfile.IsLocked(j.LockPath()) {
				return fmt.Errorf("%s is running; try again when it finishes", j.ID)
			}
			if st, err := os.Stat(args[1]); err != nil || !st.IsDir() {
				return fmt.Errorf("%s is not a directory", args[1])
			}
			proj, err := job.DetectProject(args[1])
			if err != nil {
				return err
			}
			newDir := job.DirFor(config.JobsDir(), proj, j.Name)
			if newDir != j.Dir {
				if fsutil.Exists(newDir) {
					return fmt.Errorf("a job named %s already exists in %s", j.Name, proj)
				}
				if err := os.MkdirAll(filepath.Dir(newDir), 0o755); err != nil {
					return err
				}
				if err := os.Rename(j.Dir, newDir); err != nil {
					return err
				}
				os.Remove(filepath.Dir(j.Dir)) // drop the old project dir if now empty
			}
			j.Project, j.Dir = proj, newDir
			if err := j.Save(); err != nil {
				return err
			}
			j, _ = job.Load(newDir)
			return printSimple(j, "Relinked; job is now %s.\n")
		},
	}
}

func deleteCmd() *cobra.Command {
	var yes, force bool
	c := &cobra.Command{
		Use:   "delete <job>",
		Short: "Delete a job and all its state and run history",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := resolve(args[0])
			if err != nil {
				return err
			}
			if err := guard("delete jobs", j, false); err != nil {
				return err
			}
			if lockfile.IsLocked(j.LockPath()) && !force {
				return fmt.Errorf("%s is running; wait for it or use --force", j.ID)
			}
			if !yes {
				fmt.Printf("Delete %s and its state and history (%s)? [y/N] ", j.ID, j.Dir)
				line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				if !strings.EqualFold(strings.TrimSpace(line), "y") {
					return errors.New("aborted")
				}
			}
			if err := os.RemoveAll(j.Dir); err != nil {
				return err
			}
			os.Remove(filepath.Dir(j.Dir)) // drop the project dir if now empty
			if jsonOut {
				printJSON(map[string]any{"deleted": j.ID})
				return nil
			}
			fmt.Printf("Deleted %s.\n", j.ID)
			return nil
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	c.Flags().BoolVar(&force, "force", false, "delete even if a run is in progress")
	return c
}

func ensureNewline(s string) string {
	if !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
