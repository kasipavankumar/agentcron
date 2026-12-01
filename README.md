# agentcron

[![CI](https://github.com/kasipavankumar/agentcron/actions/workflows/ci.yml/badge.svg)](https://github.com/kasipavankumar/agentcron/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/kasipavankumar/agentcron)](https://github.com/kasipavankumar/agentcron/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Scheduled jobs for AI coding agents that outlive your agent sessions.**

Cron jobs and `/loop` tasks created inside a Claude Code session stop when
the session ends. agentcron moves them into a small daemon. Every run starts
a **fresh** headless agent ([Claude Code](https://code.claude.com) or
[Codex](https://github.com/openai/codex)). The agent gets the job's prompt
and the **state it saved last time**, so each run picks up where the
previous one stopped.

![agentcron dash: every job's status, countdown, recent runs and state, with a note left for the next run and a run started from the dashboard](docs/dash.gif)

```console
$ agentcron create pr-sweeper --schedule "@every 2h" --model sonnet --prompt-file task.md
Created web-3f2a/pr-sweeper
  next run:    Mon 16:00 (in 1h12m)

$ agentcron note pr-sweeper "ignore PR #812, it's a draft"     # read by the next run

$ agentcron show pr-sweeper
  health:      ✓✓✓✓✓✗✓✓✓✓  4 ok in a row, 31 runs / $2.14 / 1 failed in 7d
Recent runs:
  ✓ 2026-10-05 14:00  ok              Reviewed #815 and #817, left 3 comments  $0.09
  · 2026-10-05 12:00  nothing_to_do   No new PRs since #814  $0.02
  ...
```

> agentcron is young (v0.x). It's tested on Linux; macOS support is
> implemented but has had less testing. Expect rough edges, and please
> [open an issue](https://github.com/kasipavankumar/agentcron/issues) when you hit one.

## Features

- **Survives sessions, logouts and reboots.** A small daemon runs as a
  systemd user service on Linux or a launchd agent on macOS. Runs are
  detached processes, so restarting the daemon doesn't kill them.
- **Memory between runs.** Each job has a `state.md` that the agent rewrites
  at the end of every run. It's plain Markdown you can read and edit.
- **An inbox.** `agentcron note <job> "..."` leaves a message for the next
  run, which is cleared once a run has consumed it.
- **Claude Code and Codex.** Pick the runner and model for each job. Both are
  driven headlessly, and both must end with the same structured answer.
- **Built for unattended runs:**
  - a permission profile for each job (`read` / `edit` / `full`)
  - timeouts and per-run budgets
  - git and ssh never sit waiting for a password
  - a scheduled run can't create or change other jobs
- **Notifications** through [ntfy](https://ntfy.sh) when a run fails, times
  out, gets logged out, or needs attention, or when the agent decides you
  should know something.
- **Projects.** Jobs belong to the repo they were created in. Runs start
  there, so the agent sees that repo's `CLAUDE.md` / `AGENTS.md`.
- **Handles downtime sensibly.** After sleep or a reboot, missed fires either
  catch up with a single run or are skipped (your choice). A fire that comes
  due while the previous run is still going is skipped.
- **An agent skill.** Ask Claude Code or Codex "how's the dep-audit job
  doing?" or "check my PRs every morning", and it drives the CLI for you.
- **A live terminal dashboard.** `agentcron dash` shows every job: status,
  countdown to the next run, recent health, run history and state. You can
  run, pause, resume or leave a note without leaving it.
- **No database.** Everything is plain files under `~/.agent-cron`. Every
  command has a `--json` output mode.

## Install

**Let your agent do it.** Paste this into Claude Code or Codex:

```text
Install and set up agentcron on this machine by following the Install and Quick start sections of https://raw.githubusercontent.com/kasipavankumar/agentcron/main/README.md. Ask me before enabling linger or push notifications. Finish by running `agentcron doctor` and tell me anything I still need to do myself.
```

Or do it by hand:

**Prebuilt binary** (Linux and macOS, amd64 and arm64), from
[Releases](https://github.com/kasipavankumar/agentcron/releases):

```bash
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
VERSION=$(curl -fsSL https://api.github.com/repos/kasipavankumar/agentcron/releases/latest | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
mkdir -p ~/.local/bin
curl -fsSL "https://github.com/kasipavankumar/agentcron/releases/download/v${VERSION}/agentcron_${VERSION}_${OS}_${ARCH}.tar.gz" \
  | tar -xz -C ~/.local/bin agentcron
```

Make sure `~/.local/bin` is on your `PATH`. Each release also has a
`checksums.txt` if you want to verify the download.

**With Go** (1.24.2+):

```bash
go install github.com/kasipavankumar/agentcron/cmd/agentcron@latest
```

Keep the binary where it is once installed: `agentcron install` writes its
path into the service definition. To move it later, run `agentcron install`
again from the new location.

You also need [Claude Code](https://code.claude.com) and/or
[Codex](https://github.com/openai/codex) installed and logged in.

## Quick start

```bash
agentcron init                # records claude/codex paths and your shell env (PATH, SSH_AUTH_SOCK, ...)
agentcron install --linger    # start the daemon as a user service; --dry-run to preview
agentcron skill install       # teach Claude Code / Codex to use agentcron
agentcron doctor              # check everything is wired up
```

`--linger` (Linux) runs `loginctl enable-linger` so jobs keep running while
you're logged out. Leave it off if you only want jobs while you're logged in.

Create a job from inside a project:

```bash
cd ~/code/my-app
agentcron create dep-audit \
  --schedule "15 9 * * 1-5" \
  --description "Weekday dependency audit" \
  --model sonnet --timeout 20m --budget 1 \
  --prompt "Check package.json for outdated or vulnerable dependencies. Track what you've already reported in your state and only report new findings. Notify me if anything is critical."

agentcron run dep-audit       # try it once now
agentcron show dep-audit      # health, recent runs, state, inbox, prompt
agentcron dash                # live dashboard of every job
```

Or ask your agent, once the skill is installed:

> *"Every weekday at 9, check this repo for outdated dependencies and only tell me about new ones."*
>
> *"How did my jobs do overnight?"*
>
> *"Tell the dep-audit job that lodash is pinned on purpose."*

### Push notifications

Set a hard-to-guess ntfy topic in `~/.agent-cron/config.yaml`, subscribe to
it in the [ntfy app](https://ntfy.sh), and test it:

```yaml
notify:
  ntfy:
    server: https://ntfy.sh   # or your self-hosted server
    topic: agentcron-k3v9q2x7
```

```bash
agentcron notify test
```

Every notification is also appended to `~/.agent-cron/notifications.jsonl`.

## How it works

```
                 ┌──────────── agentcron daemon (systemd / launchd) ────────────┐
                 │  every second: is any enabled job due?  →  spawn a run       │
                 └──────────────────────────────┬───────────────────────────────┘
                                                │ detached `agentcron run <job>`
                                                ▼
  prompt.md ─┐                     ┌───────────────────────────┐
  state.md  ─┼─► assembled prompt ─►  claude -p / codex exec   │──► structured answer
  inbox.md  ─┤     (stdin)         │  cwd = project directory   │    {status, summary,
  last runs ─┘                     └───────────────────────────┘     state, notify}
                                                                          │
         state.md ◄── new state        runs/index.jsonl ◄── run record    │
         inbox.md ◄── consumed notes cleared    ntfy ◄── if it needs you ◄┘
```

### A run, step by step

1. **Lock.** The run takes the job's lock file. If another run of the same
   job holds it, this run is skipped.
2. **Prompt.** It builds one prompt and sends it on stdin. The prompt has:
   - rules for unattended runs ("don't wait for input", "if blocked, report
     `needs_attention` instead of guessing")
   - the task, the inbox, the current state, and the last three run summaries
3. **Agent.** It starts the agent in the job's project directory, in its own
   process group:
   - **Claude Code:** `claude -p --output-format stream-json --json-schema … --permission-mode dontAsk --allowedTools …`
   - **Codex:** `codex exec --json --output-schema … --sandbox read-only|workspace-write …`
   - On timeout, the whole process group gets `SIGTERM`, then `SIGKILL`.
4. **Answer.** The agent must finish with a structured answer:
   `{status, summary, state, notify}`.
5. **Save.** agentcron writes the new `state.md`, clears the inbox notes the
   run saw (notes that arrived mid-run are kept), and records the run.

The agent never writes agentcron's files itself. That keeps Codex's sandbox
usable, and a crashed run can't corrupt the state.

### On disk

```
~/.agent-cron/                       ($AGENTCRON_HOME)
  config.yaml                        agent binaries, env, notifications, retention
  jobs/<project>-<hash>/<name>/      or jobs/_global/<name>/ for global jobs
    job.yaml       schedule, runner, model, permissions, timeout, ...   written by the CLI
    prompt.md      the task                                             written by you
    state.md       the agent's memory, replaced after every run         written by the runner
    inbox.md       notes for the next run                               CLI appends, runner clears
    sched.json     last scheduled fire                                  written by the daemon
    runs/index.jsonl                 one line per run: status, summary, cost, session id
    runs/<id>.{json,log,err,prompt.md}   full record, agent transcript, stderr, exact prompt
  notifications.jsonl  daemon.json  runner.log
```

Every file has a single writer, and every write is atomic (temp file, then
rename). Old run logs are pruned after 30 days or 200 runs, but
`index.jsonl` is never pruned.

## Using it

### Commands

| Command | Description |
|---|---|
| `create <name> -s <cron> -p <text> \| -f <file>` | Create a job in the current project (`--global`, `--project DIR`) |
| `update <job> [flags]` | Change settings or the prompt |
| `note <job> <message>` | Leave a message for the next run |
| `run <job> [--detach]` | Run now |
| `pause` / `resume` / `delete` | Lifecycle (`resume` doesn't catch up fires missed while paused) |
| `edit <job> [--file prompt\|job\|state\|inbox]` | Open in `$EDITOR` |
| `relink <job> <dir>` | Point a job at a project that moved |
| `list [--all]` | Jobs in this project + global jobs (or every project) |
| `show <job>` | Health, recent runs, state, inbox, prompt, resume command |
| `digest [--since 24h]` | Recent runs across all jobs, problems first |
| `logs <job> [--run ID] [--raw\|--stderr\|--prompt]` | Condensed transcript of a run |
| `dash` | Live terminal dashboard of every job (see below) |
| `status [--brief]` | Daemon status and jobs that need attention |
| `init` / `install` / `uninstall` / `daemon` | Setup and the scheduler |
| `doctor` / `notify test` / `skill install` / `version` | Diagnostics, integrations and version info |

Every command accepts `--json`. Job references can be a bare name or a full
ID like `web-3f2a/pr-sweeper`. A bare name is looked up in the current
project, then in global jobs, then in any other project where the name is
unique.

### Job options

| Flag | Default | |
|---|---|---|
| `--schedule`, `-s` | required | 5-field cron in local time, or `@hourly`, `@daily`, `@weekly`, `"@every 2h"` |
| `--tz` | local | IANA timezone for the schedule |
| `--runner` | `default_runner` in config (`claude`) | `claude` or `codex` |
| `--model` | agent default | e.g. `haiku`, `sonnet`, `opus`, or a Codex model |
| `--permissions` | `read` | `read`, `edit` or `full` (see below) |
| `--allow` | | Extra pre-approved Claude tools, e.g. `"Bash(gh pr list:*)"` |
| `--timeout` | `30m` | The run is killed after this |
| `--budget` | | Max USD per run (Claude only) |
| `--catchup` | `once` | After downtime: `once` runs once for all missed fires; `skip` waits for the next fire |
| `--mcp` | `inherit` | `job-only` loads only the job's `mcp.json` |
| `--env KEY=VALUE` | | Extra environment for runs |
| `--extra-arg` | | Raw argument passed to the agent CLI |
| `--paused` | | Create the job paused (`create` only); start it with `agentcron resume` |

### Permissions

Scheduled runs are unattended, so nothing can be approved mid-run. Anything
not allowed up front is denied, and the run is flagged with a "tool call(s)
were denied" warning so you can widen the profile.

| Profile | Claude Code | Codex |
|---|---|---|
| `read` | `dontAsk` mode with Read, Glob, Grep, WebFetch, WebSearch (+ shell commands Claude Code treats as read-only) | `--sandbox read-only` |
| `edit` | `read` + Edit, Write | `--sandbox workspace-write` (network off by default) |
| `full` | `--dangerously-skip-permissions` | `--dangerously-bypass-approvals-and-sandbox` |

For Claude jobs, the safest way to grant more is a narrow `--allow`, for
example `--allow "Bash(gh pr view:*)"`. Allow rules in your Claude settings
also apply.

### Dashboard

`agentcron dash` opens a full-screen view of every job, refreshed every
2 seconds:

- Jobs with problems are listed first.
- Each row shows the last run, a countdown to the next one, and the last 10
  results.
- Below the table, a detail pane shows the selected job's recent runs, state
  and pending notes.

| Key | |
|---|---|
| `↑` `↓` / `j` `k` | Select a job |
| `enter` | Transcript of the last run |
| `s` / `i` | Full state / prompt and inbox |
| `r` | Run now (in the background) |
| `p` | Pause or resume |
| `n` | Leave a note for the next run |
| `/` | Filter by job, project or status (`esc` clears) |
| `q` | Quit |

Actions call the same `agentcron` subcommands you would type, so they behave
exactly like the CLI.

### Checking on jobs from an agent session

The skill (`agentcron skill install`) teaches Claude Code and Codex to answer
questions like these by running `agentcron show --json`, `digest` or `logs`:

- *"How's the nightly-triage job doing?"*
- *"What ran overnight?"*
- *"Why did the last run skip PR #812?"*

Every run's session is kept. `agentcron show` prints a `resume_command`
(`claude --resume <id>` or `codex resume <id>`), so you can reopen the exact
run and ask it why it did something.

To get a heads-up when a session starts, add
`agentcron status --project . --brief` as a SessionStart hook. It prints one
line when something needs attention, and nothing otherwise.

## Configuration

`~/.agent-cron/config.yaml` is created by `agentcron init`. The comments in
the file explain each setting. Highlights:

| Setting | Default | |
|---|---|---|
| `binaries.claude`, `binaries.codex` | detected at init | Absolute paths; service managers start with a minimal `PATH` |
| `env` | captured at init | Environment for every run (`PATH`, `SSH_AUTH_SOCK`, ...); add tokens like `GH_TOKEN` here |
| `default_runner` | `claude` | Runner for jobs created without `--runner` |
| `max_concurrent` | `2` | Max simultaneous runs |
| `state_max_chars` | `8000` | Agents are asked to keep `state.md` under this |
| `retention.days`, `retention.max_runs` | `30`, `200` | Run log pruning per job |
| `notify.on` | failures + `needs_attention` | Statuses that notify |
| `notify.ntfy.*` | | `server`, `topic`, `token` |
| `claude.setting_sources` | | e.g. `"project,local"` to skip user-level hooks/plugins in runs |
| `claude.settings` | | A settings file used only for scheduled runs |

> **Tip:** your user-level Claude Code hooks and plugins run in headless runs
> too, and every run pays their token cost. A small dedicated
> `claude.settings` file, or `setting_sources: "project,local"`, keeps
> scheduled runs lean. Note that `project,local` also drops your user
> `permissions.allow` rules.

## Troubleshooting

Start with `agentcron doctor`. It checks the agent binaries and logins, the
daemon, linger and notifications.

| Symptom | What to do |
|---|---|
| Nothing fires | `agentcron status` shows whether the daemon is running; if not, run `agentcron install`. Check the job isn't paused, and remember a sleeping machine can't run jobs. |
| `auth_failed` | The agent CLI is logged out. Run `claude` (then `/login`) or `codex login` in a terminal. |
| `broken`, project missing | The project directory moved or was deleted. `agentcron relink <job> <new-dir>` |
| `timeout` | Raise `--timeout` with `agentcron update`, or narrow the task. |
| "tool call(s) were denied" warning | The permission profile blocked something. Add a narrow `--allow` (Claude) or move to a wider profile. |
| `git`, `gh` or `ssh` fail in runs but work in your shell | Runs only get the environment in `config.yaml`'s `env`. Add the missing variable (e.g. `GH_TOKEN`) there; the next run picks it up. |
| A run did something odd | `agentcron logs <job>` for the transcript, `--stderr` for the agent's errors, `--prompt` for exactly what it was told. Or reopen the session with the `resume_command` from `agentcron show`. |

Logs from the daemon itself are in `journalctl --user -u agentcron` on Linux
and `~/.agent-cron/daemon.log` on macOS. Problems starting runs go to
`~/.agent-cron/runner.log`.

## Upgrading

Replace the binary (same commands as [Install](#install)), then restart the
daemon so it runs the new version:

```bash
systemctl --user restart agentcron    # Linux
agentcron install                     # macOS: reloads the LaunchAgent
agentcron skill install               # refresh the skill for your agents
```

Runs in progress aren't interrupted by the restart.

## Uninstalling

```bash
agentcron uninstall                    # stop the daemon and remove the service (jobs are kept)
rm -rf ~/.agent-cron                   # delete all jobs, state and run history
rm -rf ~/.claude/skills/agentcron ~/.agents/skills/agentcron
loginctl disable-linger "$USER"        # Linux, only if you used --linger and nothing else needs it
rm "$(command -v agentcron)"
```

## Compared to the built-in options

| | Session cron / `/loop` | Claude Code cloud routines | agentcron |
|---|---|---|---|
| Survives the session ending | No (and recurring tasks expire after 7 days) | Yes | Yes |
| Runs on | Your machine | Anthropic's cloud (fresh clone) | Your machine |
| Local files, tools, MCP servers | Yes | No | Yes |
| Memory between runs | The conversation | You build it | `state.md` + inbox |
| Codex support | No | No | Yes |
| Minimum interval | 1 minute | 1 hour | 1 minute |

## Platform support

- **Linux:** systemd user service. Use `--linger` to run while logged out.
- **macOS:** LaunchAgent in your login session (rather than a system
  LaunchDaemon), so runs use the same logins as your terminal. Less tested
  than Linux; reports welcome.
- **Windows:** not supported yet.

A sleeping machine can't run jobs. With `--catchup once`, missed fires run
once on wake.

## Security

Scheduled runs act with your credentials and without supervision. Treat job
prompts like scripts you've scheduled in cron:

- Use the narrowest permission profile that works, and set `--timeout` and
  `--budget`.
- Jobs only come from `agentcron create`. Nothing is picked up from
  repositories automatically, so cloning a repo can't schedule agents.
- A scheduled run can't create, change or start other jobs.

Please report vulnerabilities privately through
[GitHub security advisories](https://github.com/kasipavankumar/agentcron/security/advisories/new).
See [SECURITY.md](SECURITY.md) for what's in scope.

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md)
for the development setup, code layout and release process.

## License

[MIT](LICENSE)
