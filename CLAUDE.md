# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

agentcron is a Go CLI and daemon that runs scheduled, headless Claude Code (`claude -p`) / Codex (`codex exec`) jobs outside any agent session. Linux and macOS only (it uses flock, process groups and setsid).

## Commands

```bash
go build -o agentcron ./cmd/agentcron
go test ./...                                   # CI also runs: go test -race ./...
go test ./internal/sched -run TestDecide -v     # single test (subtests: -run 'TestDecide/late_skip')
go vet ./...
gofmt -l .                                      # CI fails if this prints anything
```

Minimum Go version is 1.24.2 (`go.mod`, set by the Bubble Tea dependency); don't use newer language or library features. Check with `GOTOOLCHAIN=go1.24.2 go test ./...`.

Validate release config locally (writes root-owned `dist/`, which is gitignored):

```bash
docker run --rm -v "$PWD":/src -w /src --entrypoint sh goreleaser/goreleaser:v2.12.0 \
  -c 'git config --global --add safe.directory /src && goreleaser check && goreleaser release --snapshot --clean --skip=publish'
```

Releases: publishing a GitHub release (`gh release create vX.Y.Z --generate-notes`) triggers `.github/workflows/release.yml`, which runs GoReleaser and attaches Linux/macOS amd64/arm64 archives to that release (`mode: keep-existing`). The version comes only from the git tag. It's stamped via ldflags into `internal/cli.Version`/`Commit`, and `buildVersion()` falls back to Go build info. There is no version file to bump.

### Manual testing

Never test against the real `~/.agent-cron`. Point `AGENTCRON_HOME` at a scratch directory:

```bash
export AGENTCRON_HOME=$(mktemp -d)
./agentcron init
./agentcron create hello --global -s @daily --model haiku --budget 0.3 -p "Say hi. Use no tools."
./agentcron run hello && ./agentcron show hello
```

Real runs cost tokens (about $0.05 with haiku). To test the daemon or scheduling without spending anything, set `binaries.claude` in `$AGENTCRON_HOME/config.yaml` to a script that reads stdin, sleeps and prints a `{"type":"result",...,"structured_output":{...}}` line. See `internal/runner/testdata/claude-ok.jsonl` for the shape. Run the daemon in the foreground with `timeout 120 ./agentcron daemon`.

## Architecture

### Process model

```
agentcron <cmd>      CLI (cobra, internal/cli). Reads and writes job files directly; never talks to the daemon.
agentcron daemon     internal/daemon: 1s tick, rescans jobs/ every 5s, spawns runs
  └─ agentcron run <id> --trigger schedule --scheduled-for <ts>
                     Detached (Setsid), output to <home>/runner.log, so runs survive daemon restarts
                     (the systemd unit uses KillMode=process; the launchd plist uses AbandonProcessGroup).
       └─ claude -p … | codex exec …
                     internal/runner: own process group (Setpgid). On timeout or SIGINT the group
                     gets SIGTERM, then SIGKILL after 10s, and the group is always reaped on exit.
```

The filesystem under `$AGENTCRON_HOME` (default `~/.agent-cron`) is the only shared state. There is no IPC and no database.

### Single-writer file ownership

This invariant keeps the design lock-light. Preserve it when adding features. All writes go through `fsutil.WriteFileAtomic` (temp file, then rename).

| File (in `jobs/<slug>/<name>/`) | Sole writer |
|---|---|
| `job.yaml`, `prompt.md` | CLI (`create` writes job.yaml **last**, so the daemon never sees a half-made job) |
| `sched.json` (`last_scheduled`) | daemon only |
| `state.md`, `runs/*`, `runs/index.jsonl` | runner only (`state.md` comes from the agent's structured answer; the agent never writes it) |
| `inbox.md` | the one exception: the CLI appends (`note`) and the runner clears the consumed prefix, both under `inbox.lock` |
| `run.lock` | flock held by the runner for the run's duration. The daemon and CLI check it with `lockfile.IsLocked` |

`<slug>` is `basename-<4 hex of sha1(project path)>`, or `_global`. A job's ID is `<slug>/<name>`. `job.DetectProject` maps a directory to the main worktree's top level (via `git rev-parse --git-common-dir`), so worktrees share jobs.

### Scheduling (internal/sched)

Scheduling is pure and table-tested. `Decide(schedule, anchor, now, catchup)` returns Fire, Advance or nothing:

- `anchor = max(sched.last_scheduled, job.created_at, job.resumed_at)` (`Job.Anchor`). `resume` sets `resumed_at`, so fires missed while paused are never caught up.
- A fire more than `Grace` (2m) old is "late". `catchup: once` fires once for all missed fires, and `skip` advances without running.
- A fire that comes due while a run is in progress is skipped (`last_scheduled` advances), like systemd timers. When the job is only waiting for a `max_concurrent` slot, `last_scheduled` is not advanced.
- robfig/cron handles timezones (`tz` becomes a `CRON_TZ=` prefix). A non-existent DST time is skipped, and tests pin this.

### A run (internal/runner/run.go)

`Execute`:
1. TryLock, `preflight` (a missing project or invalid job means status `broken`).
2. `buildPrompt` (prompt.go): rules for unattended runs, task, inbox, state, last 3 index entries. The prompt goes on stdin and is saved as `runs/<id>.prompt.md`.
3. `spawn` the agent.
4. The adapter's `parse` extracts the structured answer.
5. Status is classified in a fixed order: start error, interrupted, timeout, auth error, missing or invalid answer, then the agent's own status.
6. Save state, consume the inbox, `finish` (notify, write record, append index, prune).

Statuses: the agent may return `ok|nothing_to_do|needs_attention|failed`. The runner adds `timeout|auth_failed|broken|running`.

### Agent adapters (internal/runner/adapters.go)

Each runner implements `args` / `parse` / `resumeCommand`:

- **Claude:**
  - `--output-format stream-json --verbose --json-schema <OutputSchema> --session-id <uuid we generate>`
  - `parse` reads the final `type:"result"` event: `structured_output`, `total_cost_usd`, `is_error`, `subtype`, `api_error_status` (401/403 means `auth_failed`), `permission_denials`.
  - Permission profiles: `read`/`edit` become `--permission-mode dontAsk --allowedTools <profile tools + job.allowed_tools>`; `full` becomes `--dangerously-skip-permissions`.
- **Codex:**
  - `exec -C <workdir> --json --output-schema <file> -o runs/<id>.last.json -s read-only|workspace-write … -`
  - `parse` reads `thread.started` (session ID), `turn.completed` (usage), `turn.failed`/`error`, and the `-o` file, falling back to the last `agent_message`.

`OutputSchema` (prompt.go) must stay strict: every property required, `additionalProperties: false`. Codex's structured output rejects anything looser.

These output formats come from real CLI runs, not docs. When an agent CLI changes them, capture a new fixture in `internal/runner/testdata` and keep it small and sanitized. Real stream-json `system/init` events contain the user's skills, MCP servers and paths.

Adding a runner means: an adapter, a case in `adapterFor`, the name in `job.Runners`, a binary entry in `config.Init`, and docs.

### Child environment (`childEnv` in run.go)

- **Strips** Claude Code session variables (`CLAUDECODE`, `CLAUDE_CODE_SESSION_ID`, `CLAUDE_CODE_SESSION_ATTENDED`, …). Without this, a run started from inside a Claude session would inherit them.
- **Overlays** `config.env` and then `job.env`.
- **Forces** `GIT_TERMINAL_PROMPT=0` and SSH `BatchMode`.
- **Sets** `AGENT_CRON_JOB` / `AGENT_CRON_RUN_ID`.

`AGENT_CRON_JOB` drives `guard()` in `internal/cli/root.go`. Inside a scheduled run, every command that mutates or starts jobs is refused, except `pause` on the run's own job. This applies regardless of hidden flags like `--trigger`. Keep new mutating commands behind `guard`.

### Other pieces

- **Skill.** `skill.go` (root package `agentcron`) embeds `skill/agentcron/SKILL.md` via `go:embed`. `agentcron skill install` writes it to `~/.claude/skills` and `~/.agents/skills`. When you change commands, flags, permission semantics or behaviour, update **both** `SKILL.md` and `README.md`. The skill is what agents use to drive the CLI.
- **Notifications.** `internal/notify` always appends to `notifications.jsonl` and POSTs to ntfy only when `notify.ntfy.topic` is set. A notification failure is recorded as a run warning and never fails the run. `broken` notifies only on the first broken run in a row.
- **Service install.** `internal/service` renders a systemd user unit or a launchd LaunchAgent plist from templates. The service env is `config.env` + `AGENTCRON_HOME`, because service managers start with a minimal `PATH`. `agentcron install --dry-run` prints the result. Template quoting is unit-tested.
- **Views and JSON output.** `internal/view` (`JobView`, `RunSummary`, `Health`, `Build`) turns job files into the summaries used by `list`/`show`/`status`/`digest` and the dashboard. Its JSON shapes, plus `runner.Record` and `job.Job`, are what the skill reads from `--json` output, so treat field renames as breaking changes (`internal/view/view_test.go` pins the keys).
- **Dashboard.** `internal/tui` (`agentcron dash`) is a Bubble Tea app. It calls `Load()` (which uses `view.Build` for every job) every 2s and re-renders every 1s for countdowns. Actions (run, pause, resume, note) exec this binary's own subcommands via `os.Executable()` rather than reimplementing them, so guards and semantics stay identical. Test the model by sending `tea.Msg`s and asserting on `ansi.Strip(m.View())`. To see real output, run it in a pty and render with a terminal emulator (e.g. Python `pyte`).
