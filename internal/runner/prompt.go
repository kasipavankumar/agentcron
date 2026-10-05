package runner

import (
	"fmt"
	"strings"
	"time"

	"github.com/kasipavankumar/agentcron/internal/job"
)

// OutputSchema is the JSON Schema both agents must answer with. It is strict
// (every field required, no extras) because Codex's structured output
// requires that.
const OutputSchema = `{"type":"object","properties":{` +
	`"status":{"type":"string","enum":["ok","nothing_to_do","needs_attention","failed"],"description":"Outcome of this run."},` +
	`"summary":{"type":"string","description":"One line describing what this run did."},` +
	`"state":{"type":"string","description":"Complete new contents of the job's memory file (Markdown). Replaces the previous state."},` +
	`"notify":{"type":"string","description":"Short message to push to the user, or empty string."}` +
	`},"required":["status","summary","state","notify"],"additionalProperties":false}`

// AgentOutput is the structured answer.
type AgentOutput struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
	State   string `json:"state"`
	Notify  string `json:"notify"`
}

type promptInput struct {
	Job           *job.Job
	RunNumber     int
	Trigger       string
	Now           time.Time
	Task          string
	State         string
	Inbox         string
	History       []Record
	StateMaxChars int
}

func buildPrompt(in promptInput) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }

	w("# Scheduled agent run\n\n")
	w("You are running unattended as a scheduled job managed by agentcron. No human is watching this run: nobody can answer questions or approve actions.\n\n")
	w("- Job: %s", in.Job.ID)
	if in.Job.Description != "" {
		w(" (%s)", in.Job.Description)
	}
	w("\n- Run: #%d, trigger: %s, started %s\n", in.RunNumber, in.Trigger, in.Now.Format("Mon 2006-01-02 15:04 MST"))
	if n := len(in.History); n > 0 {
		last := in.History[n-1]
		w("- Previous run: %s, %s: %s\n", last.StartedAt.Local().Format("2006-01-02 15:04"), last.Status, oneLine(last.Summary, last.Error))
	} else {
		w("- Previous run: none, this is the first run\n")
	}
	w("- Working directory: %s\n\n", in.Job.WorkDir())

	w("## Rules for this run\n\n")
	w("1. Finish everything within this run. Don't start background processes or anything that must outlive this run. If something needs checking later, record it in your state and a future run will check it.\n")
	w("2. If you are blocked, lack a permission, or are unsure whether an action is safe, don't guess. Record what is blocking you in your state, set status to \"needs_attention\", and stop.\n")
	w("3. If there is nothing to do this time, set status to \"nothing_to_do\".\n")
	w("4. Don't edit agentcron's own files (state.md, inbox.md, runs/). Your state is saved from your final answer.\n\n")

	w("## Your final answer\n\n")
	w("End the run with a final answer matching the provided JSON schema:\n\n")
	w("- status: \"ok\", \"nothing_to_do\", \"needs_attention\" or \"failed\".\n")
	w("- summary: one line describing what this run did. It is shown in the run history.\n")
	w("- state: the COMPLETE new contents of your memory file, in Markdown. It replaces the current state entirely, so carry forward everything the next run needs: progress, open items, what's already done (so it isn't repeated), and any user instructions from the inbox that still apply. Summarise rather than append, and keep it under %d characters.\n", in.StateMaxChars)
	w("- notify: a short message to push to the user's phone, or \"\" if nothing warrants interrupting them. Use it sparingly. Failures and needs_attention already notify the user automatically.\n\n")

	w("## Task\n\n%s\n\n", strings.TrimSpace(in.Task))

	w("## Messages from the user (inbox)\n\n")
	if strings.TrimSpace(in.Inbox) == "" {
		w("(none)\n\n")
	} else {
		w("%s\n\nThese arrived since the last run. Act on them and fold anything still relevant into your state; the inbox is cleared after this run.\n\n", strings.TrimSpace(in.Inbox))
	}

	w("## Your current state (from previous runs)\n\n")
	if strings.TrimSpace(in.State) == "" {
		w("(empty: this is the first run, or no state was saved yet)\n\n")
	} else {
		w("%s\n\n", strings.TrimSpace(in.State))
	}

	if len(in.History) > 0 {
		w("## Recent run history\n\n")
		for _, r := range in.History {
			w("- %s %s: %s\n", r.StartedAt.Local().Format("2006-01-02 15:04"), r.Status, oneLine(r.Summary, r.Error))
		}
	}
	return b.String()
}

func oneLine(parts ...string) string {
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			return strings.Join(strings.Fields(p), " ")
		}
	}
	return "(no summary)"
}
