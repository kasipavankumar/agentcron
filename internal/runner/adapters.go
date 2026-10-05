package runner

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/job"
)

// invocation is everything an adapter needs to build its command line.
type invocation struct {
	Job        *job.Job
	Cfg        *config.Config
	SessionID  string // pre-generated (Claude accepts one; Codex assigns its own)
	SchemaPath string
	LastPath   string // where Codex writes its final message
}

// parsed is what an adapter extracts from a finished run's output.
type parsed struct {
	Output            *AgentOutput
	SessionID         string
	CostUSD           float64
	InputTokens       int
	OutputTokens      int
	IsError           bool
	ErrorText         string
	AuthError         bool
	PermissionDenials []string
}

type adapter interface {
	args(inv invocation) []string
	parse(stdoutPath, stderrPath, lastPath string) parsed
	resumeCommand(sessionID, workdir string) string
}

func adapterFor(runner string) (adapter, error) {
	switch runner {
	case "claude":
		return claudeAdapter{}, nil
	case "codex":
		return codexAdapter{}, nil
	}
	return nil, fmt.Errorf("unknown runner %q", runner)
}

// Tools pre-approved for each permission profile in Claude's dontAsk mode,
// where anything not allowed is denied instead of prompting.
var claudeProfileTools = map[string][]string{
	"read": {"Read", "Glob", "Grep", "WebFetch", "WebSearch", "TodoWrite"},
	"edit": {"Read", "Glob", "Grep", "WebFetch", "WebSearch", "TodoWrite", "Edit", "Write", "NotebookEdit"},
}

type claudeAdapter struct{}

func (claudeAdapter) args(inv invocation) []string {
	j := inv.Job
	a := []string{"-p",
		"--session-id", inv.SessionID,
		"--output-format", "stream-json", "--verbose",
		"--json-schema", OutputSchema,
	}
	if j.Model != "" {
		a = append(a, "--model", j.Model)
	}
	if j.Permissions == "full" {
		a = append(a, "--dangerously-skip-permissions")
	} else {
		tools := append(append([]string{}, claudeProfileTools[j.Permissions]...), j.AllowedTools...)
		a = append(a, "--permission-mode", "dontAsk", "--allowedTools", strings.Join(tools, ","))
	}
	if j.MaxBudgetUSD > 0 {
		a = append(a, "--max-budget-usd", fmt.Sprintf("%.2f", j.MaxBudgetUSD))
	}
	if j.MCP == "job-only" {
		cfg := `{"mcpServers":{}}`
		if _, err := os.Stat(j.MCPPath()); err == nil {
			cfg = j.MCPPath()
		}
		a = append(a, "--mcp-config", cfg, "--strict-mcp-config")
	}
	if s := inv.Cfg.Claude.SettingSources; s != "" {
		a = append(a, "--setting-sources", s)
	}
	if s := inv.Cfg.Claude.Settings; s != "" {
		a = append(a, "--settings", s)
	}
	return append(a, j.ExtraArgs...)
}

func (claudeAdapter) parse(stdoutPath, stderrPath, _ string) parsed {
	var p parsed
	var result map[string]json.RawMessage
	eachJSONLine(stdoutPath, func(m map[string]json.RawMessage) {
		if str(m["type"]) == "result" {
			result = m
		}
		if p.SessionID == "" {
			p.SessionID = str(m["session_id"])
		}
	})
	stderr := readSmall(stderrPath)
	if result == nil {
		p.IsError = true
		p.ErrorText = firstNonEmpty(lastLines(stderr, 5), "no result event in Claude output")
		p.AuthError = looksLikeAuthError(stderr)
		return p
	}
	if sid := str(result["session_id"]); sid != "" {
		p.SessionID = sid
	}
	json.Unmarshal(result["total_cost_usd"], &p.CostUSD)
	var usage struct {
		Input         int `json:"input_tokens"`
		CacheCreation int `json:"cache_creation_input_tokens"`
		CacheRead     int `json:"cache_read_input_tokens"`
		Output        int `json:"output_tokens"`
	}
	if json.Unmarshal(result["usage"], &usage) == nil {
		p.InputTokens = usage.Input + usage.CacheCreation + usage.CacheRead
		p.OutputTokens = usage.Output
	}
	var denials []struct {
		ToolName string `json:"tool_name"`
	}
	if json.Unmarshal(result["permission_denials"], &denials) == nil {
		for _, d := range denials {
			p.PermissionDenials = append(p.PermissionDenials, d.ToolName)
		}
	}
	var isErr bool
	json.Unmarshal(result["is_error"], &isErr)
	var apiStatus int
	json.Unmarshal(result["api_error_status"], &apiStatus)
	if apiStatus == 401 || apiStatus == 403 {
		p.AuthError = true
	}
	subtype := str(result["subtype"])
	if isErr || (subtype != "" && subtype != "success") {
		p.IsError = true
		p.ErrorText = firstNonEmpty(str(result["result"]), subtype, lastLines(stderr, 5))
		if looksLikeAuthError(p.ErrorText) || looksLikeAuthError(stderr) {
			p.AuthError = true
		}
	}
	var out AgentOutput
	if raw := result["structured_output"]; len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &out) == nil {
			p.Output = &out
		}
	}
	return p
}

func (claudeAdapter) resumeCommand(sessionID, workdir string) string {
	if sessionID == "" {
		return ""
	}
	return fmt.Sprintf("cd %s && claude --resume %s", shellQuote(workdir), sessionID)
}

type codexAdapter struct{}

func (codexAdapter) args(inv invocation) []string {
	j := inv.Job
	a := []string{"exec",
		"-C", j.WorkDir(),
		"--json",
		"--output-schema", inv.SchemaPath,
		"-o", inv.LastPath,
		"--skip-git-repo-check",
	}
	if j.Model != "" {
		a = append(a, "-m", j.Model)
	}
	switch j.Permissions {
	case "read":
		a = append(a, "-s", "read-only")
	case "edit":
		a = append(a, "-s", "workspace-write")
	case "full":
		a = append(a, "--dangerously-bypass-approvals-and-sandbox")
	}
	a = append(a, j.ExtraArgs...)
	return append(a, "-") // prompt from stdin
}

func (codexAdapter) parse(stdoutPath, stderrPath, lastPath string) parsed {
	var p parsed
	var lastAgentText string
	var errs []string
	eachJSONLine(stdoutPath, func(m map[string]json.RawMessage) {
		switch str(m["type"]) {
		case "thread.started":
			p.SessionID = str(m["thread_id"])
		case "turn.completed":
			var u struct {
				Usage struct {
					Input  int `json:"input_tokens"`
					Output int `json:"output_tokens"`
				} `json:"usage"`
			}
			if b, err := json.Marshal(m); err == nil && json.Unmarshal(b, &u) == nil {
				p.InputTokens += u.Usage.Input
				p.OutputTokens += u.Usage.Output
			}
		case "item.completed":
			var it struct {
				Item struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"item"`
			}
			if b, err := json.Marshal(m); err == nil && json.Unmarshal(b, &it) == nil && it.Item.Type == "agent_message" {
				lastAgentText = it.Item.Text
			}
		case "error":
			errs = append(errs, str(m["message"]))
		case "turn.failed":
			var f struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if b, err := json.Marshal(m); err == nil && json.Unmarshal(b, &f) == nil {
				errs = append(errs, f.Error.Message)
			}
		}
	})
	stderr := readSmall(stderrPath)
	final := strings.TrimSpace(readSmall(lastPath))
	if final == "" {
		final = strings.TrimSpace(lastAgentText)
	}
	var out AgentOutput
	if final != "" && json.Unmarshal([]byte(final), &out) == nil && out.Status != "" {
		p.Output = &out
	}
	if len(errs) > 0 {
		p.IsError = p.Output == nil
		p.ErrorText = strings.Join(errs, "; ")
	}
	if p.Output == nil && p.ErrorText == "" {
		p.IsError = true
		p.ErrorText = firstNonEmpty(lastLines(stderr, 5), "no final message in Codex output")
	}
	if p.Output == nil && (looksLikeAuthError(p.ErrorText) || looksLikeAuthError(stderr)) {
		p.AuthError = true
	}
	return p
}

func (codexAdapter) resumeCommand(sessionID, workdir string) string {
	if sessionID == "" {
		return ""
	}
	return fmt.Sprintf("cd %s && codex resume %s", shellQuote(workdir), sessionID)
}

var authPatterns = []string{
	"not logged in", "please run /login", "login required", "please log in",
	"invalid api key", "invalid x-api-key", "authentication_error", "authentication failed",
	"oauth token", "token has expired", "token expired", "401 unauthorized", "status 401",
	"codex login",
}

func looksLikeAuthError(s string) bool {
	s = strings.ToLower(s)
	for _, p := range authPatterns {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func eachJSONLine(path string, fn func(map[string]json.RawMessage)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 256*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(line, &m) == nil {
			fn(m)
		}
	}
}

func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func readSmall(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	const max = 256 * 1024
	if st.Size() > max {
		f.Seek(st.Size()-max, 0)
	}
	buf := make([]byte, max)
	n, _ := f.Read(buf)
	return string(buf[:n])
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) == -1 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
