package view

import (
	"encoding/json"
	"strings"
	"testing"
)

// The agent skill reads these keys from `show --json`, `list --json` and
// `digest --json`; renaming one is a breaking change.
func TestJSONKeysAreStable(t *testing.T) {
	s := ""
	v := JobView{Health: &Health{}, RecentRuns: []RunSummary{{Resume: "x"}}, State: &s, Prompt: &s, Inbox: &s, LastRun: &RunSummary{}}
	data, _ := json.Marshal(v)
	for _, key := range []string{
		`"id"`, `"schedule"`, `"enabled"`, `"running"`, `"attention"`, `"pending_notes"`, `"last_run"`,
		`"health"`, `"last_10"`, `"ok_streak"`, `"cost_7d_usd"`, `"recent_runs"`, `"resume_command"`,
		`"state"`, `"prompt"`, `"inbox"`,
	} {
		if !strings.Contains(string(data), key+":") {
			t.Errorf("JSON missing key %s: %s", key, data)
		}
	}
}
