package render

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"

	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

const (
	snippetMarkStart = "«"
	snippetMarkEnd   = "»"
	// searchTimeWidth fits "Yesterday 15:04".
	searchTimeWidth = 15
)

type SearchOptions struct {
	Interactive bool
	Remote      bool
	// Cut says that more sessions match than there are hits.
	Cut   bool
	Width int
	// DeviceLabels maps device_id → friendly_name so search hits show
	// "Studio M4" instead of the raw fingerprint hex.
	DeviceLabels map[string]string
	// HideProject drops the project segment from the meta line. The
	// timeline/search context line already names the project when the
	// caller is scoped.
	HideProject bool
	// HideDevice drops the device segment from the meta line — used
	// when every hit shares the same device (cardinality 1).
	HideDevice bool
}

// SearchHits prints one block per hit: the session, the text that matched with its terms
// highlighted, and where to find the session again.
func SearchHits(w io.Writer, hits []store.SearchHit, now time.Time, interactive bool) error {
	return SearchHitsWithOptions(w, hits, now, SearchOptions{Interactive: interactive, Width: 80})
}

func SearchHitsWithOptions(w io.Writer, hits []store.SearchHit, now time.Time, opts SearchOptions) error {
	if opts.Width <= 0 {
		opts.Width = 80
	}
	if !opts.Interactive {
		for _, h := range hits {
			searchHitPlain(w, h)
		}
		return nil
	}
	shares := make([]Share, len(hits))
	for i, h := range hits {
		shares[i] = Share{Label: projectLabel(visibleSession(h.Session)), Count: 1}
	}
	colors := projectColors(mergeShares(shares))
	opts.Width = min(opts.Width, viewMaxWidth)
	for _, h := range hits {
		searchHitTTY(w, h, now, colors, opts)
		fmt.Fprintln(w)
	}
	count := "1 match"
	if len(hits) != 1 {
		count = fmt.Sprintf("%d matches", len(hits))
	}
	if opts.Cut && opts.Remote {
		count = fmt.Sprintf("%d+ matches", len(hits))
	} else if opts.Cut {
		count = "best " + count
	}
	show := "prosa show <id>"
	if opts.Remote {
		show += " --remote"
	}
	footer := fmt.Sprintf("%s · `%s`", count, show)
	if lipgloss.Width(hint(footer+" opens one")) <= opts.Width {
		footer += " opens one · add `--around <turn-id>` for context"
	} else if lipgloss.Width(hint(footer)) > opts.Width {
		footer = fmt.Sprintf("%s\n`%s`", count, show)
	}
	fmt.Fprintln(w, fitHint(footer, opts.Width))
	return nil
}

func searchHitPlain(w io.Writer, h store.SearchHit) {
	s := visibleSession(h.Session)
	project := projectLabel(s)
	if s.ProjectPath != nil {
		project = *s.ProjectPath
	}
	turn := "-"
	if h.Turn > 0 {
		turn = strconv.Itoa(h.Turn)
	}
	fmt.Fprintf(
		w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
		s.ID,
		s.Agent,
		project,
		s.StartedAt.Local().Format("2006-01-02 15:04"),
		Visible(h.Role),
		flattenSnippet(h.Snippet),
		turn,
	)
}

func searchHitTTY(w io.Writer, h store.SearchHit, now time.Time, colors ProjectColors, opts SearchOptions) {
	s := visibleSession(h.Session)
	indent := strings.Repeat(" ", searchTimeWidth+2)
	width := max(opts.Width-len(indent), 12)

	title := sessionTitle(s)
	snippet := normalizeDisplayText(h.Snippet)
	matched := title != NoPromptPlaceholder && flattenSnippet(snippet) == title
	switch {
	case title == NoPromptPlaceholder:
		title = StyleMuted.Render(title)
	case matched:
		title = highlightSnippet(truncateMarkedSnippet(snippet, width), StyleHeader)
	default:
		title = StyleHeader.Render(truncateWidth(title, width))
	}
	when := padRight(searchTimeLabel(s.StartedAt.Local(), now.Local()), searchTimeWidth)
	fmt.Fprintf(w, "%s  %s\n", StyleMuted.Render(when), title)

	if !matched {
		role := speaker(h.Role, s)
		if h.Kind == session.KindToolResult && h.ToolName != "" {
			role = Visible(h.ToolName)
		}
		role = truncateWidth(role, min(24, max(width-14, 1)))
		text := truncateMarkedSnippet(snippet, max(width-lipgloss.Width(role)-2, 12))
		fmt.Fprintf(w, "%s%s  %s\n", indent, StyleSoft.Render(role), highlightSnippet(text, lipgloss.NewStyle()))
	}

	// Reserve the matching turn before fitting optional metadata.
	turn, available := "", width
	if h.Turn > 0 {
		turn = fmt.Sprintf("turn %d", h.Turn)
		available -= len(turn) + 3
	}
	around := ""
	agent := agentLabel(s.Agent)
	separate := false
	if h.TurnID > 0 {
		around = fmt.Sprintf("--around %d", h.TurnID)
		if opts.Remote {
			around += " --remote"
		}
		// Keep both the agent and the argument readable on narrow terminals.
		separate = available < lipgloss.Width(agent)+len(around)+3
		if !separate {
			available -= len(around) + 3
		}
	}
	var facts []string
	used := 0
	add := func(st lipgloss.Style, text string) {
		n := lipgloss.Width(text)
		if len(facts) > 0 {
			n += 3
		}
		if text != "" && used+n <= available {
			facts = append(facts, st.Render(text))
			used += n
		}
	}
	if !opts.HideProject {
		label := projectLabel(s)
		add(colors.style(label), fitProjectLabel(label, available-lipgloss.Width(agent)-3))
	}
	add(StyleMuted, agent)
	if !opts.HideDevice {
		add(StyleMuted, DeviceLabel(opts.DeviceLabels, s.DeviceID))
	}
	if turn != "" {
		facts = append(facts, StyleMuted.Render(turn))
	}
	if around != "" && !separate {
		facts = append(facts, StyleMuted.Render(around))
	}
	meta := strings.Join(facts, StyleMuted.Render(" · "))
	if separate {
		fmt.Fprintf(w, "%s%s\n", indent, meta)
		indent = indent[:min(len(indent), max(0, opts.Width-len(around)))]
		width = opts.Width - len(indent)
		meta = StyleMuted.Render(around)
	}
	if gap := width - lipgloss.Width(meta) - lipgloss.Width(s.ID); gap >= 2 {
		fmt.Fprintf(w, "%s%s%s%s\n", indent, meta, strings.Repeat(" ", gap), StyleMuted.Render(s.ID))
		return
	}
	idIndent := min(len(indent), max(0, opts.Width-lipgloss.Width(s.ID)))
	fmt.Fprintf(w, "%s%s\n%s%s\n", indent, meta, indent[:idIndent], StyleMuted.Render(s.ID))
}

// highlightSnippet renders the marked terms of s in the match style and the text around
// them in base.
func highlightSnippet(s string, base lipgloss.Style) string {
	var b strings.Builder
	rest := s
	for {
		i := strings.Index(rest, snippetMarkStart)
		if i < 0 {
			b.WriteString(base.Render(rest))
			return b.String()
		}
		j := strings.Index(rest[i+len(snippetMarkStart):], snippetMarkEnd)
		if j < 0 {
			b.WriteString(base.Render(rest))
			return b.String()
		}
		b.WriteString(base.Render(rest[:i]))
		match := rest[i+len(snippetMarkStart) : i+len(snippetMarkStart)+j]
		b.WriteString(StyleMatch.Render(match))
		rest = rest[i+len(snippetMarkStart)+j+len(snippetMarkEnd):]
	}
}

// truncateMarkedSnippet fits a «»-marked snippet into n display
// columns while keeping the first match visible: when the match sits
// past the cut, the window shifts left so roughly a third of context
// precedes it. Marker pairs survive truncation so highlights stay
// attached to the matched text.
func truncateMarkedSnippet(s string, n int) string {
	if n <= 0 {
		return ""
	}
	s = normalizeDisplayText(s)
	if s == "" {
		return s
	}

	type markedRune struct {
		r      rune
		w      int
		marked bool
	}
	var runes []markedRune
	marked := false
	total := 0
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], snippetMarkStart):
			marked = true
			i += len(snippetMarkStart)
		case strings.HasPrefix(s[i:], snippetMarkEnd):
			marked = false
			i += len(snippetMarkEnd)
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			w := lipgloss.Width(string(r))
			runes = append(runes, markedRune{r: r, w: w, marked: marked})
			total += w
			i += size
		}
	}
	if total <= n {
		return s
	}

	firstMatch := 0
	for i, mr := range runes {
		if mr.marked {
			firstMatch = i
			break
		}
	}
	widthBefore := 0
	for _, mr := range runes[:firstMatch] {
		widthBefore += mr.w
	}
	start := 0
	if widthBefore > n*2/3 {
		keepBefore := n / 3
		trim := widthBefore - keepBefore
		for start < firstMatch && trim > 0 {
			trim -= runes[start].w
			start++
		}
	}

	var b strings.Builder
	budget := n
	if start > 0 {
		b.WriteString("…")
		budget--
	}
	inMark := false
	used := 0
	i := start
	for ; i < len(runes); i++ {
		mr := runes[i]
		// Hold one column back for the trailing ellipsis unless this
		// rune is the last one and closes the line exactly.
		reserve := 0
		if i+1 < len(runes) {
			reserve = 1
		}
		if used+mr.w > budget-reserve {
			break
		}
		if mr.marked && !inMark {
			b.WriteString(snippetMarkStart)
			inMark = true
		}
		if !mr.marked && inMark {
			b.WriteString(snippetMarkEnd)
			inMark = false
		}
		b.WriteRune(mr.r)
		used += mr.w
	}
	if inMark {
		b.WriteString(snippetMarkEnd)
	}
	if i < len(runes) {
		b.WriteString("…")
	}
	return b.String()
}

// flattenSnippet strips the FTS5 markers entirely for non-TTY output so
// shell pipelines see plain text.
func flattenSnippet(s string) string {
	s = strings.ReplaceAll(s, snippetMarkStart, "")
	s = strings.ReplaceAll(s, snippetMarkEnd, "")
	return normalizeDisplayText(s)
}

// normalizeDisplayText flattens whitespace runs to single spaces, shows
// control characters and drops other non-printable runes so row content
// can render inside literal quotes without escaping.
func normalizeDisplayText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, Visible(strings.Join(strings.Fields(s), " ")))
}

func searchTimeLabel(t, now time.Time) string {
	day := DayHeader(t, now)
	switch day {
	case "Today", "Yesterday":
		return day + " " + t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("Jan 02 15:04")
	}
	return t.Format("Jan 02, 2006")
}
