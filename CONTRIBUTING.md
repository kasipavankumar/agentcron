# Contributing

Thanks for helping improve agentcron. Bug reports, fixes and new agent
adapters are all welcome.

## Development setup

You need Go 1.24.2 or newer. To try real runs, you also need the `claude`
and/or `codex` CLI, logged in.

```bash
git clone https://github.com/kasipavankumar/agentcron
cd agentcron
go build -o agentcron ./cmd/agentcron
go test ./...
```

Point `AGENTCRON_HOME` at a scratch directory while you experiment, so you
don't touch your real jobs:

```bash
export AGENTCRON_HOME=$(mktemp -d)
./agentcron init
./agentcron create hello --global -s @daily --model haiku -p "Say hi. Use no tools."
./agentcron run hello
```

To see the dashboard against your scratch jobs, run `./agentcron dash`.
The model is unit-tested by feeding it messages and checking `View()`
(`internal/tui/tui_test.go`). To re-record the README's dashboard GIF, run
`vhs scripts/demo/demo.tape` from the repository root. It uses a throwaway
home with a fake `claude` (`scripts/demo/`), so it costs nothing.

To test the daemon without spending tokens, set `binaries.claude` in
`$AGENTCRON_HOME/config.yaml` to a script that reads stdin and prints a
`result` event. `internal/runner/testdata/claude-ok.jsonl` shows the
expected shape.

## Code layout

| Package | What it does |
|---|---|
| `cmd/agentcron` | entry point |
| `internal/cli` | cobra commands and output formatting |
| `internal/view` | job and run summaries shared by the CLI's list/show/status/digest and the dashboard; its JSON shapes are the `--json` output |
| `internal/tui` | `agentcron dash` (Bubble Tea) |
| `internal/job` | job definition, on-disk layout, project detection, inbox |
| `internal/sched` | cron parsing and the fire / catch-up decision (pure, table-tested) |
| `internal/daemon` | the scheduler loop |
| `internal/runner` | one run: prompt, agent process, output parsing, state, records |
| `internal/notify` | ntfy + notification log |
| `internal/service` | systemd / launchd unit generation |
| `skill/agentcron/SKILL.md` | the agent skill, embedded in the binary |

Some rules the code relies on:

- Every file under a job directory has a single writer (see the package
  comment in `internal/job/job.go`), and every write is atomic: temp file,
  then rename.
- Scheduled runs are separate processes in their own session, so they
  survive daemon restarts.

## Pull requests

- Run `gofmt`, `go vet ./...` and `go test ./...` before pushing. CI runs
  them on Linux and macOS.
- Add tests for scheduling or parsing changes. Agent CLI output formats
  change between versions, so a captured fixture in `internal/runner/testdata`
  is worth a lot.
- If you change commands or flags, update `README.md` and
  `skill/agentcron/SKILL.md` to match.

## Releasing (maintainers)

Publish a GitHub release with a new `vX.Y.Z` tag, either in the web UI or
with:

```bash
gh release create v0.1.0 --generate-notes
```

The Release workflow runs GoReleaser and attaches Linux and macOS archives
(amd64 and arm64) plus `checksums.txt` to the release.
