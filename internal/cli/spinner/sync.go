// Package spinner provides the Bubble Tea displays of the commands that take time.
// The view of `prosa sync` is compact: one header, one row per agent and one for the
// server, one current line, and up to 5 rolling error blocks. Its height and the work of
// View() depend on the number of agents, never on the number of sessions.
//
// Callers outside an interactive TTY must NOT call Run — sync.go gates on
// cli.IsInteractive() and falls back to slog-linear output instead.
package spinner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/c3-oss/prosa/internal/cli/render"
)

var nowFn = time.Now

// Phase identifies which sync stage an Update applies to.
type Phase int

const (
	PhaseLocal Phase = iota
	PhaseRemote
)

// Item describes one session about to be imported or reconciled.
type Item struct {
	Agent string
	Path  string
}

// Update is produced by the sync driver goroutine for lifecycle events and
// per-item progress.
type Update struct {
	Phase Phase

	Begin       bool
	Total       int
	Verb        string
	SetTotal    bool
	Done        bool
	Extra       string
	Unavailable bool

	Index   int
	Started bool
	Skipped bool
	Err     error

	// Active sets the current line for the given phase without bumping counters.
	Active *Item
}

// Options tune the compact view's framing.
type Options struct {
	// Banner is a free-form fragment displayed after the title (legacy bundle path).
	Banner string
	// RemoteEnabled shows the row of the server and waits for it before quit.
	RemoteEnabled bool
}

const maxErrorSlots = 5

type errLine struct {
	agent string
	path  string
	msg   string
}

// agentRow is the progress of one agent. Its sessions come one after the other.
type agentRow struct {
	name  string
	total int
	phaseCounts
}

type phaseCounts struct {
	done     int
	skipped  int
	errCount int
}

func (c phaseCounts) finishedCount() int {
	return c.done + c.skipped + c.errCount
}

func (c *phaseCounts) add(u Update) {
	switch {
	case u.Err != nil:
		c.errCount++
	case u.Skipped:
		c.skipped++
	default:
		c.done++
	}
}

type phaseState struct {
	phaseCounts
	verb        string
	total       int
	started     bool
	finished    bool
	unavailable bool
	failed      bool
	determinate bool
	start       time.Time
	elapsed     time.Duration
	extra       string
}

type model struct {
	items       []Item
	agents      []agentRow
	agentAt     map[string]int
	local       phaseState
	remote      phaseState
	active      *Item
	activePhase Phase
	errs        []errLine
	errHidden   int
	spin        spinner.Model
	ch          <-chan Update
	opts        Options
	// width is 0 until the first WindowSizeMsg; renderers fall back to defaultWidth.
	width int
}

// defaultWidth is the assumed terminal width before the first WindowSizeMsg.
const defaultWidth = 80

// errMsgIndent is the left padding (in columns) of the error-detail line in
// View; the truncation budget is the terminal width minus this.
const errMsgIndent = 15

func newModel(items []Item, ch <-chan Update, opts Options) model {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	m := model{items: items, agentAt: map[string]int{}, spin: sp, ch: ch, opts: opts}
	for _, item := range items {
		i, ok := m.agentAt[item.Agent]
		if !ok {
			i = len(m.agents)
			m.agentAt[item.Agent] = i
			m.agents = append(m.agents, agentRow{name: item.Agent})
		}
		m.agents[i].total++
	}
	return m
}

type closedMsg struct{}

func recvCmd(ch <-chan Update) tea.Cmd {
	return func() tea.Msg {
		u, ok := <-ch
		if !ok {
			return closedMsg{}
		}
		return u
	}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, recvCmd(m.ch))
}

func (m *model) phaseFor(p Phase) *phaseState {
	if p == PhaseRemote {
		return &m.remote
	}
	return &m.local
}

func (m model) finished() bool {
	if !m.local.finished {
		return false
	}
	if !m.opts.RemoteEnabled {
		return true
	}
	return m.remote.finished
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(v)
		return m, cmd
	case Update:
		ps := m.phaseFor(v.Phase)
		if v.Begin {
			ps.started = true
			ps.determinate = v.Total > 0
			ps.total = v.Total
			if v.Verb != "" {
				ps.verb = v.Verb
			}
			ps.start = nowFn()
			m.activePhase = v.Phase
			return m, recvCmd(m.ch)
		}
		if v.SetTotal {
			ps.total = v.Total
			ps.determinate = true
			return m, recvCmd(m.ch)
		}
		if v.Started {
			if v.Index >= 0 && v.Index < len(m.items) {
				it := m.items[v.Index]
				m.active = &it
				m.activePhase = v.Phase
			}
			return m, recvCmd(m.ch)
		}
		if v.Active != nil {
			m.active = v.Active
			m.activePhase = v.Phase
		}
		if v.Done {
			ps.finished = true
			ps.unavailable = v.Unavailable
			ps.failed = v.Err != nil
			ps.extra = v.Extra
			if !ps.start.IsZero() {
				ps.elapsed = nowFn().Sub(ps.start)
			}
			if v.Unavailable {
				if ps.verb == "" {
					ps.verb = "unavailable"
				}
			} else if v.Verb != "" {
				ps.verb = v.Verb
			} else if v.Phase == PhaseLocal {
				ps.verb = "imported"
			} else {
				ps.verb = "sent"
			}
			m.active = nil
			if m.finished() {
				return m, tea.Quit
			}
			return m, recvCmd(m.ch)
		}
		// Per-item completion.
		ps.add(v)
		item := v.Active
		if v.Phase == PhaseLocal && v.Index >= 0 && v.Index < len(m.items) {
			item = &m.items[v.Index]
			m.agents[m.agentAt[item.Agent]].add(v)
		}
		if v.Err != nil && item != nil {
			m.recordError(errLine{agent: item.Agent, path: item.Path, msg: v.Err.Error()})
		}
		if m.finished() {
			return m, tea.Quit
		}
		return m, recvCmd(m.ch)
	case tea.WindowSizeMsg:
		m.width = v.Width
		return m, nil
	case closedMsg:
		return m, tea.Quit
	case tea.KeyMsg:
		if v.String() == "ctrl+c" || v.String() == "q" {
			return m, tea.Interrupt
		}
	}
	// Non-Update messages (key presses, resize, stray ticks) fall through
	// here. They must NOT return recvCmd: the channel read is re-armed by
	// every `case Update` branch, so exactly one recvCmd is always in
	// flight. Spawning another from a key press would leak a blocked reader
	// goroutine per keystroke. TestSpinnerKeepsConsumingAfterKeyPress guards
	// that updates keep flowing across keystrokes.
	return m, nil
}

func (m *model) recordError(line errLine) {
	m.errs = append(m.errs, line)
	for len(m.errs) > maxErrorSlots {
		m.evictError()
	}
}

func (m *model) evictError() {
	counts := make(map[string]int, len(m.errs))
	for _, e := range m.errs {
		counts[e.agent]++
	}
	drop := 0
	for i, e := range m.errs {
		if counts[e.agent] > 1 {
			drop = i
			break
		}
	}
	m.errs = append(m.errs[:drop], m.errs[drop+1:]...)
	m.errHidden++
}

var (
	styleHeader = render.StyleHeader
	styleMuted  = render.StyleMuted
	styleAgent  = render.StyleSoft
	styleRail   = render.StyleRail
	styleActive = render.StyleAccent
	styleDone   = render.StyleSuccess
	styleErr    = render.StyleError
)

const (
	pathMax     = 70
	viewMax     = 100
	serverLabel = "server"
	barMin      = 8
	barMax      = 44
	resultWidth = 20 // "1234 new · 12 errors"
)

func (m model) View() string {
	var b strings.Builder
	width := m.viewWidth()

	title := styleHeader.Render("prosa sync")
	clock := styleMuted.Render(m.clock())
	room := width - lipgloss.Width(title) - lipgloss.Width(clock) - 2
	if m.opts.Banner != "" {
		title += styleMuted.Render(truncateWidth(" · "+m.opts.Banner, room))
	}
	gap := max(width-lipgloss.Width(title)-lipgloss.Width(clock), 2)
	b.WriteString(title + strings.Repeat(" ", gap) + clock + "\n")
	b.WriteString(styleRail.Render(strings.Repeat("─", width)) + "\n")

	label, most := len(serverLabel), 1
	for _, a := range m.agents {
		label, most = max(label, lipgloss.Width(a.name)), max(most, a.total)
	}
	count := 2*len(fmt.Sprint(most)) + 1
	bar := min(width-2-label-2-2-count-2-resultWidth, barMax)
	if bar < barMin {
		bar = 0
	}
	row := func(glyph, name string, total, ended, scale int, result string) {
		counted := fmt.Sprint(total)
		if ended < total {
			counted = fmt.Sprintf("%d/%d", ended, total)
		}
		line := glyph + " " + styleAgent.Render(pad(name, label)) + "  "
		if bar > 0 {
			line += progressBar(ended, total, scale, bar) + "  "
		}
		line += strings.Repeat(" ", max(count-len(counted), 0)) + counted
		if result != "" {
			line += "  " + result
		}
		b.WriteString(line + "\n")
	}
	for _, a := range m.agents {
		glyph := styleMuted.Render("·")
		switch {
		case a.finishedCount() >= a.total && a.errCount > 0:
			glyph = styleErr.Render("✗")
		case a.finishedCount() >= a.total:
			glyph = styleDone.Render("✓")
		case m.active != nil && m.activePhase == PhaseLocal && m.active.Agent == a.name:
			glyph = styleActive.Render(m.spin.View())
		}
		row(glyph, a.name, a.total, a.finishedCount(), most, results(a.phaseCounts, "new"))
	}
	if m.opts.RemoteEnabled {
		ps := m.remote
		glyph, state := styleMuted.Render("·"), "waiting"
		switch {
		case ps.finished && ps.unavailable:
			glyph, state = styleErr.Render("✗"), "unavailable"
		case ps.failed:
			glyph, state = styleErr.Render("✗"), "comparison failed"
		case ps.finished && ps.errCount > 0:
			glyph, state = styleErr.Render("✗"), "incomplete"
		case ps.finished:
			glyph, state = styleDone.Render("✓"), "up to date"
		case ps.started:
			glyph, state = styleActive.Render(m.spin.View()), "comparing"
		}
		if ps.determinate && ps.total > 0 && !ps.unavailable && !ps.failed {
			row(glyph, serverLabel, ps.total, ps.finishedCount(), max(most, ps.total), results(ps.phaseCounts, "sent"))
		} else {
			b.WriteString(glyph + " " + styleAgent.Render(pad(serverLabel, label)) + "  " + styleMuted.Render(state) + "\n")
		}
	}

	if m.active != nil && !m.phaseFor(m.activePhase).finished {
		path := shortPath(render.Visible(m.active.Path))
		b.WriteString("\n  " + styleMuted.Render(truncateWidth(m.active.Agent+" · "+path, width-2)) + "\n")
	}

	if len(m.errs) > 0 {
		b.WriteString("\n" + styleErr.Render("errors") + "\n")
	}
	if m.errHidden > 0 {
		fmt.Fprintf(&b, "  %s\n", styleMuted.Render(fmt.Sprintf("+%d earlier errors hidden", m.errHidden)))
	}
	for _, e := range m.errs {
		fmt.Fprintf(&b, "  %s%s\n", styleAgent.Render(pad(e.agent, errMsgIndent-2)),
			styleMuted.Render(truncateWidth(shortPath(render.Visible(e.path)), m.errMsgBudget())))
		msg := e.msg
		if e.path != "" {
			msg = strings.ReplaceAll(msg, e.path, "…") // the line above says it
		}
		fmt.Fprintf(&b, "%s%s\n", strings.Repeat(" ", errMsgIndent),
			styleErr.Render(truncateWidth(render.Visible(msg), m.errMsgBudget())))
	}

	return b.String()
}

// clock is how far the run is, how long it has taken and how long it still needs.
func (m model) clock() string {
	ps := m.phaseFor(m.activePhase)
	var elapsed time.Duration
	for _, p := range []phaseState{m.local, m.remote} {
		switch {
		case p.finished:
			elapsed += p.elapsed
		case p.started && !p.start.IsZero():
			elapsed += nowFn().Sub(p.start)
		}
	}
	text := humanDur(elapsed)
	if ps.started && !ps.finished && ps.determinate && ps.total > 0 {
		text = fmt.Sprintf("%d of %d · %s", ps.finishedCount(), ps.total, text)
		if left := phaseETA(ps); left != "" {
			text += " · " + left + " left"
		}
	}
	return text
}

// results says what came of the sessions so far. Those that did not change go unsaid.
func results(c phaseCounts, verb string) string {
	var parts []string
	if c.done > 0 {
		parts = append(parts, styleDone.Render(fmt.Sprintf("%d %s", c.done, verb)))
	}
	if c.errCount > 0 {
		noun := "errors"
		if c.errCount == 1 {
			noun = "error"
		}
		parts = append(parts, styleErr.Render(fmt.Sprintf("%d %s", c.errCount, noun)))
	}
	return strings.Join(parts, styleMuted.Render(" · "))
}

// progressBar draws a track as long as total is next to scale, filled up to ended. All
// tracks full, the rows are a chart of the sessions per agent.
func progressBar(ended, total, scale, width int) string {
	track := min(max(width*total/max(scale, 1), 1), width)
	full := min(track*ended/max(total, 1), track)
	return styleActive.Render(strings.Repeat("━", full)) +
		styleRail.Render(strings.Repeat("─", track-full)) + strings.Repeat(" ", width-track)
}

func pad(s string, n int) string {
	return s + strings.Repeat(" ", max(n-lipgloss.Width(s), 0))
}

func (m model) viewWidth() int {
	if m.width <= 0 {
		return defaultWidth
	}
	return min(m.width, viewMax)
}

// errMsgBudget returns columns available for an error-detail line (terminal
// width minus indent), floored at 8 so tiny TTYs still show something.
func (m model) errMsgBudget() int {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	budget := w - errMsgIndent
	if budget < 8 {
		budget = 8
	}
	return budget
}

// truncateWidth clips s to at most n display columns, appending "…" when cut.
// Kept local rather than re-exporting render.truncateWidth.
func truncateWidth(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	var b strings.Builder
	limit := n - 1
	for _, r := range s {
		next := string(r)
		if lipgloss.Width(b.String())+lipgloss.Width(next) > limit {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + "…"
}

func phaseETA(ps *phaseState) string {
	completed := ps.finishedCount()
	if completed == 0 || ps.total <= 0 {
		return ""
	}
	elapsed := nowFn().Sub(ps.start)
	rate := float64(completed) / elapsed.Seconds()
	if elapsed <= 0 || rate <= 0 {
		return ""
	}
	remaining := time.Duration(float64(ps.total-completed) / rate * float64(time.Second))
	if remaining < 0 {
		remaining = 0
	}
	return humanDur(remaining)
}

func humanDur(d time.Duration) string {
	if d < time.Second {
		return "0s"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		m := int(d.Minutes())
		s := int(d.Seconds()) - m*60
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	h := int(d.Hours())
	m := int(d.Minutes()) - h*60
	return fmt.Sprintf("%dh%02dm", h, m)
}

// shortPath truncates from the left so the session-id tail is preserved.
func shortPath(p string) string {
	if len(p) <= pathMax {
		return p
	}
	keep := pathMax - 1
	tail := p[len(p)-keep:]
	if i := strings.IndexAny(tail, "/"+string(filepath.Separator)); i >= 0 {
		tail = tail[i:]
	}
	return "…" + tail
}

// ErrCanceled is a run interrupted by a key or a signal.
var ErrCanceled = errors.New("canceled")

// Run blocks until all phases finish or the updates channel is closed.
// Does not use the alternate screen so the final frame remains visible after exit.
func Run(ctx context.Context, items []Item, updates <-chan Update, opts Options) error {
	p := tea.NewProgram(newModel(items, updates, opts), tea.WithContext(ctx))
	defer func() { _ = p.ReleaseTerminal() }()
	return syncResult(p.Run())
}

func syncResult(final tea.Model, err error) error {
	// Bubble Tea also sends QuitMsg for SIGTERM, with no error.
	if errors.Is(err, tea.ErrInterrupted) || (err == nil && !final.(model).finished()) {
		return ErrCanceled
	}
	return err
}
