// Package service registers the agentcron daemon with the OS service
// manager: a systemd user unit on Linux, a launchd LaunchAgent on macOS.
package service

import (
	"bytes"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"text/template"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
)

const (
	systemdUnit  = "agentcron.service"
	launchdLabel = "dev.agentcron.daemon"
)

// Plan is what install would write and run.
type Plan struct {
	Platform string     `json:"platform"`
	Path     string     `json:"path"`
	Content  string     `json:"content"`
	Commands [][]string `json:"commands"`
	Notes    []string   `json:"notes,omitempty"`
}

type params struct {
	Exe  string
	Home string
	Env  map[string]string
	Log  string
}

// InstallPlan builds the unit/plist for the current platform.
func InstallPlan(exe string, cfg *config.Config, linger bool) (*Plan, error) {
	p := params{Exe: exe, Home: config.Home(), Env: serviceEnv(cfg), Log: filepath.Join(config.Home(), "daemon.log")}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	switch runtime.GOOS {
	case "linux":
		if err := unitTemplate.Execute(&buf, p); err != nil {
			return nil, err
		}
		plan := &Plan{
			Platform: "systemd",
			Path:     filepath.Join(home, ".config", "systemd", "user", systemdUnit),
			Content:  buf.String(),
			Commands: [][]string{
				{"systemctl", "--user", "daemon-reload"},
				{"systemctl", "--user", "enable", "--now", systemdUnit},
			},
		}
		user := os.Getenv("USER")
		if linger {
			plan.Commands = append(plan.Commands, []string{"loginctl", "enable-linger", user})
		} else {
			plan.Notes = append(plan.Notes, fmt.Sprintf("Jobs only run while you're logged in. To run them when you're logged out too: loginctl enable-linger %s (or reinstall with --linger).", user))
		}
		plan.Notes = append(plan.Notes, "Daemon logs: journalctl --user -u agentcron -f")
		return plan, nil
	case "darwin":
		if err := plistTemplate.Execute(&buf, p); err != nil {
			return nil, err
		}
		path := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
		uid := fmt.Sprint(os.Getuid())
		return &Plan{
			Platform: "launchd",
			Path:     path,
			Content:  buf.String(),
			Commands: [][]string{
				{"launchctl", "bootout", "gui/" + uid + "/" + launchdLabel},
				{"launchctl", "bootstrap", "gui/" + uid, path},
			},
			Notes: []string{"Daemon logs: " + p.Log},
		}, nil
	}
	return nil, fmt.Errorf("installing a service is not supported on %s; run 'agentcron daemon' under your own supervisor", runtime.GOOS)
}

// UninstallPlan lists what uninstall would run and remove.
func UninstallPlan() (*Plan, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	switch runtime.GOOS {
	case "linux":
		return &Plan{
			Platform: "systemd",
			Path:     filepath.Join(home, ".config", "systemd", "user", systemdUnit),
			Commands: [][]string{{"systemctl", "--user", "disable", "--now", systemdUnit}},
		}, nil
	case "darwin":
		return &Plan{
			Platform: "launchd",
			Path:     filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"),
			Commands: [][]string{{"launchctl", "bootout", "gui/" + fmt.Sprint(os.Getuid()) + "/" + launchdLabel}},
		}, nil
	}
	return nil, fmt.Errorf("not supported on %s", runtime.GOOS)
}

// Install writes the file and runs the commands.
func Install(p *Plan) error {
	if err := fsutil.WriteFileAtomic(p.Path, []byte(p.Content), 0o644); err != nil {
		return err
	}
	for i, c := range p.Commands {
		out, err := exec.Command(c[0], c[1:]...).CombinedOutput()
		// launchctl bootout fails when the agent isn't loaded yet; that's fine.
		if err != nil && !(p.Platform == "launchd" && i == 0) {
			return fmt.Errorf("%s: %v: %s", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// Uninstall runs the commands (ignoring "not loaded" errors) and removes the file.
func Uninstall(p *Plan) error {
	for _, c := range p.Commands {
		exec.Command(c[0], c[1:]...).Run()
	}
	if err := os.Remove(p.Path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if p.Platform == "systemd" {
		exec.Command("systemctl", "--user", "daemon-reload").Run()
	}
	return nil
}

// serviceEnv is the environment for the daemon (and so every run): the
// config's captured env plus AGENTCRON_HOME.
func serviceEnv(cfg *config.Config) map[string]string {
	env := map[string]string{}
	for k, v := range cfg.Env {
		env[k] = v
	}
	if _, ok := env["PATH"]; !ok {
		env["PATH"] = os.Getenv("PATH")
	}
	env["AGENTCRON_HOME"] = config.Home()
	return env
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// systemdQuote quotes a value for an Environment= line.
func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "%", "%%")
	return `"` + s + `"`
}

var funcs = template.FuncMap{"keys": sortedKeys, "sq": systemdQuote, "x": html.EscapeString}

var unitTemplate = template.Must(template.New("unit").Funcs(funcs).Parse(`[Unit]
Description=agentcron scheduler for AI agent jobs
After=network-online.target

[Service]
Type=simple
ExecStart={{sq .Exe}} daemon
Restart=on-failure
RestartSec=5
# Runs are started in their own session and must survive daemon restarts.
KillMode=process
{{- $env := .Env}}
{{- range keys .Env}}
Environment={{sq (printf "%s=%s" . (index $env .))}}
{{- end}}

[Install]
WantedBy=default.target
`))

var plistTemplate = template.Must(template.New("plist").Funcs(funcs).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>dev.agentcron.daemon</string>
  <key>ProgramArguments</key>
  <array>
    <string>{{x .Exe}}</string>
    <string>daemon</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <!-- Runs are started in their own session and must survive daemon restarts. -->
  <key>AbandonProcessGroup</key>
  <true/>
  <key>StandardOutPath</key>
  <string>{{x .Log}}</string>
  <key>StandardErrorPath</key>
  <string>{{x .Log}}</string>
  <key>EnvironmentVariables</key>
  <dict>
{{- $env := .Env}}
{{- range keys .Env}}
    <key>{{x .}}</key>
    <string>{{x (index $env .)}}</string>
{{- end}}
  </dict>
</dict>
</plist>
`))
