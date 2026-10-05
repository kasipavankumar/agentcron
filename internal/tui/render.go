package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kasipavankumar/agentcron/internal/runner"
	"github.com/kasipavankumar/agentcron/internal/view"
)

var (
	colGreen  = lipgloss.AdaptiveColor{Light: "#1a7f37", Dark: "#3fb950"}
	colRed    = lipgloss.AdaptiveColor{Light: "#cf222e", Dark: "#f85149"}
	colYellow = lipgloss.AdaptiveColor{Light: "#9a6700", Dark: "#d29922"}
	colCyan   = lipgloss.AdaptiveColor{Light: "#0969da", Dark: "#58a6ff"}
	colDim    = lipgloss.AdaptiveColor{Light: "#6e7781", Dark: "#8b949e"}
	colSelBg  = lipgloss.AdaptiveColor{Light: "#ddf4ff", Dark: "#1f2a37"}

	stTitle   = lipgloss.NewStyle().Bold(true)
	stDim     = lipgloss.NewStyle().Foreground(colDim)
	stHeader  = lipgloss.NewStyle().Foreground(colDim).Bold(true)
	stSel     = lipgloss.NewStyle().Background(colSelBg).Bold(true)
	stOK      = lipgloss.NewStyle().Foreground(colGreen)
	stBad     = lipgloss.NewStyle().Foreground(colRed)
	stWarn    = lipgloss.NewStyle().Foreground(colYellow)
	stRun     = lipgloss.NewStyle().Foreground(colCyan)
	stSection = lipgloss.NewStyle().Foreground(colDim).Bold(true)
)

func statusStyle(status string) lipgloss.Style {
	switch status {
	case runner.StatusOK:
		return stOK
	case runner.StatusNothingToDo, "paused", "new":
		return stDim
	case runner.StatusNeedsAttention:
		return stWarn
	case runner.StatusRunning:
		return stRun
	default:
		return stBad
	}
}

// rowStatus is the one-word state shown for a job.
func rowStatus(v *view.JobView) string {
	switch {
	case v.Running:
		return runner.StatusRunning
	case v.LastRun != nil && !runner.IsHealthy(v.LastRun.Status):
		return v.LastRun.Status
	case len(v.Attention) > 0:
		return "attention"
	case !v.Enabled:
		return "paused"
	case v.LastRun != nil:
		return v.LastRun.Status
	default:
		return "new"
	}
}

func rowMark(status string) string {
	switch status {
	case "paused":
		return "‖"
	case "new":
		return "○"
	case "attention":
		return "!"
	}
	return view.StatusMark(status)
}

func (m Model) View() string {
	if m.mode == modePager {
		return m.viewPager()
	}
	w := max(m.width, 40)
	header := m.viewHeader(w)
	footer := m.viewFooter(w)
	avail := m.height - lipgloss.Height(header) - lipgloss.Height(footer)
	if avail < 4 {
		avail = 4
	}

	if len(m.snap.Jobs) == 0 {
		empty := stDim.Render("\n  No jobs yet. Create one with:\n\n    agentcron create <name> --schedule \"0 9 * * *\" --prompt \"...\"\n\n  or ask Claude Code / Codex to schedule something for you.")
		body := lipgloss.NewStyle().Height(avail).MaxHeight(avail).Render(empty)
		return lipgloss.JoinVertical(lipgloss.Left, header, body, stDim.Render("q quit"))
	}

	// Table gets up to 45% of the space (at least 3 rows), detail the rest.
	tableRows := min(len(m.visible), max(3, avail*45/100))
	table := m.viewTable(w, tableRows)
	detailH := avail - lipgloss.Height(table) - 1
	detail := m.viewDetail(w, detailH)
	rule := stDim.Render(strings.Repeat("─", w))
	return lipgloss.JoinVertical(lipgloss.Left, header, table, rule, detail, footer)
}

func (m Model) viewHeader(w int) string {
	left := stTitle.Render("agentcron")
	if m.snap.DaemonAlive {
		up := ""
		if m.snap.Daemon != nil {
			up = ", up " + short(m.now.Sub(m.snap.Daemon.StartedAt))
		}
		left += "  " + stOK.Render("●") + " daemon running" + stDim.Render(fmt.Sprintf(" (pid %d%s)", m.snap.Daemon.PID, up))
	} else {
		left += "  " + stBad.Render("● daemon not running") + stDim.Render(" (agentcron install)")
	}

	running, attention := 0, 0
	cost := 0.0
	for _, v := range m.snap.Jobs {
		if v.Running {
			running++
		}
		if len(v.Attention) > 0 {
			attention++
		}
		if v.Health != nil {
			cost += v.Health.Cost7dUSD
		}
	}
	stats := []string{fmt.Sprintf("%d jobs", len(m.snap.Jobs))}
	if running > 0 {
		stats = append(stats, stRun.Render(fmt.Sprintf("%d running", running)))
	}
	if attention > 0 {
		stats = append(stats, stBad.Render(fmt.Sprintf("%d need attention", attention)))
	}
	if cost > 0 {
		stats = append(stats, fmt.Sprintf("$%.2f / 7d", cost))
	}
	if n := len(m.snap.LoadErrors); n > 0 {
		stats = append(stats, stBad.Render(fmt.Sprintf("%d unreadable", n)))
	}
	right := strings.Join(stats, stDim.Render(" · ")) + "  " + stDim.Render(m.now.Format("15:04:05"))
	gap := w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		return left + "\n" + right
	}
	return left + strings.Repeat(" ", gap) + right
}

type column struct {
	title string
	width int
}

func (m Model) columns(w int) []column {
	idW := 12
	for _, v := range m.visible {
		idW = max(idW, len([]rune(v.ID)))
	}
	cols := []column{{"", 1}, {"", 2}, {"JOB", min(idW, 40)}, {"SCHEDULE", 13}, {"LAST RUN", 22}, {"NEXT", 11}, {"HEALTH", 10}, {"RUNNER", 14}}
	// Drop the least important columns until the table fits.
	for total(cols) > w && len(cols) > 4 {
		cols = cols[:len(cols)-1]
	}
	if over := total(cols) - w; over > 0 {
		cols[2].width = max(10, cols[2].width-over)
	}
	return cols
}

func total(cols []column) int {
	t := 0
	for _, c := range cols {
		t += c.width + 1
	}
	return t
}

func (m Model) viewTable(w, rows int) string {
	cols := m.columns(w)
	var b strings.Builder
	var hdr []string
	for _, c := range cols {
		hdr = append(hdr, pad(c.title, c.width))
	}
	b.WriteString(stHeader.Render(strings.Join(hdr, " ")))

	if len(m.visible) == 0 {
		b.WriteString("\n" + stDim.Render("  no jobs match the filter"))
		return b.String()
	}
	// Scroll so the cursor stays visible.
	start := 0
	if m.cursor >= rows {
		start = m.cursor - rows + 1
	}
	end := min(len(m.visible), start+rows)
	for i := start; i < end; i++ {
		b.WriteString("\n" + m.viewRow(m.visible[i], cols, i == m.cursor))
	}
	if more := len(m.visible) - end; more > 0 {
		b.WriteString("\n" + stDim.Render(fmt.Sprintf("  … %d more", more)))
	}
	return b.String()
}

func (m Model) viewRow(v *view.JobView, cols []column, selected bool) string {
	status := rowStatus(v)
	last := "never run"
	switch {
	case v.Running && v.Current != nil:
		last = "running " + short(m.now.Sub(v.Current.StartedAt))
	case v.Running:
		last = "running"
	case v.LastRun != nil:
		last = v.LastRun.Status + " " + short(m.now.Sub(v.LastRun.StartedAt)) + " ago"
	}
	next := "-"
	switch {
	case !v.Enabled:
		next = "paused"
	case v.NextRun != nil:
		if d := v.NextRun.Sub(m.now); d > time.Second {
			next = "in " + short(d)
		} else {
			next = "due"
		}
	}
	health := ""
	if v.Health != nil {
		health = v.Health.Last10
	}
	runnerDesc := v.Runner
	if v.Model != "" {
		runnerDesc += "/" + v.Model
	}
	cursor := " "
	if selected {
		cursor = "›"
	}
	cells := []string{cursor, rowMark(status), v.ID, v.Schedule, last, next, health, runnerDesc}

	var out []string
	for i, c := range cols {
		cell := pad(cells[i], c.width)
		if !selected {
			switch i {
			case 1, 4:
				cell = statusStyle(status).Render(cell)
			case 5:
				if next == "paused" {
					cell = stDim.Render(cell)
				}
			case 6:
				cell = colorHealth(cell)
			}
		}
		out = append(out, cell)
	}
	line := strings.Join(out, " ")
	if selected {
		return stSel.Render(line)
	}
	return line
}

func colorHealth(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '✓':
			b.WriteString(stOK.Render("✓"))
		case '✗':
			b.WriteString(stBad.Render("✗"))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (m Model) viewDetail(w, h int) string {
	v := m.current()
	if v == nil || h < 1 {
		return strings.Repeat("\n", max(0, h-1))
	}
	var lines []string
	add := func(s string) { lines = append(lines, s) }

	title := stTitle.Render(v.ID)
	if v.Description != "" {
		title += stDim.Render("  " + v.Description)
	}
	add(title)
	where := tildify(v.Project)
	if where == "" {
		where = "global"
	}
	runnerDesc := v.Runner
	if v.Model != "" {
		runnerDesc += " / " + v.Model
	}
	sch := v.Schedule
	if v.TZ != "" {
		sch += " " + v.TZ
	}
	add(stDim.Render(fmt.Sprintf("%s · %s · %s · permissions: %s", where, sch, runnerDesc, v.Permissions)))
	if hl := v.Health; hl != nil && hl.TotalRuns > 0 {
		add(stDim.Render(fmt.Sprintf("%d runs total · last 7d: %d runs, %d failed, $%.2f", hl.TotalRuns, hl.Runs7d, hl.Failures7d, hl.Cost7dUSD)))
	}
	if v.Running && v.Current != nil {
		add(stRun.Render(fmt.Sprintf("▶ running since %s (run %s)", v.Current.StartedAt.Local().Format("15:04:05"), v.Current.RunID)))
	}
	for _, a := range v.Attention {
		add(stBad.Render("! " + tildify(a)))
	}
	if v.PendingNotes > 0 {
		add(stWarn.Render(fmt.Sprintf("✉ %d note(s) waiting in the inbox for the next run", v.PendingNotes)))
	}

	if len(v.RecentRuns) > 0 {
		add("")
		add(stSection.Render("RECENT RUNS"))
		for i, r := range v.RecentRuns {
			if i >= 6 {
				break
			}
			cost := ""
			if r.CostUSD > 0 {
				cost = stDim.Render(fmt.Sprintf("  $%.2f", r.CostUSD))
			}
			add(fmt.Sprintf("%s %s  %s  %s%s",
				statusStyle(r.Status).Render(view.StatusMark(r.Status)),
				stDim.Render(r.StartedAt.Local().Format("Mon 15:04")),
				statusStyle(r.Status).Render(pad(r.Status, 15)),
				tildify(view.FirstOf(r.Summary, r.Error)), cost))
		}
	}
	if v.State != nil && strings.TrimSpace(*v.State) != "" {
		add("")
		add(stSection.Render("STATE") + stDim.Render("  (s to open)"))
		for _, l := range strings.Split(strings.TrimSpace(*v.State), "\n") {
			add(l)
		}
	}

	for i, l := range lines {
		lines[i] = truncate(l, w)
	}
	if len(lines) > h {
		lines = lines[:h]
		lines[h-1] = stDim.Render("…")
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

func (m Model) viewFooter(w int) string {
	switch m.mode {
	case modeFilter:
		return m.filter.View()
	case modeNote:
		return m.note.View()
	}
	keys := "↑↓ select  enter last run  s state  i prompt  r run now  p pause/resume  n note  / filter  q quit"
	if m.filter.Value() != "" {
		keys = "filter: " + m.filter.Value() + " (esc clears)  " + keys
	}
	line := stDim.Render(truncate(keys, w))
	if m.flash != "" && m.now.Sub(m.flashAt) < 6*time.Second {
		st := stOK
		if m.flashErr {
			st = stBad
		}
		line = st.Render(truncate(m.flash, w))
	}
	return line
}

func (m Model) viewPager() string {
	pct := int(m.pager.ScrollPercent() * 100)
	head := stTitle.Render(m.pagerTtl) + stDim.Render(fmt.Sprintf("  %d%%", pct))
	foot := stDim.Render("↑↓ / pgup pgdn scroll  g/G top/bottom  esc back")
	return lipgloss.JoinVertical(lipgloss.Left, head, m.pager.View(), foot)
}

// short formats a duration compactly: 45s, 4m05s, 3h12m, 2d.
func short(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// pad truncates or right-pads s to exactly w display cells.
func pad(s string, w int) string {
	s = truncate(s, w)
	if n := lipgloss.Width(s); n < w {
		s += strings.Repeat(" ", w-n)
	}
	return s
}

// truncate shortens s (which may contain ANSI styling) to w display cells.
func truncate(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

var home, _ = os.UserHomeDir()

// tildify shortens paths under the home directory to ~/...
func tildify(s string) string {
	if home == "" || home == "/" {
		return s
	}
	return strings.ReplaceAll(s, home, "~")
}
