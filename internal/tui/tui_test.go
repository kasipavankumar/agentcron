package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/kasipavankumar/agentcron/internal/view"
)

func snapshot(now time.Time) Snapshot {
	next := now.Add(4*time.Minute + 5*time.Second)
	state := "## progress\n- reviewed #12"
	return Snapshot{
		LoadedAt:    now,
		DaemonAlive: false,
		Jobs: []*view.JobView{
			{ID: "web-1a2b/healthy", Schedule: "@hourly", Runner: "claude", Enabled: true, NextRun: &next,
				LastRun: &view.RunSummary{Status: "ok", StartedAt: now.Add(-10 * time.Minute)},
				Health:  &view.Health{Last10: "✓✓✓", TotalRuns: 3}, State: &state, Attention: []string{}},
			{ID: "_global/broken", Schedule: "@daily", Runner: "codex", Enabled: true, NextRun: &next,
				LastRun:   &view.RunSummary{Status: "timeout", StartedAt: now.Add(-time.Hour)},
				Attention: []string{"last run timeout: killed after timeout of 30m"}},
			{ID: "_global/paused", Schedule: "@weekly", Runner: "claude", Enabled: false, Attention: []string{}},
		},
	}
}

func newTestModel(t *testing.T) Model {
	t.Helper()
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.Local)
	m := New(func() Snapshot { return snapshot(now) })
	m.now = now
	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
	return next.(Model)
}

func screen(m Model) string { return ansi.Strip(m.View()) }

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

func TestProblemsSortFirstAndRowsRender(t *testing.T) {
	m := newTestModel(t)
	out := screen(m)
	broken := strings.Index(out, "_global/broken")
	healthy := strings.Index(out, "web-1a2b/healthy")
	paused := strings.Index(out, "_global/paused")
	if broken < 0 || healthy < 0 || paused < 0 || !(broken < healthy && healthy < paused) {
		t.Fatalf("want broken, healthy, paused order:\n%s", out)
	}
	for _, want := range []string{"daemon not running", "3 jobs", "1 need attention", "in 4m05s", "timeout 1h00m ago", "paused", "› ✗"} {
		if !strings.Contains(out, want) {
			t.Errorf("screen missing %q:\n%s", want, out)
		}
	}
	// The detail pane shows the selected (first) job's attention item.
	if !strings.Contains(out, "! last run timeout") {
		t.Errorf("detail pane missing attention:\n%s", out)
	}
}

func TestNavigationAndFilter(t *testing.T) {
	m := press(newTestModel(t), "down")
	if m.current().ID != "web-1a2b/healthy" {
		t.Fatalf("cursor on %s", m.current().ID)
	}
	if out := screen(m); !strings.Contains(out, "reviewed #12") {
		t.Errorf("detail should show the selected job's state:\n%s", out)
	}
	// Selection survives a reload.
	next, _ := m.Update(snapshotMsg(m.load()))
	if next.(Model).current().ID != "web-1a2b/healthy" {
		t.Fatal("selection lost on reload")
	}
	m = press(m, "/", "p", "a", "u", "enter")
	if len(m.visible) != 1 || m.current().ID != "_global/paused" {
		t.Fatalf("filter 'pau' gave %d rows", len(m.visible))
	}
	m = press(m, "esc")
	if len(m.visible) != 3 {
		t.Fatalf("esc should clear the filter, got %d rows", len(m.visible))
	}
}

func TestNoteModeAndPager(t *testing.T) {
	m := press(newTestModel(t), "down", "n", "h", "i")
	if m.mode != modeNote || !strings.Contains(screen(m), "note> hi") {
		t.Fatalf("note input not shown:\n%s", screen(m))
	}
	m = press(m, "esc")
	if m.mode != modeList {
		t.Fatal("esc should cancel the note")
	}
	m = press(m, "s")
	if m.mode != modePager || !strings.Contains(screen(m), "State of web-1a2b/healthy") {
		t.Fatalf("state pager not shown:\n%s", screen(m))
	}
	m = press(m, "esc")
	if m.mode != modeList {
		t.Fatal("esc should close the pager")
	}
}

func TestNarrowTerminalDropsColumns(t *testing.T) {
	m := newTestModel(t)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	out := screen(next.(Model))
	for _, line := range strings.Split(out, "\n") {
		if w := ansi.StringWidth(line); w > 60 {
			t.Fatalf("line wider than terminal (%d): %q", w, line)
		}
	}
	if strings.Contains(out, "RUNNER") {
		t.Error("RUNNER column should be dropped at 60 columns")
	}
}

func TestShort(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second: "45s", 4*time.Minute + 5*time.Second: "4m05s",
		3*time.Hour + 12*time.Minute: "3h12m", 72 * time.Hour: "3d",
	} {
		if got := short(d); got != want {
			t.Errorf("short(%v) = %q, want %q", d, got, want)
		}
	}
}
