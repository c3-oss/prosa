package render

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func BenchmarkShowSessionLongLines(b *testing.B) {
	d := SessionDetail{Width: 120, Turns: make([]session.Turn, 100)}
	const line = "The SQLite query now uses the session index to find matching turns before loading the full transcript for display."
	for i := range d.Turns {
		d.Turns[i] = session.Turn{Role: "assistant", Content: line}
	}
	for b.Loop() {
		if err := ShowSession(io.Discard, d); err != nil {
			b.Fatal(err)
		}
	}
}

func TestShowSessionHumanView(t *testing.T) {
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	detail := SessionDetail{
		Session: session.Session{
			ID:             "57f476a0-8e11-4f6d-83a0-5b1e4df16337",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			ProjectPath:    strp("/work/prosa"),
			Branches:       []string{"fix/login", "main"},
			PullRequests:   []string{"acme/rocket#42"},
			StartedAt:      now.Add(-time.Hour),
			LastActivityAt: now.Add(-30 * time.Minute),
			Model:          strp("claude-sonnet"),
			RawPath:        "/tmp/raw.jsonl",
		},
		Tools: []session.ToolUsage{{Name: "Edit", Count: 2}, {Name: "Bash", Count: 1}},
		Turns: []session.Turn{
			{Role: "user", Content: "fix this\n\nuse tests"},
			{Role: "assistant", Content: "done"},
		},
		Width: 96,
	}

	var b bytes.Buffer
	err := ShowSession(&b, detail)
	require.NoError(t, err)
	out := b.String()

	require.True(t, strings.HasPrefix(out, NoPromptPlaceholder+"\nprosa · claude · laptop\n"))
	require.Contains(t, out, "57f476a0-8e11-4f6d-83a0-5b1e4df16337")
	require.Contains(t, out, "claude")
	require.Contains(t, out, "prosa")
	require.Contains(t, out, "claude-sonnet")
	require.Contains(t, out, "Edit 2 · Bash 1")
	require.Contains(t, out, "fix/login, main")
	require.Contains(t, out, "acme/rocket#42")
	require.Contains(t, out, "/tmp/raw.jsonl")
	require.Contains(t, out, "you ─")
	require.Contains(t, out, "\nfix this\n\nuse tests\n\nclaude\ndone\n")
}

func TestShowSessionRendersToolKindLabel(t *testing.T) {
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	detail := SessionDetail{
		Session: session.Session{
			ID:             "abc",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			StartedAt:      now,
			LastActivityAt: now,
			RawPath:        "/tmp/raw.jsonl",
		},
		Turns: []session.Turn{
			{Role: "user", Content: "build the binary", Kind: session.KindMessage},
			{
				Role:     "tool",
				Content:  "build failed: undefined Foo",
				Kind:     session.KindToolResult,
				ToolName: "Bash",
			},
		},
		Width: 96,
	}
	var b bytes.Buffer
	require.NoError(t, ShowSession(&b, detail))
	out := b.String()
	require.Contains(t, out, "\nclaude\n  Bash\n  │ build failed: undefined Foo\n", "a tool belongs to the agent that ran it")
}

func TestShowOutputLineBoundaries(t *testing.T) {
	for name, show := range map[string]func(io.Writer, SessionDetail) error{"terminal": ShowSession, "text": ShowText} {
		t.Run(name, func(t *testing.T) {
			for _, limit := range []int{0, 1, 2, 3, math.MaxInt} {
				d := SessionDetail{
					Width: 80, MaxOutputLines: limit,
					Turns: []session.Turn{{Role: "tool", Kind: session.KindToolResult, ToolName: "Bash", Content: "first\nsecond\nthird"}},
				}
				var b bytes.Buffer
				require.NoError(t, show(&b, d))
				out := b.String()
				require.Contains(t, out, "first")
				require.Equal(t, limit != 1, strings.Contains(out, "second"), "limit %d", limit)
				switch limit {
				case 1, 2:
					require.NotContains(t, out, "third")
					require.Contains(t, out, "… "+plural(3-limit, "more line"))
				default:
					require.Contains(t, out, "third")
					require.NotContains(t, out, "more line")
				}
			}
		})
	}
}

func TestShowSessionRespectsMaxOutputLines(t *testing.T) {
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	body := "line1\nline2\nline3\nline4\nline5"
	detail := SessionDetail{
		Session: session.Session{
			ID:             "abc",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			StartedAt:      now,
			LastActivityAt: now,
			RawPath:        "/tmp/raw.jsonl",
		},
		Turns: []session.Turn{
			{
				Role: "tool", Content: body,
				Kind: session.KindToolResult, ToolName: "Bash",
			},
		},
		Width:          96,
		MaxOutputLines: 2,
	}
	var b bytes.Buffer
	require.NoError(t, ShowSession(&b, detail))
	out := b.String()
	require.Contains(t, out, "line1")
	require.Contains(t, out, "line2")
	require.NotContains(t, out, "line3", "lines past the cap should be dropped")
	require.Contains(t, out, "…", "truncation sentinel should appear")
}

func TestShowSessionZeroMaxOutputLinesDoesNotCap(t *testing.T) {
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	body := "line1\nline2\nline3"
	detail := SessionDetail{
		Session: session.Session{
			ID:             "abc",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			StartedAt:      now,
			LastActivityAt: now,
			RawPath:        "/tmp/raw.jsonl",
		},
		Turns: []session.Turn{{Role: "assistant", Content: body, Kind: session.KindMessage}},
		Width: 96,
	}
	var b bytes.Buffer
	require.NoError(t, ShowSession(&b, detail))
	out := b.String()
	require.Contains(t, out, "line1")
	require.Contains(t, out, "line2")
	require.Contains(t, out, "line3")
	require.NotContains(t, out, "…")
}

func showTurns(t *testing.T, d SessionDetail, turns ...session.Turn) string {
	t.Helper()
	d.Session.Agent, d.Turns = "claude-code", turns
	if d.Width == 0 {
		d.Width = 60
	}
	var b bytes.Buffer
	require.NoError(t, ShowSession(&b, d))
	for _, line := range strings.Split(b.String(), "\n") {
		require.LessOrEqual(t, lipgloss.Width(line), d.Width, line)
	}
	return b.String()
}

func TestShowSessionFoldsWhatToolsPrint(t *testing.T) {
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	long := session.Turn{Role: "tool", Kind: session.KindToolResult, ToolName: "Bash", Content: strings.Join(lines, "\n")}
	said := session.Turn{Role: "assistant", Content: strings.Join(lines, "\n\n")}

	folded := showTurns(t, SessionDetail{FoldOutput: true}, long)
	require.Contains(t, folded, "line 7\n")
	require.NotContains(t, folded, "line 8\n")
	require.Contains(t, folded, "… 32 more lines")
	require.Contains(t, folded, "`--max-output-lines 0`")

	nine := long
	nine.Content = strings.Join(lines[:9], "\n")
	require.Contains(t, showTurns(t, SessionDetail{FoldOutput: true}, nine), "… 1 more line")
	require.Contains(t, showTurns(t, SessionDetail{FoldOutput: true}, said), "line 39", "only output folds")
	whole := showTurns(t, SessionDetail{}, long)
	require.Contains(t, whole, "line 39")
	require.NotContains(t, whole, "more line")
	require.NotContains(t, whole, "--max-output-lines")
}

func TestShowSessionKeepsLongLinesWhole(t *testing.T) {
	long := strings.Repeat("a long sentence that does not fit. ", 8)
	out := showTurns(t, SessionDetail{}, session.Turn{Role: "user", Content: long}, session.Turn{Role: "assistant", Content: long})
	require.Equal(t, 16, strings.Count(strings.Join(strings.Fields(out), " "), "a long sentence that does not fit."))

	url := "https://example.com/" + strings.Repeat("x", 100)
	out = showTurns(t, SessionDetail{}, session.Turn{Role: "tool", Kind: session.KindToolResult, Content: url})
	require.Contains(t, strings.ReplaceAll(out, "\n  │ ", ""), url, "without folding, no text is cut")
}

func TestShowSessionTellsPeopleFromPrograms(t *testing.T) {
	out := showTurns(
		t, SessionDetail{},
		session.Turn{Role: "user", Content: "<command-name>/review</command-name><command-args>the store</command-args>"},
		session.Turn{Role: "user", Content: "<system-reminder>be brief</system-reminder>go on"},
		session.Turn{Role: "user", Content: "[Request interrupted by user]"},
		session.Turn{Role: "assistant", Kind: session.KindThinking, Content: "hm"},
	)
	require.Contains(t, out, "/review the store")
	require.Contains(t, out, "\ngo on\n+ 1 reminder added by the agent\n")
	require.Contains(t, out, "\n  interrupted\n")
	require.Contains(t, out, "\nclaude\n  thinking\n  │ hm\n")
	require.NotContains(t, out, "<system-reminder>")
	require.Equal(t, 1, strings.Count(out, "you ─"), "one heading while the same person speaks")

	child := SessionDetail{Session: session.Session{ParentSessionID: strp("p1")}}
	require.Contains(t, showTurns(t, child, session.Turn{Role: "user", Content: "look at it"}), "parent ─")
}

func TestShowSessionMarksPrunedRaw(t *testing.T) {
	now := time.Now()
	pruned := now.Add(-time.Hour)
	detail := SessionDetail{
		Session: session.Session{
			ID:             "pruned-1",
			Agent:          "claude-code",
			DeviceID:       "laptop",
			StartedAt:      now.Add(-2 * time.Hour),
			LastActivityAt: now.Add(-90 * time.Minute),
			RawPath:        "/tmp/raw.jsonl",
			PrunedAt:       &pruned,
		},
		Turns: []session.Turn{{Role: "user", Content: "hello"}},
		Width: 96,
	}

	var b bytes.Buffer
	require.NoError(t, ShowSession(&b, detail))
	require.Contains(t, b.String(), "pruned · raw on server")
	require.Contains(t, b.String(), "/tmp/raw.jsonl")
}

func TestShowWindowMarksRequestedTurn(t *testing.T) {
	turns := []session.Turn{
		{ID: 13, Role: "user", Content: "before"},
		{ID: 14, Role: "tool", Kind: session.KindToolResult, ToolName: "Bash", Content: "failure"},
		{ID: 15, Role: "assistant", Content: "after"},
	}
	for _, width := range []int{60, 80, 100, 140} {
		detail := SessionDetail{
			Around: 14, Width: width, FirstTurn: 7, TurnCount: 42,
			Session: session.Session{
				Branches:     []string{"feature/" + strings.Repeat("x", 100)},
				PullRequests: []string{"acme/rocket#42"},
				RawPath:      "/work/" + strings.Repeat("long-directory/", 8) + "source.jsonl",
			},
		}
		out := showTurns(t, detail, turns...)
		require.Contains(t, out, "turns 7-9 of 42")
		require.Contains(t, out, "→ match (--around 14)\nclaude\n  Bash\n  │ failure")
		require.Equal(t, 1, strings.Count(out, "→ match"))
	}
}
