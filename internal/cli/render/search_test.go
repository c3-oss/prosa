package render

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestSearchHitsInteractiveEvidenceBlocks(t *testing.T) {
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	hits := []store.SearchHit{{
		Session: session.Session{
			ID:             "57f476a0-8e11-4f6d-83a0-5b1e4df16337",
			Agent:          "codex",
			DeviceID:       "laptop",
			ProjectPath:    strp("/Users/upsetbit/Projects/c3/c3-oss/prosa"),
			StartedAt:      now.Add(-time.Hour),
			LastActivityAt: now.Add(-30 * time.Minute),
			FirstPrompt:    strp("index importer sessions"),
		},
		Role:   "user",
		Turn:   7,
		TurnID: 42,
		Snippet: `Verifique e corrija em «@iac/»

Utilize newrelic, se quiser.`,
	}}

	var b bytes.Buffer
	err := SearchHitsWithOptions(&b, hits, now, SearchOptions{Interactive: true, Width: 108})
	require.NoError(t, err)
	out := b.String()

	lines := strings.Split(out, "\n")
	require.Equal(t, "Today 14:00      index importer sessions", lines[0])
	require.Contains(t, lines[1], "you  Verifique e corrija em @iac/ Utilize newrelic")
	require.Contains(t, lines[2], "prosa · codex · laptop · turn 7 · --around 42")
	require.True(t, strings.HasSuffix(lines[2], hits[0].Session.ID))
	require.Contains(t, out, "1 match · `prosa show <id>` opens one · add `--around <turn-id>` for context")
}

func TestSearchHitsSayAFirstPromptThatMatchesOnce(t *testing.T) {
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	hits := []store.SearchHit{
		{Session: session.Session{ID: "a", Agent: "codex", StartedAt: now, FirstPrompt: strp("use sqlite here")}, Role: "user", Snippet: "use «sqlite» here"},
		{Session: session.Session{ID: "b", Agent: "codex", StartedAt: now, FirstPrompt: strp("add a store")}, Kind: session.KindToolResult, Role: "tool", ToolName: "Bash", Snippet: "opened «sqlite»"},
		{Session: session.Session{ID: "c", Agent: "codex", StartedAt: now, ParentSessionID: strp("a")}, Role: "user", Snippet: "look at «sqlite»"},
	}
	var b bytes.Buffer
	require.NoError(t, SearchHits(&b, hits, now, true))
	require.Equal(t, 1, strings.Count(b.String(), "use sqlite here"))
	require.Contains(t, b.String(), "Bash  opened sqlite")
	require.Contains(t, b.String(), NoPromptPlaceholder)
	require.Contains(t, b.String(), "parent  look at sqlite", "another agent wrote to a subagent")
}

func TestSearchHitsNarrowHeaderKeepsCopyableIDs(t *testing.T) {
	now := time.Now()
	hits := []store.SearchHit{
		{Session: session.Session{ID: "57f476a0-8e11-4f6d-83a0-5b1e4df16337", Agent: "codex", StartedAt: now}},
		{Session: session.Session{ID: "57f476a0-8e11-4f6d-83a0-5b1e4df16338", Agent: "codex", StartedAt: now}},
	}
	var b bytes.Buffer
	require.NoError(t, SearchHitsWithOptions(&b, hits, now, SearchOptions{Interactive: true, Remote: true, Width: 40, HideProject: true, HideDevice: true}))
	for _, h := range hits {
		require.Regexp(t, "(?m)^ +"+h.Session.ID+"$", b.String())
	}
	require.Contains(t, b.String(), "2 matches")
	require.Contains(t, b.String(), "`prosa show <id> --remote`")
}

func TestSearchHitsNarrowHeaderKeepsTurn(t *testing.T) {
	now := time.Now()
	hits := []store.SearchHit{{
		Session: session.Session{
			ID: "57f476a0-8e11-4f6d-83a0-5b1e4df16337", Agent: "codex", DeviceID: "laptop", StartedAt: now,
			ProjectPath: strp("/work/order-processing-service-longer"),
		},
		Turn: 2, TurnID: 123456789, Role: "assistant", Snippet: "a «match»",
	}}
	for _, width := range []int{40, 60, 80} {
		var b bytes.Buffer
		require.NoError(t, SearchHitsWithOptions(&b, hits, now, SearchOptions{Interactive: true, Width: width}))
		require.Contains(t, b.String(), "turn 2", "width %d", width)
		require.Contains(t, b.String(), "--around 123456789")
		require.Contains(t, b.String(), "codex ·")
		require.Contains(t, b.String(), hits[0].Session.ID)
		for line := range strings.SplitSeq(b.String(), "\n") {
			require.LessOrEqual(t, lipgloss.Width(line), width, line)
		}
	}
}

func TestSearchHitsRemoteLimitDoesNotPromiseRanking(t *testing.T) {
	now := time.Now()
	hits := []store.SearchHit{{Session: session.Session{ID: "a"}}, {Session: session.Session{ID: "b"}}}
	var b bytes.Buffer
	require.NoError(t, SearchHitsWithOptions(&b, hits, now, SearchOptions{Interactive: true, Remote: true, Cut: true}))
	require.Contains(t, b.String(), "2+ matches")
	require.NotContains(t, b.String(), "best")
}

func TestSearchHitsPlainStripsMarkers(t *testing.T) {
	now := time.Date(2026, 5, 30, 15, 0, 0, 0, time.Local)
	hits := []store.SearchHit{{
		Session: session.Session{
			ID:             "codex-2026-05-30-1342",
			Agent:          "codex",
			DeviceID:       "laptop",
			ProjectPath:    strp("/work/prosa"),
			FirstPrompt:    strp("index importer sessions"),
			StartedAt:      now.Add(-time.Hour),
			LastActivityAt: now.Add(-30 * time.Minute),
		},
		Role:    "user",
		Snippet: "add a local «sqlite» store",
		Turn:    12,
		TurnID:  42,
	}}

	var b bytes.Buffer
	err := SearchHitsWithOptions(&b, hits, now, SearchOptions{Interactive: false})
	require.NoError(t, err)
	out := b.String()

	require.Equal(t, "codex-2026-05-30-1342\tcodex\t/work/prosa\t2026-05-30 14:00\tuser\tadd a local sqlite store\t12\n", out)
	require.NotContains(t, out, "«")
	require.NotContains(t, out, "»")
	require.False(t, strings.Contains(out, "\x1b["), "plain output must not contain ANSI escapes")
}

func TestTruncateMarkedSnippetKeepsHighlightPastCut(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", 100) + " «sqlite» store " + strings.Repeat("y", 40)
	got := truncateMarkedSnippet(long, 60)
	require.Contains(t, got, "«sqlite»", "markers must survive truncation")
	require.True(t, strings.HasPrefix(got, "…"), "window shifted left needs a leading ellipsis")
	require.True(t, strings.HasSuffix(got, "…"), "cut tail needs a trailing ellipsis")
}

func TestTruncateMarkedSnippetShortPassthrough(t *testing.T) {
	t.Parallel()

	require.Equal(t, "uses «sqlite» here", truncateMarkedSnippet("uses «sqlite» here", 60))
}

func TestTruncateMarkedSnippetEarlyMatchKeepsHead(t *testing.T) {
	t.Parallel()

	long := "«sqlite» is used " + strings.Repeat("z", 100)
	got := truncateMarkedSnippet(long, 40)
	require.True(t, strings.HasPrefix(got, "«sqlite»"), "early match keeps the snippet head, got %q", got)
	require.True(t, strings.HasSuffix(got, "…"))
}

func TestRemoteHitKeepsAroundArgument(t *testing.T) {
	now := time.Now()
	hits := []store.SearchHit{{Session: session.Session{ID: "57f476a0-8e11-4f6d-83a0-5b1e4df16337", Agent: "codex", StartedAt: now}, TurnID: 9223372036854775807, Role: "assistant", Snippet: "a «match»"}}
	for _, width := range []int{40, 60, 80, 100, 140} {
		var b bytes.Buffer
		require.NoError(t, SearchHitsWithOptions(&b, hits, now, SearchOptions{Interactive: true, Remote: true, Width: width}))
		require.Contains(t, b.String(), "--around 9223372036854775807 --remote")
		require.Contains(t, b.String(), hits[0].Session.ID)
		for line := range strings.SplitSeq(b.String(), "\n") {
			require.LessOrEqual(t, lipgloss.Width(line), width, line)
		}
	}
}
