package render

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func strp(s string) *string { return &s }

func TestTimelineItemsInteractiveRow(t *testing.T) {
	now := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	item := TimelineItem{
		Session: session.Session{
			ID:             "12345678-abcd-4ef0-9012-3456789abcde",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			ProjectPath:    strp("/Users/upsetbit/Projects/c3/c3-oss/prosa"),
			StartedAt:      now.Add(-10 * time.Minute),
			LastActivityAt: now.Add(-5 * time.Minute),
			FirstPrompt:    strp("setup importer\n\ntests"),
		},
		Tools: []session.ToolUsage{
			{Name: "write", Count: 3},
			{Name: "grep", Count: 2},
			{Name: "bash", Count: 1},
			{Name: "read", Count: 1},
		},
	}

	var b bytes.Buffer
	err := TimelineItems(&b, []TimelineItem{item}, now, TimelineOptions{
		Interactive: true,
		Width:       96,
		// Use Global + explicit slots so device + project both render
		// (the scope-aware suppression for Scoped would drop project,
		// and a single item naturally has cardinality 1).
		Layout: TimelineGlobal,
		Slots:  RowSlots{Device: true, Project: true},
	})
	require.NoError(t, err)
	out := b.String()

	lines := strings.Split(out, "\n")
	require.True(t, strings.HasPrefix(lines[0], "Today  Saturday, May 30 "))
	require.True(t, strings.HasSuffix(lines[0], " 1 session · 1 active · 5m running"))
	require.Regexp(t, `^11:50 ● prosa   setup importer tests +5m$`, lines[3])
	require.Regexp(t, `^ {8}claude  laptop · write, grep, bash +12345678-abcd-4ef0-9012-3456789abcde$`, lines[4])
	require.NotContains(t, out, "read")
}

func TestTimelineItemsPlainKeepsStableRows(t *testing.T) {
	now := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	item := TimelineItem{
		Session: session.Session{
			ID:             "s1",
			Agent:          "codex",
			DeviceID:       "laptop",
			ProjectPath:    strp("/work/prosa"),
			StartedAt:      now.Add(-time.Hour),
			LastActivityAt: now.Add(-30 * time.Minute),
			FirstPrompt:    strp("refactor sync logic"),
		},
		Tools: []session.ToolUsage{{Name: "bash", Count: 1}},
	}

	var b bytes.Buffer
	err := TimelineItems(&b, []TimelineItem{item}, now, TimelineOptions{Interactive: false})
	require.NoError(t, err)
	out := b.String()

	want := fmt.Sprintf("%s\tlaptop\tcodex\t/work/prosa\t30min\trefactor sync logic",
		item.Session.StartedAt.UTC().Format(time.RFC3339))
	require.Contains(t, out, want)
	require.NotContains(t, out, "│")
	require.NotContains(t, out, "└")
	require.False(t, strings.Contains(out, "\x1b["), "plain output must not contain ANSI escapes")
}

func TestFitProjectLabelDropsOwnerThenTruncatesLeft(t *testing.T) {
	t.Parallel()

	require.Equal(t, "c3-oss/prosa", fitProjectLabel("c3-oss/prosa", 20))
	require.Equal(t, "mz-operator-1", fitProjectLabel("mz-codes/mz-operator-1", 18))
	// Tail still too long → left truncation keeps the distinguishing end.
	require.Equal(t, "…rator-1", fitProjectLabel("mz-codes/mz-operator-1", 8))
}

func TestTruncateWidthRespectsDisplayCells(t *testing.T) {
	t.Parallel()

	require.Equal(t, "abc…", truncateWidth("abcdef", 4))
	require.Equal(t, "abcd", truncateWidth("abcd", 4))
	require.Equal(t, "abc\u0301…", truncateWidth("abc\u0301def", 4))
	require.Equal(t, "a界…", truncateWidth("a界bc", 4))
	require.Equal(t, "ab\tc…", truncateWidth("ab\tcde", 4))
	require.Equal(t, "\x1b[1mtext\x1b[0m", truncateWidth("\x1b[1mtext\x1b[0m", 4))
}

func TestFitProjectLabels(t *testing.T) {
	t.Parallel()

	labels := []string{"c3-oss/prosa", "northwind/atlas-api"}
	fitted, width := fitProjectLabels(labels, 28)
	require.Equal(t, "northwind/atlas-api", fitted["northwind/atlas-api"])
	require.Equal(t, 19, width)

	fitted, width = fitProjectLabels(labels, 12)
	require.Equal(t, map[string]string{"c3-oss/prosa": "prosa", "northwind/atlas-api": "atlas-api"}, fitted)
	require.Equal(t, 9, width)

	fitted, _ = fitProjectLabels([]string{"northwind/web", "southwind/web"}, 12)
	require.NotEqual(t, fitted["northwind/web"], fitted["southwind/web"], "two projects never share a name")
}

func timelineLines(t *testing.T, items []TimelineItem, now time.Time, opts TimelineOptions) []string {
	t.Helper()
	opts.Interactive = true
	var b bytes.Buffer
	require.NoError(t, TimelineItems(&b, items, now, opts))
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	for _, line := range lines {
		require.LessOrEqual(t, lipgloss.Width(line), max(opts.Width, 45), line)
	}
	return lines
}

func TestTimelineFitsEveryWidth(t *testing.T) {
	now := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	var items []TimelineItem
	for i := range 9 {
		start := now.Add(-time.Duration(i) * 9 * time.Hour)
		items = append(items, TimelineItem{
			Session: session.Session{
				ID: fmt.Sprintf("12345678-abcd-4ef0-9012-34567890000%d", i), Agent: "claude-code", DeviceID: fmt.Sprintf("dev%d", i%2),
				ProjectRemote: strp(fmt.Sprintf("git@github.com:some-long-owner/project-number-%d.git", i)),
				StartedAt:     start, LastActivityAt: start.Add(95 * time.Minute), Usage: &session.TokenUsage{TotalTokens: 1_234_567},
				FirstPrompt: strp(strings.Repeat("日本語 and more ", 20)),
			},
			Tools: []session.ToolUsage{{Name: "Bash"}, {Name: "a_tool_with_a_very_long_name"}},
		})
	}
	labels := map[string]string{"dev0": "a-computer-with-a-long-name", "dev1": "tbox"}
	slots, _ := ResolveSlots(items, TimelineGlobal)
	for _, width := range []int{40, 46, 60, 80, 100, 140, 220} {
		for _, opts := range []TimelineOptions{
			{Width: width, Slots: slots, DeviceLabels: labels, Layout: TimelineGlobal, Title: "Last 7 days"},
			{Width: width, Slots: RowSlots{}, Layout: TimelineScoped, Title: "Last 7 days"},
		} {
			lines := timelineLines(t, items, now, opts)
			require.Equal(t, len(items), strings.Count(strings.Join(lines, "\n"), "claude"), "agent names at %d", width)
			for _, item := range items {
				require.True(t, slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, item.Session.ID) }), "whole ids, at %d", width)
			}
		}
	}
}

func TestTimelineAlignsLongDurations(t *testing.T) {
	start := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	var items []TimelineItem
	for _, duration := range []time.Duration{5 * time.Minute, 123*time.Hour + 49*time.Minute} {
		items = append(items, TimelineItem{Session: session.Session{
			ID: "s", Agent: "codex", StartedAt: start, LastActivityAt: start.Add(duration),
			FirstPrompt: strp(strings.Repeat("long prompt ", 12)),
			Usage:       &session.TokenUsage{TotalTokens: 1_000},
		}})
	}
	for _, width := range []int{60, 80, 100, 140} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			lines := timelineLines(t, items, start.Add(6*24*time.Hour), TimelineOptions{Width: width})
			var rows []string
			for _, line := range lines {
				if strings.HasPrefix(line, "12:00 ") {
					rows = append(rows, line)
				}
			}
			require.Len(t, rows, 2)
			for i, want := range []string{" 5m", " 123h 49m"} {
				require.Equal(t, min(width, viewMaxWidth), lipgloss.Width(rows[i]), rows[i])
				if width >= tokensMinWidth {
					want += "     1K"
				}
				require.True(t, strings.HasSuffix(rows[i], want), rows[i])
			}
		})
	}
}

func TestTimelineRunningTimeAcrossMidnight(t *testing.T) {
	midnight := time.Date(2026, 5, 30, 0, 0, 0, 0, time.Local)
	now := midnight.Add(12 * time.Hour)
	item := func(start, end time.Duration) TimelineItem {
		return TimelineItem{Session: session.Session{
			ID: "s", Agent: "codex", StartedAt: midnight.Add(start), LastActivityAt: midnight.Add(end),
			Usage: &session.TokenUsage{TotalTokens: 500_000},
		}}
	}
	items := []TimelineItem{
		item(3*time.Hour, 4*time.Hour),
		item(5*time.Minute, 25*time.Minute), // overlaps the overnight session
		item(-time.Hour, time.Hour),
		item(-6*time.Hour, 6*time.Hour), // left open, even though each half is short
	}
	opts := TimelineOptions{Width: 100}
	out := strings.Join(timelineLines(t, items, now, opts), "\n")
	require.Regexp(t, `Today  Saturday, May 30 +2 sessions · 2h 00m running · 1M tokens`, out)
	require.Regexp(t, `Yesterday  Friday, May 29 +2 sessions · 1h 00m running · 1M tokens`, out)
	require.Regexp(t, `Total +4 sessions · 3h 00m running · 2M tokens`, out)
	require.NotContains(t, out, "continued")

	out = strings.Join(timelineLines(t, items[2:3], now, opts), "\n")
	require.Regexp(t, `^Today  Saturday, May 30 +continued · 1h 00m running\n\n\nYesterday`, out)
	require.Regexp(t, `Total +1 session · 2h 00m running · 500K tokens`, out)
	require.Equal(t, 1, strings.Count(out, "codex"))

	out = strings.Join(timelineLines(t, items[3:], now, opts), "\n")
	require.NotContains(t, out, "continued", "a session left open does not add another day")
}

func TestTimelineClosesWithTheWindow(t *testing.T) {
	now := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	item := func(project string, start time.Time, long time.Duration) TimelineItem {
		return TimelineItem{Session: session.Session{
			ID: "s", Agent: "codex", ProjectMarker: strp(project), StartedAt: start, LastActivityAt: start.Add(long), FirstPrompt: strp("work"),
			Usage: &session.TokenUsage{TotalTokens: 500_000},
		}}
	}
	items := []TimelineItem{
		item("a", now.Add(-2*time.Hour), time.Hour),
		item("a", now.Add(-150*time.Minute), time.Hour),
		item("b", now.AddDate(0, 0, -1), 13*time.Hour),
	}
	opts := TimelineOptions{Width: 100, Layout: TimelineGlobal, Slots: RowSlots{Project: true}, Title: "Last 7 days", Hint: "`prosa show <id>` opens a session"}
	out := strings.Join(timelineLines(t, items, now, opts), "\n")
	require.Regexp(t, `Today  Saturday, May 30 +2 sessions · 1h 30m running · 1M tokens`, out, "side by side counts once")
	require.Regexp(t, `Yesterday  Friday, May 29 +1 session · 500K tokens`, out, "a session left open adds no time")
	require.Regexp(t, `Last 7 days +3 sessions · 1h 30m running · 1.5M tokens\n━+ ━+\n■ a 2   ■ b 1\n\n`, out)
	require.True(t, strings.HasSuffix(out, "`prosa show <id>` opens a session"))
	require.Regexp(t, `s\n\n09:30`, out, "an empty line between two sessions")
	require.Regexp(t, `s\n\n\nYesterday`, out, "and two between two days")

	out = strings.Join(timelineLines(t, items[:2], now, opts), "\n")
	require.NotContains(t, out, "Last 7 days", "one short day is its own sum")
}

func TestTimelineSeparatesDaysWithOneName(t *testing.T) {
	now := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	var items []TimelineItem
	for _, days := range []int{8, 15, 22, 40, 365 + 40} {
		start := now.AddDate(0, 0, -days)
		items = append(items, TimelineItem{Session: session.Session{ID: "s", Agent: "codex", StartedAt: start, LastActivityAt: start}})
	}
	out := strings.Join(timelineLines(t, items, now, TimelineOptions{Width: 80}), "\n")
	for _, want := range []string{"Friday  May 22", "Friday  May 15", "Friday  May 8", "April 20  Monday", "April 20, 2025  Sunday"} {
		require.Contains(t, out, want)
	}
}

func TestTimelineItemsShowsFullProjectWhenSpaceAllows(t *testing.T) {
	now := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	item := TimelineItem{
		Session: session.Session{
			ID:             "s1",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			ProjectRemote:  strp("git@github.com:mz-codes/mz-operator-1.git"),
			StartedAt:      now.Add(-10 * time.Minute),
			LastActivityAt: now.Add(-5 * time.Minute),
			FirstPrompt:    strp("refactor sync logic"),
		},
	}
	var b bytes.Buffer
	err := TimelineItems(&b, []TimelineItem{item}, now, TimelineOptions{
		Interactive: true,
		Width:       110,
		Layout:      TimelineGlobal,
		Slots:       RowSlots{Device: true, Project: true},
	})
	require.NoError(t, err)
	require.Contains(t, b.String(), "mz-codes/mz-operator-1",
		"project label must not be truncated when the row fits")
}

func TestTimelineRowKeepsQuotesLiteralWithinWidth(t *testing.T) {
	now := time.Date(2026, 5, 30, 12, 0, 0, 0, time.Local)
	prompt := `the client "prospera" cancelled the contract and we need a full audit of everything`
	item := TimelineItem{
		Session: session.Session{
			ID:             "s1",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			ProjectPath:    strp("/work/mova"),
			StartedAt:      now.Add(-10 * time.Minute),
			LastActivityAt: now.Add(-5 * time.Minute),
			FirstPrompt:    &prompt,
		},
	}
	var b bytes.Buffer
	err := TimelineItems(&b, []TimelineItem{item}, now, TimelineOptions{
		Interactive: true,
		Width:       80,
		Layout:      TimelineGlobal,
		Slots:       RowSlots{Device: true, Project: true},
	})
	require.NoError(t, err)
	out := b.String()

	require.Contains(t, out, `"prospera"`, "embedded quotes must render literally")
	require.NotContains(t, out, `\"`, "prompt must not be Go-escaped")
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		require.LessOrEqual(t, lipgloss.Width(line), 80, "row exceeds width: %q", line)
	}
}
