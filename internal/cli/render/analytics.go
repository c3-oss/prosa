package render

import (
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

// Analytics writes a report. In a terminal it is a chart or a table with bars, fitted to
// width; elsewhere the same data is tab-separated with no styling so shell pipelines
// parse it trivially.
func Analytics(w io.Writer, r store.AnalyticsResult, interactive bool, width int) error {
	if !interactive {
		return analyticsPlain(w, r)
	}
	if len(r.Rows) == 0 {
		fmt.Fprintln(w, "no rows")
		return nil
	}
	if width <= 0 {
		width = 80
	}
	width = min(width, viewMaxWidth)
	switch {
	case isHeatmapResult(r):
		return analyticsHeatmapTTY(w, r, width)
	case sameHeaders(r.Headers, []string{"HOUR", "SESSIONS"}):
		return analyticsHoursTTY(w, r, width)
	case slices.Contains(r.Headers, "TOTAL"):
		return analyticsUsageTTY(w, r, width)
	}
	analyticsTableTTY(w, r, width)
	return nil
}

func analyticsTableTTY(w io.Writer, r store.AnalyticsResult, width int) {
	l := tableLayout{width: width, bar: -1}
	for _, primary := range []string{"USES", "CHILDREN", "SESSIONS"} {
		if l.bar = slices.Index(r.Headers, primary); l.bar >= 0 {
			break
		}
	}
	cols := make([]TableColumn, len(r.Headers))
	for i, h := range r.Headers {
		cols[i] = TableColumn{Header: h, Right: isNumericCol(h), shrink: !isNumericCol(h) && h != "SESSION" && h != "STARTED"}
	}
	project := slices.Index(r.Headers, "PROJECT")
	var shares []Share
	rows := make([][]TableCell, 0, len(r.Rows))
	for _, row := range r.Rows {
		cells := make([]TableCell, min(len(row.Values), len(cols)))
		for i := range cells {
			cells[i] = analyticsCell(r.Headers[i], toString(row.Values[i]))
		}
		if l.bar >= 0 && l.bar < len(cells) {
			cells[l.bar].Style = StyleHeader
			n := parseInt(row.Values[l.bar])
			l.bars = append(l.bars, float64(n))
			if project >= 0 {
				shares = append(shares, Share{cells[project].Text, int(n)})
			}
		}
		rows = append(rows, cells)
	}
	if project >= 0 {
		colors := projectColors(mergeShares(shares))
		for _, s := range shares {
			l.hues = append(l.hues, colors.style(s.Label))
		}
	}
	tableTTY(w, cols, rows, l)
}

// analyticsCell applies the TTY-only humanizations: numeric columns
// get thousands separators and the accent tone, PROJECT collapses git
// remotes to owner/repo and $HOME paths to ~, STARTED becomes local
// wall-clock time, EST_COST_USD reads as dollars. Plain output keeps
// the raw values.
func analyticsCell(header, s string) TableCell {
	switch header {
	case "PROJECT":
		return Cell(displayProject(s))
	case "STARTED":
		return TableCell{Text: displayTimestamp(s), Style: StyleMuted}
	case "EST_COST_USD":
		return Cell(formatCost(s))
	case "AGENT", "DEVICE":
		return TableCell{Text: s, Style: StyleSoft}
	case "SESSION":
		return TableCell{Text: s, Style: StyleMuted}
	}
	if isNumericCol(header) {
		return Cell(formatNumericText(s))
	}
	return Cell(s)
}

func formatNumericText(s string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return s
	}
	return formatInt(n)
}

// displayProject rewrites a project identity for reading: git remotes
// collapse to "owner/repo", home-anchored paths abbreviate to ~.
func displayProject(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "/") {
		return AbbreviateHome(s)
	}
	if n := NormalizeRemote(s); n != "" {
		return n
	}
	return s
}

// AbbreviateHome rewrites an absolute path under $HOME to the ~ form.
func AbbreviateHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+"/") {
		return "~" + p[len(home):]
	}
	return p
}

// displayTimestamp renders an RFC3339 instant as local wall-clock
// time, day-grained like the rest of the CLI. Unparseable values pass
// through untouched.
func displayTimestamp(s string) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04")
}

type usageRow struct {
	name     string
	sessions int64
	measured int64 // -1 when the report does not say
	total    int64
	details  []usageDetail
	cost     string
	coverage session.CostSummary
}

type usageDetail struct {
	name   string
	tokens int64
}

// analyticsUsageTTY writes the tokens and the cost of each agent or model, and their sum.
func analyticsUsageTTY(w io.Writer, r store.AnalyticsResult, width int) error {
	rows := parseUsageRows(r)
	sum := usageRow{name: "total"}
	costs := make([]session.CostSummary, 0, len(rows))
	measured := false
	l := tableLayout{width: width, total: len(rows) > 1}
	for _, row := range rows {
		sum.sessions += row.sessions
		sum.measured += row.measured
		sum.total += row.total
		measured = measured || row.measured >= 0 && row.measured != row.sessions
		costs = append(costs, row.coverage)
		l.bars = append(l.bars, float64(row.total))
	}
	if l.total {
		sum.coverage = pricing.CombineCosts(costs...)
		if sum.coverage.USD != nil {
			sum.cost = strconv.FormatFloat(*sum.coverage.USD, 'f', 4, 64)
		}
		rows = append(rows, sum)
	}

	cols := []TableColumn{{Header: r.Headers[0], shrink: true}, {Header: "SESSIONS", Right: true}}
	if measured {
		cols = append(cols, TableColumn{Header: "MEASURED", Right: true})
	}
	l.bar = len(cols)
	cols = append(cols, TableColumn{Header: "TOKENS", Right: true}, TableColumn{Header: "COST", Right: true})
	cells := make([][]TableCell, len(rows))
	for i, row := range rows {
		style := StyleSoft
		sessions := formatInt(row.sessions)
		if l.total && i == len(rows)-1 {
			style = StyleMuted
			if r.Headers[0] == "MODEL" {
				// A session can use several models. Only the per-model counts are known.
				sessions = ""
			}
		}
		cells[i] = []TableCell{{row.name, style}, Cell(sessions)}
		if measured {
			cells[i] = append(cells[i], Cell(formatInt(row.measured)))
		}
		cost := Cell(formatCostStatus(row.cost, row.coverage.Status))
		if row.cost == "" {
			cost.Style = StyleMuted
		}
		cells[i] = append(cells[i], TableCell{formatInt(row.total), StyleHeader}, cost)
	}
	tableTTY(w, cols, cells, l)

	fmt.Fprintln(w)
	name := 0
	for _, row := range rows {
		if len(row.details) > 0 {
			name = max(name, lipgloss.Width(row.name))
		}
	}
	name = min(name, width/2)
	write, room := formatInt, width-name-2
	for _, row := range rows {
		if lipgloss.Width(row.text(formatInt)) > room {
			write = compactInt
		}
	}
	for _, row := range rows {
		if len(row.details) > 0 {
			fmt.Fprintln(w, StyleMuted.Render(padTrunc(row.name, name)+"  "+truncateWidth(row.text(write), room)))
		}
	}
	return nil
}

func (u usageRow) text(write func(int64) string) string {
	parts := make([]string, len(u.details))
	for i, d := range u.details {
		parts[i] = d.name + " " + write(d.tokens)
	}
	return strings.Join(parts, " · ")
}

func parseUsageRows(r store.AnalyticsResult) []usageRow {
	out := make([]usageRow, 0, len(r.Rows))
	for _, row := range r.Rows {
		u := usageRow{measured: -1}
		for i, v := range row.Values {
			if i == 0 {
				u.name = toString(v)
				continue
			}
			if i >= len(r.Headers) {
				break
			}
			switch h := r.Headers[i]; h {
			case "SESSIONS":
				u.sessions = parseInt(v)
			case "MEASURED":
				u.measured = parseInt(v)
			case "TOTAL":
				u.total = parseInt(v)
			case "INPUT", "OUTPUT", "CACHED":
				u.details = append(u.details, usageDetail{strings.ToLower(h), parseInt(v)})
			case "EST_COST_USD":
				u.cost = toString(v)
			case "COST_STATUS":
				u.coverage.Status = toString(v)
			case "PRICED_TOKENS":
				u.coverage.PricedTokens = parseInt(v)
			case "UNPRICED_TOKENS":
				u.coverage.UnpricedTokens = parseInt(v)
			}
		}
		if usd, err := strconv.ParseFloat(strings.TrimSpace(u.cost), 64); err == nil {
			u.coverage.USD = &usd
			if u.coverage.Status == "" {
				u.coverage.Status = session.CostEstimated
			}
		} else if u.coverage.UnpricedTokens == 0 {
			u.coverage.UnpricedTokens = u.total
		}
		out = append(out, u)
	}
	return out
}

func analyticsPlain(w io.Writer, r store.AnalyticsResult) error {
	fmt.Fprintln(w, strings.Join(r.Headers, "\t"))
	for _, row := range r.Rows {
		strs := make([]string, len(row.Values))
		for i, v := range row.Values {
			strs[i] = toString(v)
		}
		fmt.Fprintln(w, strings.Join(strs, "\t"))
	}
	return nil
}

func isNumericCol(name string) bool {
	switch name {
	case "SESSIONS", "TURNS", "USES", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "EST_COST_USD",
		"PARENTS", "CHILDREN", "MAX_FANOUT":
		return true
	}
	return false
}

func isHeatmapResult(r store.AnalyticsResult) bool {
	return sameHeaders(r.Headers, []string{"DATE", "SESSIONS"})
}

func sameHeaders(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func parseInt(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	default:
		n, _ := strconv.ParseInt(strings.TrimSpace(fmt.Sprintf("%v", x)), 10, 64)
		return n
	}
}

func formatInt(n int64) string {
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

// formatCost renders an estimated USD amount for reading: grouped
// dollars, two decimal places. Values that fail to parse keep the raw
// text so no information silently disappears.
func formatCost(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return "n/a"
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return "$" + t
	}
	cents := int64(math.Round(f * 100))
	return fmt.Sprintf("$%s.%02d", formatInt(cents/100), cents%100)
}

func toString(v any) string {
	return Visible(fmt.Sprint(v))
}

func formatCostStatus(value, status string) string {
	label := formatCost(value)
	if strings.TrimSpace(value) == "" {
		return label
	}
	switch status {
	case session.CostEstimated:
		return "~" + label
	case session.CostPartial:
		return label + " (partial)"
	}
	return label
}
