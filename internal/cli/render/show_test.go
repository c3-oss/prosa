package render

import (
	"bytes"
	"io"
	"testing"
	"time"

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
			ID:          "57f476a0-8e11-4f6d-83a0-5b1e4df16337",
			Agent:       "claude-code",
			DeviceID:    "laptop",
			ProjectPath: strp("/work/prosa"),
			Branches:    []string{"fix/login", "main"}, PullRequests: []string{"acme/rocket#42"},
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

	require.Contains(t, out, "session")
	require.Contains(t, out, "57f476a0-8e11-4f6d-83a0-5b1e4df16337")
	require.Contains(t, out, "claude")
	require.Contains(t, out, "prosa")
	require.Contains(t, out, "claude-sonnet")
	require.Contains(t, out, "fix/login, main")
	require.Contains(t, out, "acme/rocket#42")
	require.Contains(t, out, "Edit, Bash")
	require.Contains(t, out, "/tmp/raw.jsonl")
	require.Contains(t, out, "turns")
	require.Contains(t, out, "fix this")
	require.Contains(t, out, "use tests")
	require.NotContains(t, out, "fix this use tests")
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
	require.Contains(t, out, "tool:Bash", "tool turn should render with tool:<name> label")
	require.Contains(t, out, "build failed")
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
	detail := SessionDetail{
		Turns: []session.Turn{
			{ID: 1, Role: "user", Content: "before"},
			{ID: 2, Role: "tool", Kind: session.KindToolResult, ToolName: "Bash", Content: "failure"},
			{ID: 3, Role: "assistant", Content: "after"},
		},
		Around: 2,
	}
	for _, width := range []int{60, 80, 100, 140} {
		detail.Width = width
		var out bytes.Buffer
		require.NoError(t, ShowSession(&out, detail))
		require.Contains(t, out.String(), "turns around 2")
		require.Contains(t, out.String(), StyleAccent.Render("→")+" "+StyleAgent.Render(padTrunc("tool:Bash", 11))+" failure")
	}
}
