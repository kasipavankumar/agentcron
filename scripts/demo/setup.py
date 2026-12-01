#!/usr/bin/env python3
"""Build a throwaway agentcron home with a few weeks of realistic run history.

Used by demo.tape to record the README GIF. Nothing here touches your real
~/.agent-cron or spends tokens: jobs run scripts/demo/fake-claude.

    eval "$(python3 scripts/demo/setup.py)"     # prints export lines
    agentcron dash
    kill "$(cat "$DEMO_DIR/daemon.pid")"; rm -rf "$DEMO_DIR"

Run it from the repository root.
"""
import json
import os
import subprocess
import sys
import tempfile
from datetime import datetime, timedelta

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))


def ok(summary, cost=0.06):
    return {"status": "ok", "summary": summary, "cost": cost}


def nothing(summary, cost=0.02):
    return {"status": "nothing_to_do", "summary": summary, "cost": cost}


# name -> settings and the runs to replay (oldest first). The last entry's
# state and tools are what the dashboard shows for the job.
JOBS = {
    "pr-sweeper": {
        "project": "web-app", "every": 120,
        "args": ["-s", "@every 2h", "--model", "sonnet", "--permissions", "read",
                 "--allow", "Bash(gh pr list:*)", "--allow", "Bash(gh pr view:*)",
                 "-d", "Review new PRs and leave comments"],
        "runs": [
            ok("Reviewed #801, flagged a missing migration", 0.11),
            nothing("No new PRs since #801"),
            ok("Reviewed #804 and #805, left 2 comments", 0.09),
            nothing("No new PRs since #805"),
            ok("Reviewed #809, approved", 0.07),
            {"status": "failed", "summary": "gh timed out listing PRs", "cost": 0.03},
            ok("Reviewed #811 and #812, left 4 comments", 0.12),
            nothing("No new PRs since #812"),
            ok("Reviewed #815 and #817, left 3 comments", 0.09),
            nothing("No new PRs since #817"),
        ],
        # What the run started live in the recording returns.
        "live": ok("Reviewed #819, left 1 comment; skipped #812 (draft, per your note)", 0.08),
        "state": "# Reviewed PRs\n- #801 #804 #805 #809 #811 #812 #815 #817\n\n"
                 "# Open threads\n- #812: asked for a test on the retry path, waiting on author\n"
                 "- #817: suggested splitting the migration\n",
        "tools": [("gh pr list --state open --json number,title,updatedAt",
                   '[{"number":817,"title":"Add billing webhooks"},{"number":812,"title":"Retry failed syncs"}]')],
    },
    "dep-audit": {
        "project": "web-app", "every": 1440,
        "args": ["-s", "15 9 * * 1-5", "--model", "sonnet", "--timeout", "20m", "--budget", "1",
                 "-d", "Weekday dependency audit"],
        "runs": [ok("No new advisories; 3 minor updates available", 0.14)] * 8 + [
            nothing("Nothing new since yesterday", 0.05),
            {"status": "needs_attention", "cost": 0.16,
             "summary": "New high-severity advisory in a transitive dependency of the image pipeline",
             "notify": "dep-audit: high-severity advisory in the image pipeline's dependencies"},
        ],
        "state": "# Reported\n- 2026-11-24: 3 minor updates (eslint, vite, zod)\n"
                 "- today: high-severity advisory, image pipeline (transitive)\n\n"
                 "# Ignore\n- lodash: pinned on purpose (see inbox note from 11-20)\n",
        "tools": [("npm audit --json", '{"metadata":{"vulnerabilities":{"high":1,"moderate":0}}}')],
    },
    "e2e-flakes": {
        "project": "web-app", "every": 360,
        "args": ["-s", "0 */6 * * *", "--model", "haiku", "-d", "Track flaky end-to-end tests in CI"],
        "runs": [nothing("No CI runs since last check", 0.01), ok("checkout.spec flaked twice, added to list", 0.04)] * 5,
        "state": "# Flaky tests (failures / runs, last 7 days)\n- checkout.spec: 4/38\n- search.spec: 1/38\n",
        "tools": [("gh run list --workflow e2e --limit 20 --json conclusion", '[{"conclusion":"success"}]')],
    },
    "nightly-triage": {
        "project": "api", "every": 1440,
        "args": ["-s", "30 2 * * *", "--model", "sonnet", "--permissions", "read",
                 "-d", "Label and summarise new issues"],
        "runs": [ok("Triaged 4 new issues, 1 likely duplicate", 0.18), ok("Triaged 2 new issues", 0.1),
                 nothing("No new issues", 0.02)] * 3 + [ok("Triaged 3 new issues, labelled 1 as security", 0.15)],
        "state": "# Last issue seen\n#2291\n\n# Possible duplicates\n- #2287 looks like #2210 (rate limit on /export)\n",
        "tools": [("gh issue list --search 'created:>2026-11-30' --json number,title", '[{"number":2291,"title":"Export times out"}]')],
    },
    "changelog-draft": {
        "project": "api", "every": 10080, "pause": True,
        "args": ["-s", "0 16 * * 5", "--model", "haiku", "--permissions", "edit",
                 "-d", "Draft the weekly changelog from merged PRs"],
        "runs": [ok("Drafted changelog for week 46", 0.08), ok("Drafted changelog for week 47", 0.07)],
        "state": "# Last week drafted\nweek 47\n",
    },
    "morning-brief": {
        "global": True, "every": 1440,
        "args": ["-s", "0 7 * * *", "--model", "haiku", "-d", "Morning summary of CI, PRs and on-call"],
        "runs": [ok("2 PRs waiting on you, CI green, quiet on-call night", 0.04)] * 10,
        "state": "# Yesterday\n- CI green\n- 2 PRs waiting on review\n",
    },
}


def main():
    os.makedirs(os.path.join(REPO, "docs"), exist_ok=True)  # demo.tape writes docs/dash.gif
    demo = os.path.realpath(tempfile.mkdtemp(prefix="agentcron-demo-"))
    home = os.path.join(demo, "home")
    bindir = os.path.join(demo, "bin")
    os.makedirs(bindir)
    exe = os.path.join(bindir, "agentcron")
    subprocess.run(["go", "build", "-o", exe, "./cmd/agentcron"], cwd=REPO, check=True, stdout=sys.stderr)
    fake = os.path.join(REPO, "scripts", "demo", "fake-claude")

    os.makedirs(home)
    with open(os.path.join(home, "config.yaml"), "w") as f:
        json.dump({  # JSON is valid YAML
            "binaries": {"claude": fake},
            "env": {"PATH": os.environ["PATH"], "DEMO_DIR": demo},
            "default_runner": "claude",
        }, f, indent=2)

    script = {}
    for name, spec in JOBS.items():
        runs = [dict(r) for r in spec["runs"]]
        runs[-1]["state"] = spec["state"]
        runs[-1]["tools"] = spec.get("tools", [])
        if "live" in spec:
            runs.append(dict(spec["live"], tools=spec.get("tools", [])))
        for r in runs:
            r.setdefault("state", spec["state"])
        script[name] = runs
    with open(os.path.join(demo, "script.json"), "w") as f:
        json.dump(script, f)

    env = dict(os.environ, AGENTCRON_HOME=home, DEMO_DIR=demo, DEMO_SLEEP="0")
    env.pop("AGENT_CRON_JOB", None)

    def ac(*args, cwd=demo, check=True):
        subprocess.run([exe, *args], cwd=cwd, env=env, check=check,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    for name, spec in JOBS.items():
        if spec.get("global"):
            ac("create", name, "--global", *spec["args"], "-p", prompt_for(name))
        else:
            project = os.path.join(demo, "code", spec["project"])
            os.makedirs(project, exist_ok=True)
            ac("create", name, *spec["args"], "-p", prompt_for(name), cwd=project)
        for _ in spec["runs"]:
            ac("run", name, check=False)  # exits 1 for failed / needs_attention runs
        if spec.get("pause"):
            ac("pause", name)

    backdate(home)
    ac("note", "dep-audit", "lodash is pinned on purpose, don't flag it")

    # A daemon so the dashboard shows it running. Job anchors are "now", so
    # nothing fires during the recording.
    log = open(os.path.join(demo, "daemon.out"), "w")
    d = subprocess.Popen([exe, "daemon"], env=env, stdout=log, stderr=log, start_new_session=True)
    with open(os.path.join(demo, "daemon.pid"), "w") as f:
        f.write(str(d.pid))

    print(f"export DEMO_DIR='{demo}' AGENTCRON_HOME='{home}' PATH='{bindir}':\"$PATH\" DEMO_SLEEP=6")


def prompt_for(name):
    return {
        "pr-sweeper": "Review open PRs updated since your last run. Leave concise review comments on real problems only. Track reviewed PRs in your state.",
        "dep-audit": "Check package.json for outdated or vulnerable dependencies. Only report findings you haven't reported before. Notify me if anything is high severity.",
        "e2e-flakes": "Look at the last day of e2e CI runs and keep a running tally of flaky tests in your state.",
        "nightly-triage": "Label new issues, link likely duplicates, and summarise anything that looks like a security report.",
        "changelog-draft": "Draft this week's changelog from merged PRs into CHANGELOG.draft.md.",
        "morning-brief": "Summarise what needs my attention this morning: PRs waiting on me, CI status, on-call pages.",
    }[name]


def backdate(home):
    """Spread each job's runs back in time at its schedule's interval."""
    now = datetime.now().astimezone()
    jobs_dir = os.path.join(home, "jobs")
    for slug in os.listdir(jobs_dir):
        for name in os.listdir(os.path.join(jobs_dir, slug)):
            runs_dir = os.path.join(jobs_dir, slug, name, "runs")
            index = os.path.join(runs_dir, "index.jsonl")
            if not os.path.exists(index):
                continue
            every = timedelta(minutes=JOBS[name]["every"])
            recs = [json.loads(l) for l in open(index) if l.strip()]
            out = []
            for i, r in enumerate(recs):
                start = now - every * (len(recs) - i) + timedelta(minutes=37)
                if start > now - timedelta(minutes=20):
                    start = now - timedelta(minutes=20)
                dur = 40 + (i * 37) % 200
                r["started_at"] = r["scheduled_for"] = start.isoformat()
                r["finished_at"] = (start + timedelta(seconds=dur)).isoformat()
                r["duration_sec"] = float(dur)
                r["trigger"] = "schedule"
                # Rename the run's files to an ID matching its new start time.
                old, new = r["run_id"], start.strftime("%Y%m%d-%H%M%S")
                for fn in os.listdir(runs_dir):
                    if fn.startswith(old + "."):
                        os.rename(os.path.join(runs_dir, fn), os.path.join(runs_dir, new + fn[len(old):]))
                r["run_id"] = new
                out.append(r)
                with open(os.path.join(runs_dir, new + ".json"), "w") as f:
                    json.dump(r, f, indent=2)
            with open(index, "w") as f:
                f.writelines(json.dumps(r) + "\n" for r in out)


if __name__ == "__main__":
    main()
