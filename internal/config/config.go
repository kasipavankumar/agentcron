// Package config locates the agentcron home directory and loads the global
// config.yaml.
package config

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"text/template"

	"gopkg.in/yaml.v3"

	"github.com/kasipavankumar/agentcron/internal/fsutil"
)

// Config is the global configuration in <home>/config.yaml.
type Config struct {
	// Absolute paths to the agent CLIs, recorded at init time because
	// service managers start the daemon with a minimal PATH.
	Binaries map[string]string `yaml:"binaries"`
	// Environment passed to every agent run (on top of the daemon's own).
	Env           map[string]string `yaml:"env"`
	DefaultRunner string            `yaml:"default_runner"`
	MaxConcurrent int               `yaml:"max_concurrent"`
	// Agents are asked to keep state.md under this many characters.
	StateMaxChars int          `yaml:"state_max_chars"`
	Retention     Retention    `yaml:"retention"`
	Notify        NotifyConfig `yaml:"notify"`
	Claude        ClaudeConfig `yaml:"claude"`
}

type Retention struct {
	// Run logs older than this many days are deleted (index lines are kept).
	Days int `yaml:"days"`
	// At most this many runs' logs are kept per job.
	MaxRuns int `yaml:"max_runs"`
}

type NotifyConfig struct {
	// Run statuses that trigger a notification. A non-empty "notify" message
	// from the agent always triggers one.
	On   []string   `yaml:"on"`
	Ntfy NtfyConfig `yaml:"ntfy"`
}

type NtfyConfig struct {
	Server string `yaml:"server"`
	Topic  string `yaml:"topic"`
	Token  string `yaml:"token"`
}

type ClaudeConfig struct {
	// Passed as --setting-sources when set, e.g. "project,local" to skip
	// user-level hooks and plugins in scheduled runs.
	SettingSources string `yaml:"setting_sources"`
	// Passed as --settings when set: a settings file used only for scheduled runs.
	Settings string `yaml:"settings"`
}

// Home returns the agentcron home directory ($AGENTCRON_HOME or ~/.agent-cron).
func Home() string {
	if h := os.Getenv("AGENTCRON_HOME"); h != "" {
		if abs, err := filepath.Abs(h); err == nil {
			return abs
		}
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".agent-cron"
	}
	return filepath.Join(home, ".agent-cron")
}

func Path() string            { return filepath.Join(Home(), "config.yaml") }
func JobsDir() string         { return filepath.Join(Home(), "jobs") }
func DaemonStatePath() string { return filepath.Join(Home(), "daemon.json") }
func DaemonLockPath() string  { return filepath.Join(Home(), "daemon.lock") }
func NotificationsLog() string {
	return filepath.Join(Home(), "notifications.jsonl")
}

// Defaults returns the built-in configuration.
func Defaults() *Config {
	return &Config{
		Binaries:      map[string]string{},
		Env:           map[string]string{},
		DefaultRunner: "claude",
		MaxConcurrent: 2,
		StateMaxChars: 8000,
		Retention:     Retention{Days: 30, MaxRuns: 200},
		Notify: NotifyConfig{
			On:   []string{"failed", "timeout", "auth_failed", "needs_attention", "broken"},
			Ntfy: NtfyConfig{Server: "https://ntfy.sh"},
		},
	}
}

// Load reads config.yaml, falling back to defaults for anything unset.
func Load() (*Config, error) {
	cfg := Defaults()
	data, err := os.ReadFile(Path())
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", Path(), err)
	}
	if cfg.Binaries == nil {
		cfg.Binaries = map[string]string{}
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 2
	}
	if cfg.StateMaxChars <= 0 {
		cfg.StateMaxChars = 8000
	}
	if cfg.Notify.Ntfy.Server == "" {
		cfg.Notify.Ntfy.Server = "https://ntfy.sh"
	}
	return cfg, nil
}

// Binary returns the path to use for runner ("claude" or "codex").
func (c *Config) Binary(runner string) string {
	if p := c.Binaries[runner]; p != "" {
		return p
	}
	if p, err := exec.LookPath(runner); err == nil {
		return p
	}
	return runner
}

// capturedEnv lists variables worth carrying from the user's shell into the
// daemon's environment: tools like git, gh and ssh need them and service
// managers don't provide them.
var capturedEnv = []string{
	"PATH", "LANG", "SSH_AUTH_SOCK", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
	"DISPLAY", "WAYLAND_DISPLAY",
}

// Init writes a fresh config.yaml using the current shell's binaries and
// environment. It refuses to overwrite an existing file unless force is set.
func Init(force bool) (string, error) {
	path := Path()
	if fsutil.Exists(path) && !force {
		return path, fmt.Errorf("%s already exists (use --force to overwrite)", path)
	}
	cfg := Defaults()
	for _, r := range []string{"claude", "codex"} {
		// Keep symlinks unresolved: self-updating CLIs repoint them on upgrade.
		if p, err := exec.LookPath(r); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
			cfg.Binaries[r] = p
		}
	}
	for _, k := range capturedEnv {
		if v := os.Getenv(k); v != "" {
			cfg.Env[k] = v
		}
	}
	var buf bytes.Buffer
	if err := configTemplate.Execute(&buf, cfg); err != nil {
		return path, err
	}
	if err := os.MkdirAll(JobsDir(), 0o755); err != nil {
		return path, err
	}
	return path, fsutil.WriteFileAtomic(path, buf.Bytes(), 0o600)
}

// EnsureHome creates the home directory and a config file if missing.
func EnsureHome() error {
	if err := os.MkdirAll(JobsDir(), 0o755); err != nil {
		return err
	}
	if !fsutil.Exists(Path()) {
		_, err := Init(false)
		return err
	}
	return nil
}

var configTemplate = template.Must(template.New("config").Funcs(template.FuncMap{
	"q": func(s string) string { b, _ := yaml.Marshal(s); return string(bytes.TrimSpace(b)) },
}).Parse(`# agentcron global configuration.

# Absolute paths to agent CLIs (service managers start the daemon with a minimal PATH).
binaries:
{{- range $k, $v := .Binaries}}
  {{$k}}: {{q $v}}
{{- else}} {}
{{- end}}

# Environment passed to every agent run. Captured from your shell at init time;
# add anything your jobs' tools need (e.g. GH_TOKEN).
env:
{{- range $k, $v := .Env}}
  {{$k}}: {{q $v}}
{{- else}} {}
{{- end}}

default_runner: {{.DefaultRunner}}

# Maximum number of jobs the daemon runs at the same time.
max_concurrent: {{.MaxConcurrent}}

# Agents are asked to keep their state.md under this many characters.
state_max_chars: {{.StateMaxChars}}

# Run logs are deleted after this many days, keeping at most max_runs per job.
# The one-line-per-run history (runs/index.jsonl) is never deleted.
retention:
  days: {{.Retention.Days}}
  max_runs: {{.Retention.MaxRuns}}

notify:
  # Run statuses that send a notification. A "notify" message written by the
  # agent always sends one.
  on: [{{range $i, $s := .Notify.On}}{{if $i}}, {{end}}{{$s}}{{end}}]
  ntfy:
    server: {{.Notify.Ntfy.Server}}
    # Set a hard-to-guess topic to enable push notifications, then run
    # "agentcron notify test". Leave empty to only log notifications.
    topic: ""
    # Access token for protected topics or self-hosted servers (optional).
    token: ""

claude:
  # Passed as --setting-sources. "project,local" skips user-level hooks and
  # plugins in scheduled runs, but also skips user permission allow rules.
  setting_sources: ""
  # Passed as --settings: a settings file used only for scheduled runs.
  settings: ""
`))
