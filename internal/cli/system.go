package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	agentcron "github.com/kasipavankumar/agentcron"
	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/daemon"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/notify"
	"github.com/kasipavankumar/agentcron/internal/service"
	"github.com/kasipavankumar/agentcron/internal/view"
)

func initCmd() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "init",
		Short: "Write config.yaml, recording agent binary paths and your shell environment",
		Long: `Create the agentcron home directory and config.yaml. This records the absolute
paths of claude and codex and environment variables (PATH, SSH_AUTH_SOCK, ...)
from your current shell, because the daemon's service manager won't provide
them. Re-run with --force after changing your shell setup.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := config.Init(force)
			if err != nil {
				return err
			}
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if jsonOut {
				printJSON(map[string]any{"config": path, "home": config.Home(), "binaries": cfg.Binaries})
				return nil
			}
			fmt.Printf("Wrote %s\n", path)
			for _, r := range []string{"claude", "codex"} {
				if p, ok := cfg.Binaries[r]; ok {
					fmt.Printf("  %-7s %s\n", r+":", p)
				} else {
					fmt.Printf("  %-7s not found on PATH\n", r+":")
				}
			}
			fmt.Println("\nNext: set notify.ntfy.topic in the config for push notifications, then 'agentcron install'.")
			return nil
		},
	}
	c.Flags().BoolVar(&force, "force", false, "overwrite an existing config.yaml")
	return c
}

func installCmd() *cobra.Command {
	var dryRun, linger bool
	c := &cobra.Command{
		Use:   "install",
		Short: "Run the daemon as a service (systemd user unit / launchd agent)",
		Long: `Register 'agentcron daemon' with the OS service manager so it starts at login
and restarts on failure: a systemd user unit on Linux, a LaunchAgent on macOS.
The unit points at this binary's current path, so install the binary somewhere
stable (e.g. ~/.local/bin) first. Use --dry-run to see what would be written.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := config.EnsureHome(); err != nil {
				return err
			}
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if real, err := filepath.EvalSymlinks(exe); err == nil && !dryRun {
				if strings.Contains(real, "go-build") || strings.HasPrefix(real, os.TempDir()) {
					return fmt.Errorf("this binary lives in a temporary directory (%s); install it somewhere stable first", real)
				}
			}
			plan, err := service.InstallPlan(exe, cfg, linger)
			if err != nil {
				return err
			}
			if dryRun {
				if jsonOut {
					printJSON(plan)
					return nil
				}
				fmt.Printf("# Would write %s:\n\n%s\n# Then run:\n", plan.Path, plan.Content)
				for _, c := range plan.Commands {
					fmt.Println("  " + strings.Join(c, " "))
				}
				for _, n := range plan.Notes {
					fmt.Println("# " + n)
				}
				return nil
			}
			if err := service.Install(plan); err != nil {
				return err
			}
			if jsonOut {
				printJSON(plan)
				return nil
			}
			fmt.Printf("Installed %s and started the daemon.\n", plan.Path)
			for _, n := range plan.Notes {
				fmt.Println(n)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the unit/plist and commands without changing anything")
	c.Flags().BoolVar(&linger, "linger", false, "Linux: also run 'loginctl enable-linger' so jobs run while logged out")
	return c
}

func uninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Stop the daemon service and remove its unit/plist (jobs are kept)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			plan, err := service.UninstallPlan()
			if err != nil {
				return err
			}
			if err := service.Uninstall(plan); err != nil {
				return err
			}
			fmt.Printf("Removed %s. Jobs in %s are untouched.\n", plan.Path, config.JobsDir())
			return nil
		},
	}
}

func notifyCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "notify",
		Short: "Notification utilities",
	}
	c.AddCommand(&cobra.Command{
		Use:   "test [message]",
		Short: "Send a test notification",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			msg := "If you can read this, agentcron notifications work."
			if len(args) == 1 {
				msg = args[0]
			}
			if cfg.Notify.Ntfy.Topic == "" {
				return fmt.Errorf("no ntfy topic set: add notify.ntfy.topic to %s (notifications are only logged to %s until then)", config.Path(), config.NotificationsLog())
			}
			err = notify.Send(cfg, notify.Notification{Title: "agentcron test", Message: msg, Tags: []string{"robot"}})
			if err != nil {
				return err
			}
			fmt.Printf("Sent to %s/%s\n", strings.TrimRight(cfg.Notify.Ntfy.Server, "/"), cfg.Notify.Ntfy.Topic)
			return nil
		},
	})
	return c
}

func skillCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "skill",
		Short: "Install or print the agent skill that teaches Claude/Codex to use agentcron",
	}
	var dirs []string
	install := &cobra.Command{
		Use:   "install",
		Short: "Write SKILL.md into agent skill directories",
		Long: `Write the agentcron skill to <dir>/agentcron/SKILL.md for each --dir.
Defaults to ~/.claude/skills (Claude Code) and ~/.agents/skills (Codex and
other agents that read the shared skills directory).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(dirs) == 0 {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				dirs = []string{filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".agents", "skills")}
			}
			var written []string
			for _, d := range dirs {
				p := filepath.Join(d, "agentcron", "SKILL.md")
				if err := fsutil.WriteFileAtomic(p, []byte(agentcron.SkillMD), 0o644); err != nil {
					return err
				}
				written = append(written, p)
			}
			if jsonOut {
				printJSON(map[string]any{"written": written})
				return nil
			}
			for _, p := range written {
				fmt.Println("Wrote " + p)
			}
			return nil
		},
	}
	install.Flags().StringArrayVar(&dirs, "dir", nil, "skills directory to install into (repeatable)")
	c.AddCommand(install, &cobra.Command{
		Use:   "show",
		Short: "Print SKILL.md",
		Args:  cobra.NoArgs,
		Run:   func(cmd *cobra.Command, args []string) { fmt.Print(agentcron.SkillMD) },
	})
	return c
}

type check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check binaries, logins, daemon and notification setup",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			home, _ := os.UserHomeDir()
			var checks []check
			add := func(name string, ok bool, detail string) {
				checks = append(checks, check{name, ok, detail})
			}
			add("config", fsutil.Exists(config.Path()), config.Path())
			for _, r := range []string{"claude", "codex"} {
				bin := cfg.Binary(r)
				out, err := exec.Command(bin, "--version").Output()
				if err != nil {
					add(r+" binary", false, fmt.Sprintf("%s: %v", bin, err))
					continue
				}
				add(r+" binary", true, bin+" ("+strings.TrimSpace(string(out))+")")
			}
			add("claude login", fsutil.Exists(filepath.Join(home, ".claude", ".credentials.json")) || os.Getenv("ANTHROPIC_API_KEY") != "" || runtime.GOOS == "darwin",
				"~/.claude/.credentials.json or ANTHROPIC_API_KEY (macOS uses the Keychain)")
			add("codex login", fsutil.Exists(filepath.Join(home, ".codex", "auth.json")) || os.Getenv("OPENAI_API_KEY") != "", "~/.codex/auth.json or OPENAI_API_KEY")
			info, alive := daemon.ReadInfo()
			detail := "not running (agentcron install)"
			if alive {
				detail = fmt.Sprintf("pid %d, heartbeat %s", info.PID, view.FmtTime(info.HeartbeatAt))
			}
			add("daemon", alive, detail)
			if runtime.GOOS == "linux" {
				out, _ := exec.Command("loginctl", "show-user", os.Getenv("USER"), "-p", "Linger", "--value").Output()
				l := strings.TrimSpace(string(out))
				add("linger", l == "yes", "Linger="+l+" (yes = jobs run while you're logged out)")
			}
			add("ntfy", cfg.Notify.Ntfy.Topic != "", "notify.ntfy.topic in "+config.Path())
			_, errs := job.LoadAll(config.JobsDir())
			add("jobs", len(errs) == 0, plural(len(errs), "unreadable job"))
			if jsonOut {
				printJSON(checks)
				return nil
			}
			for _, c := range checks {
				mark := "✓"
				if !c.OK {
					mark = "✗"
				}
				fmt.Printf("%s %-13s %s\n", mark, c.Name, c.Detail)
			}
			return nil
		},
	}
}
