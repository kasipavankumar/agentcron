package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/job"
)

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeParseSuccess(t *testing.T) {
	p := claudeAdapter{}.parse("testdata/claude-ok.jsonl", "/nonexistent", "")
	if p.Output == nil || p.Output.Status != "ok" || p.Output.Summary != "hello test" || p.Output.State != "# State\nrun 1 done" {
		t.Fatalf("output = %+v", p.Output)
	}
	if p.SessionID != "11111111-2222-4333-8444-555555555555" || p.CostUSD <= 0 || p.IsError || p.AuthError {
		t.Fatalf("parsed = %+v", p)
	}
	if p.InputTokens == 0 || p.OutputTokens == 0 {
		t.Fatalf("tokens not parsed: %+v", p)
	}
}

func TestClaudeParseErrors(t *testing.T) {
	cases := []struct {
		name, stdout, stderr string
		auth                 bool
	}{
		{"no result event", `{"type":"system","subtype":"init"}`, "something broke", false},
		{"not logged in", "", "Invalid API key · Please run /login", true},
		{"api 401", `{"type":"result","subtype":"success","is_error":true,"api_error_status":401,"result":"Failed to authenticate"}`, "", true},
		{"budget", `{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":2.01}`, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := claudeAdapter{}.parse(writeTemp(t, "out", c.stdout), writeTemp(t, "err", c.stderr), "")
			if !p.IsError || p.Output != nil || p.AuthError != c.auth || p.ErrorText == "" {
				t.Fatalf("parsed = %+v", p)
			}
		})
	}
}

func TestClaudePermissionDenials(t *testing.T) {
	out := `{"type":"result","subtype":"success","is_error":false,"structured_output":{"status":"ok","summary":"s","state":"x","notify":""},"permission_denials":[{"tool_name":"Bash","tool_use_id":"a","tool_input":{}},{"tool_name":"Write"}]}`
	p := claudeAdapter{}.parse(writeTemp(t, "out", out), "", "")
	if strings.Join(p.PermissionDenials, ",") != "Bash,Write" {
		t.Fatalf("denials = %v", p.PermissionDenials)
	}
}

func TestCodexParse(t *testing.T) {
	p := codexAdapter{}.parse("testdata/codex-ok.jsonl", "/nonexistent", "testdata/codex-ok.last.json")
	if p.Output == nil || p.Output.Status != "ok" || p.SessionID == "" || p.InputTokens == 0 {
		t.Fatalf("parsed = %+v / %+v", p, p.Output)
	}
	// Without the -o file, the last agent_message is used.
	p = codexAdapter{}.parse("testdata/codex-ok.jsonl", "", "/nonexistent")
	if p.Output == nil || p.Output.Summary != "hello test" {
		t.Fatalf("fallback parse = %+v", p.Output)
	}
	// Failed turn with auth error.
	failed := `{"type":"thread.started","thread_id":"t1"}` + "\n" + `{"type":"turn.failed","error":{"message":"401 Unauthorized: token expired, run codex login"}}`
	p = codexAdapter{}.parse(writeTemp(t, "out", failed), "", "/nonexistent")
	if p.Output != nil || !p.IsError || !p.AuthError {
		t.Fatalf("failed parse = %+v", p)
	}
}

func testJob(perms string) *job.Job {
	return &job.Job{Name: "x", Runner: "claude", Permissions: perms, MCP: "inherit", Dir: "/tmp/jobs/_global/x", AllowedTools: []string{"Bash(git log:*)"}}
}

func TestClaudeArgs(t *testing.T) {
	cfg := config.Defaults()
	cfg.Claude.SettingSources = "project,local"
	args := strings.Join(claudeAdapter{}.args(invocation{Job: testJob("read"), Cfg: cfg, SessionID: "sid"}), " ")
	for _, want := range []string{"-p", "--session-id sid", "--output-format stream-json", "--permission-mode dontAsk", "Read,Glob,Grep", "Bash(git log:*)", "--setting-sources project,local", "--json-schema"} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q: %s", want, args)
		}
	}
	if strings.Contains(args, "Edit") || strings.Contains(args, "dangerously") {
		t.Errorf("read profile must not allow edits: %s", args)
	}
	full := strings.Join(claudeAdapter{}.args(invocation{Job: testJob("full"), Cfg: config.Defaults()}), " ")
	if !strings.Contains(full, "--dangerously-skip-permissions") || strings.Contains(full, "dontAsk") {
		t.Errorf("full profile args: %s", full)
	}
}

func TestCodexArgs(t *testing.T) {
	j := testJob("edit")
	j.Runner = "codex"
	args := codexAdapter{}.args(invocation{Job: j, Cfg: config.Defaults(), SchemaPath: "/s.json", LastPath: "/l.json"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"exec", "-C /tmp/jobs/_global/x/workspace", "--output-schema /s.json", "-o /l.json", "-s workspace-write", "--json"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q: %s", want, joined)
		}
	}
	if args[len(args)-1] != "-" {
		t.Errorf("prompt must come from stdin (last arg -): %s", joined)
	}
}

func TestBuildPrompt(t *testing.T) {
	j := testJob("read")
	j.ID = "_global/x"
	p := buildPrompt(promptInput{Job: j, RunNumber: 3, Trigger: "schedule", Task: "Do the thing.", State: "## progress\n- a", Inbox: "- [2026-10-05 10:00] skip lodash\n", StateMaxChars: 8000})
	for _, want := range []string{"Do the thing.", "skip lodash", "## progress", "Run: #3", "needs_attention", "under 8000 characters"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}
