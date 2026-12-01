---
name: agentcron
description: Create, inspect and steer durable scheduled agent jobs with the `agentcron` CLI. Each run starts a fresh headless Claude Code or Codex agent with the job's prompt, its saved state and inbox messages, so jobs keep going after this session ends. Use when the user wants something to run on a schedule or recurring basis beyond this session ("every morning", "check X every 2 hours", "keep an eye on", "remind me weekly"); asks how a scheduled job is doing, what jobs ran overnight, or why a run did something; wants to tell a job something for its next run; wants to pause, change or delete a job; or wants to move session-scoped /loop or cron tasks to something durable.
---

# agentcron: durable scheduled agent jobs

`agentcron` runs agent jobs on cron schedules, independently of any agent
session. A daemon fires each job on its schedule. Every run is a fresh
`claude -p` or `codex exec` process that gets:

- the job's **prompt** (`prompt.md`, the task, written once),
- its **state** (`state.md`, the agent's memory, which every run rewrites),
- its **inbox** (`inbox.md`, messages from the user, cleared after a run consumes them),
- a summary of the last few runs.

The run ends with a structured answer (`status`, `summary`, `state`, `notify`).
agentcron saves `state` as the new `state.md`, records the run, and pushes a
notification when the run fails, needs attention, or the agent asks for one.

Jobs belong to a **project**: the git repo (main checkout) or directory where
they were created. Runs start in that directory, so they pick up its
CLAUDE.md/AGENTS.md. **Global** jobs (`--global`) run in their own workspace
directory.

Always pass `--json` when you need to read output programmatically. Job
references can be a bare name (resolved against the current project, then
global jobs, then any unique match) or a full ID such as `web-3f2a/dep-audit`.

## Checking on jobs (most common)

| User asks | Run |
|---|---|
| "How's the X job doing?" | `agentcron show X --json` |
| "What did my jobs do overnight / today?" | `agentcron digest --since 12h --json` |
| "Anything broken?" | `agentcron status --json` |
| "What jobs do I have?" | `agentcron list --all --json` |
| "Why did X do Y last run?" | `agentcron logs X -n 80`, then read the transcript |

`show --json` returns health (`last_10`, `ok_streak`, 7-day runs, cost and
failures), `recent_runs` with one-line summaries, the current `state`, pending
`inbox`, `prompt`, `attention` (problems), `next_run` and file paths. Answer
from that; open logs only when the user wants detail. Run statuses: `ok`,
`nothing_to_do`, `needs_attention`, `failed`, `timeout`, `auth_failed`,
`broken` (project missing or job invalid).

For a live overview, the user can run `agentcron dash` in their own terminal.
It's a full-screen dashboard of every job with run, pause, note and transcript
keys. It needs an interactive terminal, so suggest it rather than running it
yourself.

To dig into one run interactively, give the user the run's `resume_command`
(`claude --resume <id>` or `codex resume <id>`, from the job's working
directory). That reopens the exact session so they can ask it why.

## Steering a job

- **One-off instructions for the next run:** `agentcron note X "lodash is pinned on purpose, don't upgrade it"`.
  The next run reads it, folds anything lasting into its state, and the inbox is cleared.
  Prefer this to editing `state.md`, which belongs to the agent.
- **Permanent change to the task:** `agentcron update X --prompt-file new.md` (or `--prompt "..."`).
- **Settings:** `agentcron update X --schedule "0 10 * * 1-5" --model opus --timeout 1h --budget 2`.
- **Run now:** `agentcron run X --detach`, then `agentcron show X`. A foreground
  `agentcron run X` blocks until the agent finishes, which can exceed your
  shell tool's timeout.
- **Pause / resume / delete:** `agentcron pause X`, `agentcron resume X`, `agentcron delete X --yes`.
  Confirm with the user before deleting: it removes state and history.

## Creating a job

1. **Agree the details with the user** before creating: what it does, schedule,
   project or global, runner and model, and permissions. Never pick `edit` or
   `full` permissions without the user's explicit agreement.
2. **Write the prompt as a standing order** for an agent that has no memory
   except its state and nobody to ask. Include:
   - the goal, and what "done" or "nothing to do" looks like for a run;
   - exactly what to check and how (commands, URLs, files);
   - what to keep in state (e.g. "IDs of PRs already reviewed", "last commit seen");
   - when to notify the user and when to stay quiet;
   - what it must never do (push to main, send emails, delete things).

   Don't describe the output format or state mechanics; agentcron adds those instructions itself.
3. **Create it**, passing the prompt via a file or stdin for anything longer than a sentence:

```bash
agentcron create dep-audit \
  --schedule "15 9 * * 1-5" \
  --description "Weekday dependency audit" \
  --model sonnet --permissions read --timeout 20m --budget 1 \
  --prompt-file - <<'EOF'
Check this repo for outdated or vulnerable npm dependencies...
EOF
```

4. **Test it once:** `agentcron run dep-audit --detach`, then `agentcron show dep-audit --json`.
   Check the summary and state look right before leaving it to the schedule.
5. If `status` or `create` mentions the daemon isn't running, tell the user to
   run `agentcron install` (it sets up a systemd user service or a launchd agent).

### Options

| Flag | Default | Notes |
|---|---|---|
| `--schedule` | required | 5-field cron in local time (`"*/30 9-17 * * 1-5"`) or `@hourly`, `@daily`, `@weekly`, `"@every 2h"` |
| `--tz` | local | IANA zone for the schedule |
| `--runner` | claude | `claude` or `codex` |
| `--model` | agent default | e.g. `haiku`/`sonnet`/`opus`; a codex model name |
| `--permissions` | read | see below |
| `--allow` | | extra Claude tools for read/edit, e.g. `"Bash(gh pr list:*)"`, `"mcp__github__*"` |
| `--timeout` | 30m | the run is killed after this |
| `--budget` | none | max USD per run (Claude only) |
| `--catchup` | once | after downtime or sleep: `once` runs once for all missed fires, `skip` waits for the next fire |
| `--mcp` | inherit | `job-only` loads only the job's `mcp.json` |
| `--env KEY=VAL` | | extra environment for runs |
| `--extra-arg` | | raw argument passed to the agent CLI |
| `--global` / `--project DIR` | current project | where the job belongs and runs |
| `--paused` | | `create` only: create the job paused; start it later with `resume` |

### Permissions

Runs are unattended, so nothing can be approved during a run. Anything not
allowed in advance is denied, the agent has to work around it, and the run gets
a "tool call(s) were denied" warning.

- `read`: Claude may use Read/Glob/Grep/WebFetch/WebSearch, plus shell commands
  Claude Code treats as read-only. Codex runs in the `read-only` sandbox.
- `edit`: adds Edit/Write (Claude); `workspace-write` sandbox (Codex), with
  **network off** unless you add `--extra-arg=-c --extra-arg=sandbox_workspace_write.network_access=true`.
- `full`: no permission checks and no sandbox. Use only for trusted jobs, with the user's agreement.

For Claude jobs that need specific commands, prefer `read` or `edit` plus a
narrow `--allow`, e.g. `--allow "Bash(gh pr list:*)" --allow "Bash(gh pr view:*)"`.
User and project `permissions.allow` rules in Claude settings apply as well.

## Migrating session-scoped tasks

To make `/loop` or session cron tasks durable: list them (CronList), and for
each, agree with the user on the schedule, project and permissions. Rewrite the
prompt as a standing order (see above), since it will no longer see this
conversation. Create the job, test it with `run --detach`, then delete the
session task (CronDelete).

## Inside a scheduled run

When `AGENT_CRON_JOB` is set, you *are* a scheduled run. Don't create, update,
run or delete jobs; agentcron refuses. You may run `agentcron pause $AGENT_CRON_JOB`
if the job's work is permanently finished, and say so in your summary. Don't
edit `state.md` or `inbox.md` directly: your final structured answer is saved.

## Troubleshooting

- `auth_failed`: the agent CLI is logged out. The user must run `claude` /
  `codex login` interactively.
- `broken` with a missing project: `agentcron relink X /new/path`.
- Timeouts: raise `--timeout`, or narrow the task.
- Nothing fires: check `agentcron status` (is the daemon running?) and `agentcron doctor`.
- Files: `~/.agent-cron/` (`$AGENTCRON_HOME`): `config.yaml`, `jobs/<project>/<name>/`,
  `notifications.jsonl`, `runner.log`. Push notifications need `notify.ntfy.topic`
  set in `config.yaml`; test with `agentcron notify test`.
