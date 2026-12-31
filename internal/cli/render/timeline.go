// Package render formats the prosa timeline for both interactive
// terminals (Lipgloss colors, day-grouped headers, active markers) and
// non-interactive sinks (pipes/redirects/scripts — plain tab-separated
// rows without escape codes).
package render

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/c3-oss/prosa/pkg/session"
)

type TimelineLayout int

const (
	TimelineScoped TimelineLayout = iota
	TimelineGlobal
)

type TimelineItem struct {
	Session session.Session
	Tools   []session.ToolUsage
}

type TimelineOptions struct {
	Interactive bool
	Width       int
	Layout      TimelineLayout
	// Slots controls scope-aware column suppression. Callers must set
	// this explicitly (via ResolveSlots); leaving it zero means
	// "render no device, no project" — which is intentional but rare,
	// so the convenience wrapper Timeline() always passes both true
	// for backward compatibility.
	Slots RowSlots
	// DeviceLabels maps device_id → friendly_name; the row uses it via
	// DeviceLabel(...) so the column shows "Studio M4" instead of the
	// raw hex fingerprint. Nil is OK — the fallback handles it.
	DeviceLabels map[string]string
	// Title names the window in the totals below the last day.
	Title string
	// Hint is what to do next, with commands between backticks.
	Hint string
}

// Timeline writes sessions to w grouped by day with Lipgloss colors when
// interactive == true, or as plain tab-separated lines otherwise.
func Timeline(w io.Writer, sessions []session.Session, now time.Time, interactive bool) error {
	items := make([]TimelineItem, len(sessions))
	for i := range sessions {
		items[i] = TimelineItem{Session: sessions[i]}
	}
	return TimelineItems(w, items, now, TimelineOptions{
		Interactive: interactive,
		Width:       80,
		Layout:      TimelineScoped,
		Slots:       RowSlots{Device: true, Project: true},
	})
}

func TimelineItems(w io.Writer, items []TimelineItem, now time.Time, opts TimelineOptions) error {
	if !opts.Interactive {
		sessions := make([]session.Session, len(items))
		for i := range items {
			sessions[i] = items[i].Session
		}
		return TimelinePlain(w, sessions)
	}
	if len(items) == 0 {
		return nil
	}
	items = slices.Clone(items)
	for i := range items {
		items[i].Session = visibleSession(items[i].Session)
	}
	v := newTimelineView(items, now.Local(), opts)
	byDay, total := runningTime(items)

	days := 0
	var previous time.Time
	for from := 0; from < len(items); days++ {
		day := localDay(items[from].Session.StartedAt)
		to := from + 1
		for to < len(items) && localDay(items[to].Session.StartedAt).Equal(day) {
			to++
		}
		if from > 0 {
			fmt.Fprint(w, dayGap)
		}
		// Rows are newest first. An overnight session may be the next day's only activity.
		if next := day.AddDate(0, 0, 1); byDay[next] > 0 && !next.Equal(previous) {
			v.day(w, next, nil, byDay[next])
			fmt.Fprint(w, dayGap)
			days++
		}
		v.day(w, day, items[from:to], byDay[day])
		previous = day
		for _, item := range items[from:to] {
			fmt.Fprintln(w)
			v.row(w, item)
		}
		from = to
	}
	if days > 1 || len(items) > closingMinRows {
		v.closing(w, items, total)
	}
	if opts.Hint != "" {
		fmt.Fprintf(w, "\n%s\n", fitHint(opts.Hint, v.width))
	}
	return nil
}

const (
	// viewMaxWidth keeps a row's title and its numbers within one glance on a very wide
	// terminal.
	viewMaxWidth = 120
	// closingMinRows is how many rows of one day push its header off the screen.
	closingMinRows = 8
	// tokensMinWidth is the narrowest view with a column for tokens.
	tokensMinWidth = 72

	// dayGap is wider than the empty line between two sessions, so that a day reads as one.
	dayGap = "\n\n"

	projectMaxWidth  = 28
	projectMinWidth  = 12
	titleMinWidth    = 40
	durationMinWidth = 7
	tokensWidth      = 6
)

type timelineView struct {
	opts          TimelineOptions
	now           time.Time
	width         int
	project       int // width of the project column, 0 without one
	durationWidth int
	tokens        bool
	colors        ProjectColors
	labels        map[string]string // full project label -> the one that fits
}

func newTimelineView(items []TimelineItem, now time.Time, opts TimelineOptions) timelineView {
	if opts.Width <= 0 {
		opts.Width = 80
	}
	v := timelineView{opts: opts, now: now, width: min(opts.Width, viewMaxWidth)}
	v.colors = projectColors(v.shares(items))
	var longest time.Duration
	for _, item := range items {
		s := item.Session
		longest = max(longest, s.LastActivityAt.Sub(s.StartedAt))
		v.tokens = v.tokens || v.width >= tokensMinWidth && sessionTokens(s) > 0
	}
	// Leave a space between even a truncated prompt and the longest duration.
	v.durationWidth = max(durationMinWidth, 1+len(shortDuration(longest)))
	if opts.Slots.Project {
		var labels []string
		agents := 0
		for _, item := range items {
			labels = append(labels, opts.Slots.projectName(item.Session))
			agents = max(agents, lipgloss.Width(agentLabel(item.Session.Agent)))
		}
		room := v.width - v.left() - v.right() - titleMinWidth - 2
		v.labels, v.project = fitProjectLabels(labels, min(max(room, projectMinWidth), projectMaxWidth))
		v.project = max(v.project, min(agents, projectMinWidth)) // the agent stands below the project
	}
	return v
}

// left is the width of the time and of the active mark.
func (v timelineView) left() int { return len("15:04 ") + 2 }

// right is the width of the numbers.
func (v timelineView) right() int {
	if v.tokens {
		return v.durationWidth + tokensWidth + 1
	}
	return v.durationWidth
}

func (v timelineView) shares(items []TimelineItem) []Share {
	out := make([]Share, len(items))
	for i, item := range items {
		out[i] = Share{Label: v.opts.Slots.projectName(item.Session), Count: 1}
	}
	return mergeShares(out)
}

// day writes the heading of one day: its name, what happened in it, and how its sessions
// divide between projects.
func (v timelineView) day(w io.Writer, day time.Time, items []TimelineItem, running time.Duration) {
	name, date := dayTitle(day, v.now)
	title := StyleHeader.Render(name) + "  " + StyleMuted.Render(date)
	if len(items) == 0 {
		fmt.Fprintln(w, spread(title, []fact{{text: "continued"}, {text: shortDuration(running) + " running"}}, v.width))
		return
	}
	fmt.Fprintln(w, spread(title, v.totals(items, running), v.width))
	if bar := shareBar(v.shares(items), v.colors, v.width); v.opts.Slots.Project && bar != "" {
		fmt.Fprintln(w, bar)
		return
	}
	fmt.Fprintln(w, StyleRail.Render(strings.Repeat("─", v.width)))
}

// row writes one session in two lines: what it was about, and how to find it again.
func (v timelineView) row(w io.Writer, item TimelineItem) {
	s := item.Session
	mark := " "
	if IsActive(s.LastActivityAt, v.now) {
		mark = StyleActive.Render("●")
	}
	indent := v.left()
	first := StyleMuted.Render(s.StartedAt.Local().Format("15:04")) + " " + mark + " "
	second := strings.Repeat(" ", indent)
	agent := agentLabel(s.Agent)
	if v.project > 0 {
		label := v.opts.Slots.projectName(s)
		first += v.colors.style(label).Render(padRight(v.labels[label], v.project)) + "  "
		second += StyleMuted.Render(padTrunc(agent, v.project)) + "  "
		indent += v.project + 2
	}

	title := truncateWidth(sessionTitle(s), v.width-indent-v.right())
	pad := strings.Repeat(" ", max(v.width-indent-v.right()-lipgloss.Width(title), 0))
	if title == NoPromptPlaceholder {
		title = StyleMuted.Render(title)
	}
	numbers := padLeft(shortDuration(s.LastActivityAt.Sub(s.StartedAt)), v.durationWidth)
	if v.tokens {
		numbers += " " + padLeft(compactInt(sessionTokens(s)), tokensWidth)
	}
	fmt.Fprintln(w, first+title+pad+StyleMuted.Render(numbers))

	var details []string
	if v.project == 0 {
		details = append(details, agent)
	}
	if s.ParentSessionID != nil {
		details = append(details, "subagent")
	}
	if v.opts.Slots.Device {
		details = append(details, DeviceLabel(v.opts.DeviceLabels, s.DeviceID))
	}
	if tools := topTools(item.Tools, 3); tools != "" {
		details = append(details, tools)
	}
	id := StyleMuted.Render(s.ID)
	idRoom := v.width - lipgloss.Width(s.ID)
	room := idRoom - indent
	if room < 0 || v.project == 0 && room < lipgloss.Width(agent)+2 {
		fmt.Fprintln(w, second+joinFitting(details, v.width-indent))
		fmt.Fprintln(w, strings.Repeat(" ", max(0, min(v.left(), idRoom)))+id)
		return
	}
	text := joinFitting(details, room-2)
	fmt.Fprintln(w, second+text+strings.Repeat(" ", max(room-lipgloss.Width(text), 0))+id)
}

// joinFitting joins the facts that fit in width, from the first one on.
func joinFitting(facts []string, width int) string {
	text := ""
	for i, fact := range facts {
		if i > 0 {
			fact = " · " + fact
		}
		if lipgloss.Width(text+fact) > width {
			break
		}
		text += fact
	}
	return StyleMuted.Render(text)
}

// closing sums the whole view up below its last row, where the eye is once the command
// ends.
func (v timelineView) closing(w io.Writer, items []TimelineItem, running time.Duration) {
	fmt.Fprint(w, dayGap)
	title := v.opts.Title
	if title == "" {
		title = "Total"
	}
	fmt.Fprintln(w, spread(StyleHeader.Render(title), v.totals(items, running), v.width))
	shares := v.shares(items)
	bar := shareBar(shares, v.colors, v.width)
	if !v.opts.Slots.Project || bar == "" {
		return
	}
	fmt.Fprintln(w, bar)
	for _, line := range shareLegend(shares, v.colors, v.width) {
		fmt.Fprintln(w, line)
	}
}

// totals are the numbers of a heading, the most telling first.
func (v timelineView) totals(items []TimelineItem, running time.Duration) []fact {
	var active int
	var tokens int64
	for _, item := range items {
		s := item.Session
		if IsActive(s.LastActivityAt, v.now) {
			active++
		}
		tokens += sessionTokens(s)
	}
	facts := []fact{{text: plural(len(items), "session")}}
	if active > 0 {
		facts = append(facts, fact{text: fmt.Sprintf("%d active", active), style: StyleSuccess})
	}
	if running >= time.Minute {
		facts = append(facts, fact{text: shortDuration(running) + " running"})
	}
	if tokens > 0 {
		facts = append(facts, fact{text: compactInt(tokens) + " tokens"})
	}
	return facts
}

func pathOnlyProject(s session.Session) string {
	if stringPtrValue(s.ProjectMarker) != "" || stringPtrValue(s.ProjectRemote) != "" {
		return ""
	}
	return stringPtrValue(s.ProjectPath)
}

// projectName is the project of s as rows, bars and legends name it: its path when
// another project has the same label.
func (slots RowSlots) projectName(s session.Session) string {
	label := projectLabel(s)
	if path := pathOnlyProject(s); slots.ambiguous[label] && path != "" {
		return AbbreviateHome(path)
	}
	return label
}

// fitProjectLabels shortens the labels of a view to at most n columns and returns the
// width that they need. Owners go first, unless two projects would then look the same.
func fitProjectLabels(labels []string, n int) (map[string]string, int) {
	out, width := map[string]string{}, 0
	for _, label := range labels {
		out[label] = label
		width = max(width, lipgloss.Width(label))
	}
	if width <= n {
		return out, width
	}
	tails := map[string]int{}
	for label := range out {
		tails[label[strings.LastIndex(label, "/")+1:]]++
	}
	width = 0
	for label := range out {
		short := truncateWidthLeft(label, n)
		if tail := label[strings.LastIndex(label, "/")+1:]; tails[tail] == 1 {
			short = fitProjectLabel(label[strings.LastIndex(label, "/")+1:], n)
		}
		out[label] = short
		width = max(width, lipgloss.Width(short))
	}
	return out, width
}

// fitProjectLabel shortens a project label to n columns keeping the
// distinguishing tail: owner/repo drops the owner first, and whatever
// still overflows truncates from the left per the rendering contract.
func fitProjectLabel(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= n {
		return s
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		if tail := s[i+1:]; tail != "" && lipgloss.Width(tail) <= n {
			return tail
		}
	}
	return truncateWidthLeft(s, n)
}

func truncateWidthLeft(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	runes := []rune(s)
	keep := make([]rune, 0, n)
	width := 0
	for i := len(runes) - 1; i >= 0; i-- {
		rw := lipgloss.Width(string(runes[i]))
		if width+rw > n-1 {
			break
		}
		keep = append(keep, runes[i])
		width += rw
	}
	for l, r := 0, len(keep)-1; l < r; l, r = l+1, r-1 {
		keep[l], keep[r] = keep[r], keep[l]
	}
	return "…" + string(keep)
}

func topTools(tools []session.ToolUsage, limit int) string {
	if len(tools) == 0 || limit <= 0 {
		return ""
	}
	names := make([]string, 0, limit)
	for _, tool := range tools {
		if tool.Name == "" {
			continue
		}
		names = append(names, Visible(tool.Name))
		if len(names) == limit {
			break
		}
	}
	return strings.Join(names, ", ")
}

// TimelinePlain writes tab-separated session summaries.
func TimelinePlain(w io.Writer, sessions []session.Session) error {
	for _, s := range sessions {
		s = visibleSession(s)
		project := "-"
		if s.ProjectPath != nil {
			project = *s.ProjectPath
		}
		first := ""
		if s.FirstPrompt != nil {
			first = Visible(*s.FirstPrompt)
		}
		fmt.Fprintf(
			w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			s.StartedAt.UTC().Format(time.RFC3339),
			s.DeviceID,
			s.Agent,
			project,
			humanDuration(s.LastActivityAt.Sub(s.StartedAt)),
			first,
			s.ID,
		)
	}
	return nil
}

func humanDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dmin", int(d.Minutes()))
	}
	h := int(d.Hours())
	m := int(d.Minutes()) - h*60
	return fmt.Sprintf("%dh%02d", h, m)
}

func padRight(s string, n int) string {
	if lipgloss.Width(s) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-lipgloss.Width(s))
}

func padTrunc(s string, n int) string {
	return padRight(truncateWidth(s, n), n)
}

func truncateWidth(s string, n int) string {
	if n <= 0 {
		return ""
	}
	// With n+1 printable ASCII bytes, the cut is known even for a long line.
	if len(s) > n && strings.IndexFunc(s[:n+1], func(r rune) bool { return r < ' ' || r > '~' }) < 0 {
		return s[:n-1] + "…"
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

func agentLabel(agent string) string {
	switch agent {
	case "claude-code":
		return "claude"
	case "grok-build":
		return "grok"
	default:
		return agent
	}
}
