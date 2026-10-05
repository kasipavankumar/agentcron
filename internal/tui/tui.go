// Package tui is the `agentcron dash` terminal dashboard. It reads the same
// job files as the daemon and refreshes every couple of seconds; actions (run,
// pause, resume, note) shell out to this binary's own subcommands, so they go
// through exactly the same code paths and guards as the CLI.
package tui

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/daemon"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/runner"
	"github.com/kasipavankumar/agentcron/internal/view"
)

const (
	tickEvery   = time.Second
	reloadEvery = 2 * time.Second
	recentRuns  = 10
)

// Snapshot is everything the dashboard shows, loaded from disk.
type Snapshot struct {
	Jobs        []*view.JobView
	LoadErrors  []string
	Daemon      *daemon.Info
	DaemonAlive bool
	LoadedAt    time.Time
}

// Load reads every job. It is the dashboard's only data source.
func Load() Snapshot {
	jobs, errs := job.LoadAll(config.JobsDir())
	s := Snapshot{LoadedAt: time.Now()}
	for _, j := range jobs {
		s.Jobs = append(s.Jobs, view.Build(j, recentRuns))
	}
	for _, e := range errs {
		s.LoadErrors = append(s.LoadErrors, fmt.Sprintf("%s: %v", e.Dir, e.Err))
	}
	s.Daemon, s.DaemonAlive = daemon.ReadInfo()
	return s
}

type mode int

const (
	modeList mode = iota
	modeFilter
	modeNote
	modePager
)

type (
	tickMsg     time.Time
	snapshotMsg Snapshot
	actionMsg   struct {
		text string
		err  error
	}
)

// Model is the Bubble Tea model.
type Model struct {
	snap     Snapshot
	load     func() Snapshot
	exe      string
	visible  []*view.JobView
	cursor   int
	selected string // job ID, kept across reloads
	mode     mode
	filter   textinput.Model
	note     textinput.Model
	pager    viewport.Model
	pagerTtl string
	flash    string
	flashErr bool
	flashAt  time.Time
	width    int
	height   int
	now      time.Time
}

// New creates the dashboard model. load is called on every refresh.
func New(load func() Snapshot) Model {
	exe, _ := os.Executable()
	f := textinput.New()
	f.Prompt = "/"
	f.Placeholder = "filter by job, project or status"
	n := textinput.New()
	n.Prompt = "note> "
	n.Placeholder = "message for the next run (enter to save, esc to cancel)"
	n.CharLimit = 2000
	m := Model{load: load, exe: exe, filter: f, note: n, width: 100, height: 30, now: time.Now()}
	m.setSnapshot(load())
	return m
}

// Run starts the dashboard in the alternate screen.
func Run() error {
	_, err := tea.NewProgram(New(Load), tea.WithAltScreen()).Run()
	return err
}

func tick() tea.Cmd {
	return tea.Tick(tickEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) reload() tea.Cmd {
	load := m.load
	return func() tea.Msg { return snapshotMsg(load()) }
}

func (m Model) Init() tea.Cmd { return tick() }

func (m *Model) setSnapshot(s Snapshot) {
	m.snap = s
	m.applyFilter()
}

// applyFilter recomputes the visible rows and keeps the cursor on the same job.
func (m *Model) applyFilter() {
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	m.visible = m.visible[:0]
	for _, v := range m.snap.Jobs {
		if q == "" || strings.Contains(strings.ToLower(v.ID+" "+v.Project+" "+v.Description+" "+rowStatus(v)), q) {
			m.visible = append(m.visible, v)
		}
	}
	// Problems first, then running, then by next run.
	sort.SliceStable(m.visible, func(a, b int) bool {
		ra, rb := rank(m.visible[a]), rank(m.visible[b])
		if ra != rb {
			return ra < rb
		}
		return m.visible[a].ID < m.visible[b].ID
	})
	m.cursor = 0
	for i, v := range m.visible {
		if v.ID == m.selected {
			m.cursor = i
		}
	}
	if m.cursor >= len(m.visible) {
		m.cursor = max(0, len(m.visible)-1)
	}
	if cur := m.current(); cur != nil {
		m.selected = cur.ID
	}
}

func rank(v *view.JobView) int {
	switch {
	case len(v.Attention) > 0:
		return 0
	case v.Running:
		return 1
	case v.Enabled:
		return 2
	default:
		return 3
	}
}

func (m Model) current() *view.JobView {
	if m.cursor < 0 || m.cursor >= len(m.visible) {
		return nil
	}
	return m.visible[m.cursor]
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.pager.Width, m.pager.Height = msg.Width, max(1, msg.Height-3)
		return m, nil

	case tickMsg:
		m.now = time.Time(msg)
		cmds := []tea.Cmd{tick()}
		if m.now.Sub(m.snap.LoadedAt) >= reloadEvery {
			cmds = append(cmds, m.reload())
		}
		return m, tea.Batch(cmds...)

	case snapshotMsg:
		m.setSnapshot(Snapshot(msg))
		return m, nil

	case actionMsg:
		m.flash, m.flashErr, m.flashAt = msg.text, msg.err != nil, time.Now()
		if msg.err != nil {
			m.flash = msg.err.Error()
		}
		// Reload now and again shortly: a detached run takes a moment to
		// start and take its lock.
		load := m.load
		return m, tea.Batch(m.reload(), tea.Tick(700*time.Millisecond, func(time.Time) tea.Msg { return snapshotMsg(load()) }))

	case tea.KeyMsg:
		switch m.mode {
		case modeFilter:
			return m.updateFilter(msg)
		case modeNote:
			return m.updateNote(msg)
		case modePager:
			return m.updatePager(msg)
		}
		return m.updateList(msg)
	}
	return m, nil
}

func (m Model) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	cur := m.current()
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(m.visible)-1 {
			m.cursor++
		}
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = max(0, len(m.visible)-1)
	case "/":
		m.mode = modeFilter
		m.filter.Focus()
		return m, textinput.Blink
	case "esc":
		if m.filter.Value() != "" {
			m.filter.SetValue("")
			m.applyFilter()
		}
	case "r":
		if cur != nil {
			if cur.Running {
				return m.flashMsg(cur.ID+" is already running", true), nil
			}
			return m, m.action("Started "+cur.ID, "run", cur.ID, "--detach")
		}
	case "p":
		if cur != nil {
			if cur.Enabled {
				return m, m.action("Paused "+cur.ID, "pause", cur.ID)
			}
			return m, m.action("Resumed "+cur.ID, "resume", cur.ID)
		}
	case "n":
		if cur != nil {
			m.mode = modeNote
			m.note.SetValue("")
			m.note.Focus()
			return m, textinput.Blink
		}
	case "enter", "l":
		if cur != nil {
			m.openPager("Last run of "+cur.ID, transcript(cur))
		}
	case "s":
		if cur != nil && cur.State != nil {
			m.openPager("State of "+cur.ID, orText(*cur.State, "(empty: no run has saved state yet)"))
		}
	case "i":
		if cur != nil && cur.Prompt != nil {
			body := "PROMPT\n\n" + strings.TrimSpace(*cur.Prompt)
			if cur.Inbox != nil && strings.TrimSpace(*cur.Inbox) != "" {
				body += "\n\nINBOX (for the next run)\n\n" + strings.TrimSpace(*cur.Inbox)
			}
			m.openPager("Prompt and inbox of "+cur.ID, body)
		}
	}
	if c := m.current(); c != nil {
		m.selected = c.ID
	}
	return m, nil
}

func (m Model) updateFilter(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.mode = modeList
		m.filter.Blur()
		return m, nil
	case "esc":
		m.mode = modeList
		m.filter.Blur()
		m.filter.SetValue("")
		m.applyFilter()
		return m, nil
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	m.applyFilter()
	return m, cmd
}

func (m Model) updateNote(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeList
		m.note.Blur()
		return m, nil
	case "enter":
		m.mode = modeList
		m.note.Blur()
		text := strings.TrimSpace(m.note.Value())
		if cur := m.current(); cur != nil && text != "" {
			return m, m.action("Noted for the next run of "+cur.ID, "note", cur.ID, text)
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.note, cmd = m.note.Update(msg)
	return m, cmd
}

func (m Model) updatePager(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "esc", "enter", "backspace", "h":
		m.mode = modeList
		return m, nil
	case "ctrl+c":
		return m, tea.Quit
	case "g", "home":
		m.pager.GotoTop()
		return m, nil
	case "G", "end":
		m.pager.GotoBottom()
		return m, nil
	}
	var cmd tea.Cmd
	m.pager, cmd = m.pager.Update(msg)
	return m, cmd
}

func (m *Model) openPager(title, body string) {
	m.mode = modePager
	m.pagerTtl = title
	m.pager = viewport.New(m.width, max(1, m.height-3))
	m.pager.SetContent(wrap(body, m.width))
}

func (m Model) flashMsg(text string, isErr bool) Model {
	m.flash, m.flashErr, m.flashAt = text, isErr, time.Now()
	return m
}

// action runs `agentcron <args...>` in the background and reports the result.
func (m Model) action(okText string, args ...string) tea.Cmd {
	exe := m.exe
	return func() tea.Msg {
		out, err := exec.Command(exe, args...).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			msg = strings.TrimPrefix(msg, "agentcron: ")
			if msg == "" {
				msg = err.Error()
			}
			return actionMsg{err: fmt.Errorf("%s", msg)}
		}
		return actionMsg{text: okText}
	}
}

// transcript renders the most recent run's log for the pager.
func transcript(v *view.JobView) string {
	j, err := job.Load(v.Dir)
	if err != nil {
		return err.Error()
	}
	ids := runner.RunIDs(j)
	if len(ids) == 0 {
		return "No runs with logs yet. Press r to run the job now."
	}
	id := ids[len(ids)-1]
	var b strings.Builder
	if rec, err := runner.ReadRecord(j, id); err == nil {
		fmt.Fprintf(&b, "%s %s  run %s, %s", view.StatusMark(rec.Status), rec.Status, rec.RunID, view.FmtTime(rec.StartedAt))
		if rec.DurationSec > 0 {
			fmt.Fprintf(&b, ", %.0fs", rec.DurationSec)
		}
		if rec.CostUSD > 0 {
			fmt.Fprintf(&b, ", $%.2f", rec.CostUSD)
		}
		b.WriteString("\n")
		for _, l := range []struct{ k, v string }{{"summary", rec.Summary}, {"error", rec.Error}, {"notify", rec.Notify}, {"resume", rec.ResumeCommand}} {
			if l.v != "" {
				fmt.Fprintf(&b, "%-8s %s\n", l.k+":", l.v)
			}
		}
		for _, w := range rec.Warnings {
			fmt.Fprintf(&b, "warning: %s\n", w)
		}
		b.WriteString("\n")
	}
	lines, err := fsutil.TailLines(runner.LogPath(j, id), 0)
	if err != nil {
		b.WriteString("(no transcript: " + err.Error() + ")")
		return b.String()
	}
	rendered := view.RenderTranscript(lines)
	if len(rendered) == 0 {
		b.WriteString("(transcript is empty)")
	}
	b.WriteString(strings.Join(rendered, "\n"))
	return b.String()
}

func orText(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// wrap hard-wraps long lines so the pager doesn't cut them off.
func wrap(s string, width int) string {
	if width < 20 {
		return s
	}
	return lipgloss.NewStyle().Width(width).Render(s)
}
