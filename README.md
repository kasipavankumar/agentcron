# agentcron

Durable scheduled jobs for AI coding agents. Cron jobs created inside a Claude
Code session die with the session; agentcron runs them from a small daemon
instead. Every run starts a **fresh** headless agent (`claude -p` or
`codex exec`) and hands it the job's prompt plus the **state** it saved last
time, so a job picks up where it left off.

```
agentcron create pr-sweeper -s "@every 2h" --model sonnet -f task.md
agentcron show pr-sweeper            # health, recent runs, current state
agentcron note pr-sweeper "ignore PR #812, it's a draft"   # read by the next run
```

## How it works

```
~/.agent-cron/
  config.yaml                 binaries, env, notifications, retention
  jobs/<project-slug>/<name>/
    job.yaml                  schedule, runner, model, permissions, timeout...   (CLI)
    prompt.md                 the task                                            (you)
    state.md                  the agent's memory, replaced after every run        (runner)
    inbox.md                  your notes for the next run, cleared once consumed  (CLI + runner)
    sched.json                last scheduled fire                                 (daemon)
    runs/index.jsonl          one line per run: status, summary, cost, session    (runner)
    runs/<run-id>.{json,log,err,prompt.md}   full record, transcript, prompt      (runner)
  notifications.jsonl, daemon.json, runner.log
```

Each file has a single writer, and every write is atomic (temp file plus
rename), so there's no database. Everything is plain text you can read, grep,
edit or put in git.

**A run** (`agentcron run <job>`):

1. Takes the job's lock (a run that's already going means skip).
2. Builds the prompt: unattended-run rules, the task, the inbox, the current
   state and the last 3 run summaries. The prompt goes in on stdin.
3. Starts the agent in the job's project directory, in its own process group:
   - **Claude:** `claude -p --output-format stream-json --json-schema <schema> --permission-mode dontAsk --allowedTools ...`
   - **Codex:** `codex exec --json --output-schema <file> -s read-only|workspace-write ...`
4. Reads the agent's structured answer `{status, summary, state, notify}`:
   - saves `state` as `state.md`;
   - clears the inbox notes the run saw, keeping any that arrived during the run;
   - writes the run record and the index line.
5. Notifies you (ntfy, and always `notifications.jsonl`) when the status is
   `failed`, `timeout`, `auth_failed`, `needs_attention` or `broken`, or when
   the agent set `notify`.

The agent never writes agentcron's files itself. That means Codex's
`workspace-write` sandbox works, and a run that crashes can't corrupt the
state.

**The daemon** (`agentcron daemon`):

- Rereads the job directories every 5s and checks schedules every second.
- Starts due runs as detached `agentcron run` processes, so they survive a
  daemon restart.
- Catch-up is set per job:
  - `once` (default): after downtime or sleep, one run covers all missed fires.
  - `skip`: missed fires are dropped. This includes a fire that waits more
    than 2 minutes for a free `max_concurrent` slot.
- A fire that comes due while the previous run is still going is skipped,
  like systemd timers.
- `max_concurrent` (default 2) caps how many runs happen at once.
- Pausing and then resuming a job doesn't catch up the fires missed while it
  was paused.

**Projects:**
- A job belongs to the project it was created in: the git repo's main
  checkout (worktrees map to the same project), or the directory itself.
- Runs start in that directory, so the agent sees the project's
  CLAUDE.md/AGENTS.md.
- Job directories are named `<basename>-<hash4>` after the project.
- `--global` jobs run in `jobs/_global/<name>/workspace`.

**Unattended safety:**
- `--permissions read` (default) and `edit` pre-approve a fixed set of tools.
  Anything else is denied, not prompted for, and the denial shows up as a
  warning on the run.
- `full` bypasses permissions and the sandbox entirely.
- Runs get `GIT_TERMINAL_PROMPT=0` and `ssh -o BatchMode=yes`, so credential
  prompts fail fast instead of hanging until the timeout.
- A run can't create, change or run *other* jobs (`AGENT_CRON_JOB` is set
  during runs).

## Install

```bash
go build -o ~/.local/bin/agentcron ./cmd/agentcron
agentcron init                 # records claude/codex paths + your shell env (PATH, SSH_AUTH_SOCK, ...)
$EDITOR ~/.agent-cron/config.yaml   # set notify.ntfy.topic for push notifications
agentcron notify test
agentcron install --linger     # systemd user service (Linux) / LaunchAgent (macOS); --dry-run to preview
agentcron skill install        # ~/.claude/skills/agentcron and ~/.agents/skills/agentcron
agentcron doctor
```

- **Linux:** without linger, jobs only run while you're logged in.
- **macOS:** the daemon runs as a LaunchAgent, which keeps it in your login
  session, where the Claude login in your Keychain is available.

## Commands

| | |
|---|---|
| `create <name> -s <cron> -p/-f ...` | create a job (see `agentcron create --help` for all options) |
| `update <job> [flags]` | change settings or prompt |
| `note <job> <msg>` | leave a message for the next run |
| `run <job> [--detach]` | run now |
| `pause` / `resume` / `delete` / `relink` | lifecycle |
| `edit <job> [--file prompt\|job\|state\|inbox]` | open in `$EDITOR` |
| `list [--all]` | jobs in this project + global (or all) |
| `show <job>` | health, recent runs, state, inbox, prompt, resume command |
| `digest [--since 24h]` | recent runs across all jobs, problems first |
| `logs <job> [--run ID] [--raw\|--stderr\|--prompt]` | condensed transcript of a run |
| `status [--brief]` | daemon status and jobs needing attention (`--brief` suits a SessionStart hook) |
| `daemon` / `install` / `uninstall` | scheduler |
| `init` / `doctor` / `notify test` / `skill install` | setup |

Every command accepts `--json`.

## Configuration notes

- **User-level hooks still fire in headless runs.** Claude runs load your
  user-level hooks and plugins, and every run pays their token cost. To skip
  them, set `claude.setting_sources: "project,local"` in `config.yaml`. That
  also drops your user `permissions.allow` rules. Alternatively, point
  `claude.settings` at a settings file used only for scheduled runs.
- **Codex `edit` jobs have no network by default.** Enable it per job with
  `--extra-arg=-c --extra-arg=sandbox_workspace_write.network_access=true`.
- **Retention.** Run logs are deleted after `retention.days` (30), keeping at
  most `retention.max_runs` (200) per job. `index.jsonl` is never pruned.

## Development

```bash
go test ./...
go vet ./...
```

The scheduling logic is in `internal/sched`: pure functions with table tests,
including daylight-saving transitions. A non-existent local time on a
spring-forward day is skipped.
