package render

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestVisible(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"clipboard":        {"a\x1b]52;c;cHJvc2E=\x07b", "a␛]52;c;cHJvc2E=␇b"},
		"link":             {"\x1b]8;;https://example.com\x1b\\text\x1b]8;;\x1b\\", "␛]8;;https://example.com␛\\text␛]8;;␛\\"},
		"title":            {"\x1b]0;title\x07", "␛]0;title␇"},
		"cursor":           {"\x1b[2A\x1b[2K\rhidden\b", "␛[2A␛[2K␍hidden␈"},
		"one-byte forms":   {"\u009b2J\u009d0;title\u009c", "␛[2J␛]0;title␛\\"},
		"bytes not UTF-8":  {"a\x9b2Jb", "a\uFFFD2Jb"},
		"nul and delete":   {"\x00\x7f", "␀␡"},
		"lines and tabs":   {"one\r\ntwo\n\tthree", "one\ntwo\n\tthree"},
		"ordinary letters": {"São João · 日本 👩‍💻", "São João · 日本 👩‍💻"},
	} {
		t.Run(name, func(t *testing.T) { require.Equal(t, tc.want, Visible(tc.in)) })
	}
}

func TestNoViewPassesControlsOfASession(t *testing.T) {
	const bad = "x\x1b]52;c;cHJvc2E=\x07\u009b2J\ry"
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	s := session.Session{
		ID: bad, Agent: bad, DeviceID: bad, RawPath: bad, StartedAt: now, LastActivityAt: now,
		ProjectPath: strp("/work/" + bad), ProjectMarker: strp(bad), FirstPrompt: strp(bad), Model: strp(bad),
	}
	tools := []session.ToolUsage{{Name: bad, Count: 1}}
	items := []TimelineItem{{Session: s, Tools: tools}}
	hits := []store.SearchHit{{Session: s, Role: bad, Snippet: "«" + bad + "»"}}
	report := func(headers ...string) store.AnalyticsResult {
		values := make([]any, len(headers))
		for i := range values {
			values[i] = bad
		}
		return store.AnalyticsResult{Headers: headers, Rows: []store.AnalyticsRow{{Values: values}}}
	}
	usage := report("AGENT", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "EST_COST_USD")

	for name, view := range map[string]func(*bytes.Buffer) error{
		"show": func(b *bytes.Buffer) error {
			return ShowSession(b, SessionDetail{Session: s, Tools: tools, Turns: []session.Turn{
				{Role: bad, Content: bad}, {Kind: session.KindToolResult, ToolName: bad, Content: bad},
			}})
		},
		"show as text": func(b *bytes.Buffer) error {
			return ShowText(b, SessionDetail{Session: s, Tools: tools, Turns: []session.Turn{
				{Role: "user", Content: bad}, {Role: bad, Kind: bad, ToolName: bad, Content: bad},
			}})
		},
		"timeline": func(b *bytes.Buffer) error {
			return TimelineItems(b, items, now, TimelineOptions{
				Interactive: true, Width: 200, Slots: RowSlots{Device: true, Project: true}, DeviceLabels: map[string]string{bad: bad},
			})
		},
		"timeline in a pipe": func(b *bytes.Buffer) error { return TimelinePlain(b, []session.Session{s}) },
		"search":             func(b *bytes.Buffer) error { return SearchHits(b, hits, now, true) },
		"search in a pipe":   func(b *bytes.Buffer) error { return SearchHits(b, hits, now, false) },
		"report":             func(b *bytes.Buffer) error { return Analytics(b, report("PROJECT", "MODEL"), true, 80) },
		"report in a pipe":   func(b *bytes.Buffer) error { return Analytics(b, report("PROJECT", "MODEL"), false, 80) },
		"usage":              func(b *bytes.Buffer) error { return Analytics(b, usage, true, 80) },
		"hours":              func(b *bytes.Buffer) error { return Analytics(b, report("TOOL", "USES"), true, 80) },
		"devices": func(b *bytes.Buffer) error {
			return Table(b, []TableColumn{{Header: "FRIENDLY"}}, [][]TableCell{{Cell(bad)}}, true)
		},
		"context line": func(b *bytes.Buffer) error {
			_, uniform := ResolveSlots(items, TimelineGlobal)
			_, err := b.WriteString(ContextLine(ContextLineOptions{
				ScopeLabel: bad, UniformProject: uniform.Project, UniformDevice: DeviceLabel(map[string]string{uniform.DeviceID: bad}, uniform.DeviceID),
			}))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			var b bytes.Buffer
			require.NoError(t, view(&b))
			require.Contains(t, b.String(), "␛")
			left := strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\n' && r != '\t' {
					return r
				}
				return -1
			}, b.String())
			require.Empty(t, left)
		})
	}
}

func TestStylesOfProsaStay(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(before) })

	var b bytes.Buffer
	require.NoError(t, ShowSession(&b, SessionDetail{Session: session.Session{ID: "s\x1b[31m1"}}))
	require.Contains(t, b.String(), StyleAccent.Render("s␛[31m1"))
	require.Contains(t, StyleAccent.Render("s"), "\x1b[")
}
