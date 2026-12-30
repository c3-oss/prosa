package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func TestGetTurnsAroundUsesSessionAndChronologicalOrder(t *testing.T) {
	t.Parallel()
	ctx, s := newStore(t)
	at := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	turns := []session.Turn{
		{Role: "user", Content: "first", Timestamp: at.Add(-time.Minute)},
		{Role: "assistant", Content: "last", Timestamp: at.Add(time.Minute)},
		{Role: "tool", Content: "failure", Timestamp: at, Kind: session.KindToolResult, ToolName: "Bash"},
		{Role: "user", Content: "needle", Timestamp: at},
		{Role: "assistant", Content: "answer", Timestamp: at},
	}
	require.NoError(t, s.WriteSession(ctx, newSession("one", at), nil, turns, "hash"))
	require.NoError(t, s.WriteSession(ctx, newSession("other", at), nil, turns[:1], "hash"))
	hits, err := s.SearchSummaries(ctx, "needle", SessionFilter{Since: at.Add(-time.Hour), Until: at}, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	id := hits[0].TurnID
	got, start, total, err := s.GetTurnsAround(ctx, "one", id, 1)
	require.NoError(t, err)
	require.Equal(t, 2, start)
	require.Equal(t, 5, total)
	require.Len(t, got, 3)
	require.Equal(t, "failure", got[0].Content)
	require.Equal(t, "Bash", got[0].ToolName)
	require.Equal(t, session.KindToolResult, got[0].Kind)
	require.Equal(t, id, got[1].ID)
	require.Equal(t, "needle", got[1].Content)
	require.Equal(t, "answer", got[2].Content)

	all, start, total, err := s.GetTurnsAround(ctx, "one", id, 5)
	require.NoError(t, err)
	require.Equal(t, 1, start)
	require.Equal(t, 5, total)
	require.Len(t, all, 5)
	first, start, total, err := s.GetTurnsAround(ctx, "one", all[0].ID, 1)
	require.NoError(t, err)
	require.Equal(t, 1, start)
	require.Equal(t, 5, total)
	require.Equal(t, all[:2], first)
	last, start, total, err := s.GetTurnsAround(ctx, "one", all[4].ID, 1)
	require.NoError(t, err)
	require.Equal(t, 4, start)
	require.Equal(t, 5, total)
	require.Equal(t, all[3:], last)
	only, start, total, err := s.GetTurnsAround(ctx, "one", id, 0)
	require.NoError(t, err)
	require.Equal(t, 3, start)
	require.Equal(t, 5, total)
	require.Equal(t, all[2:3], only)
	_, _, _, err = s.GetTurnsAround(ctx, "other", id, 1)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, _, _, err = s.GetTurnsAround(ctx, "one", 99999, 1)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, _, _, err = s.GetTurnsAround(ctx, "one", id, -1)
	require.Error(t, err)
}

func TestTurnWindowRejectsReplacedHit(t *testing.T) {
	t.Parallel()
	ctx, s := newStore(t)
	at := time.Now().UTC()
	turn := session.Turn{Role: "user", Content: "needle", Timestamp: at}
	require.NoError(t, s.WriteSession(ctx, newSession("last", at), nil, []session.Turn{turn}, "hash"))
	hits, err := s.SearchSummaries(ctx, "needle", SessionFilter{Since: at.Add(-time.Hour), Until: at.Add(time.Hour)}, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)

	// Even if every row was removed between imports, a bookmark must not
	// silently start pointing at a different turn in the same session.
	require.NoError(t, s.InsertTurns(ctx, "last", nil))
	turn.Content = "unrelated"
	require.NoError(t, s.InsertTurns(ctx, "last", []session.Turn{turn}))
	_, _, _, err = s.GetTurnsAround(ctx, "last", hits[0].TurnID, 5)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestTimelineToolsAcrossBatches(t *testing.T) {
	t.Parallel()
	ctx, s := newStore(t)
	at := time.Now().UTC()
	list := make([]session.Session, 501)
	for i := range list {
		list[i] = newSession(fmt.Sprint(i), at)
	}
	tools := []session.ToolUsage{
		{Name: "Write", Count: 1},
		{Name: "Read", Count: 2},
		{Name: "", Count: 9},
		{Name: "Bash", Count: 2},
		{Name: "Edit", Count: 5},
	}
	require.NoError(t, s.UpsertSession(ctx, list[0], tools))
	require.NoError(t, s.UpsertSession(ctx, list[1], nil))
	require.NoError(t, s.UpsertSession(ctx, list[500], tools[:1]))
	got, err := s.TimelineTools(ctx, list)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, []session.ToolUsage{tools[4], tools[3], tools[1]}, got["0"])
	require.Empty(t, got["1"])
	require.Equal(t, tools[:1], got["500"])
	all, err := s.GetSessionTools(ctx, "0")
	require.NoError(t, err)
	require.ElementsMatch(t, tools, all)
}

func BenchmarkTimelineTools(b *testing.B) {
	ctx := b.Context()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "store.db"))
	require.NoError(b, err)
	b.Cleanup(func() { _ = s.Close() })
	list := make([]session.Session, 1000)
	tools := make([]session.ToolUsage, 10)
	for i := range tools {
		tools[i] = session.ToolUsage{Name: fmt.Sprintf("tool-%02d", i), Count: i%3 + 1}
	}
	for i := range list {
		list[i] = newSession(fmt.Sprintf("session-%05d", i), time.Now().UTC())
		require.NoError(b, s.UpsertSession(ctx, list[i], tools))
	}
	b.Run("individual", func(b *testing.B) {
		for b.Loop() {
			for i := range list {
				if _, err := s.GetSessionTools(ctx, list[i].ID); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("batch", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.TimelineTools(ctx, list); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkTurnWindow(b *testing.B) {
	ctx := b.Context()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "store.db"))
	require.NoError(b, err)
	b.Cleanup(func() { _ = s.Close() })
	at := time.Now().UTC().Truncate(time.Second)
	body := strings.Repeat("example ", 128)
	turns := make([]session.Turn, 20_000)
	for i := range turns {
		turns[i] = session.Turn{Role: "assistant", Timestamp: at.Add(time.Duration(i/2) * time.Second), Content: body}
	}
	require.NoError(b, s.WriteSession(ctx, newSession("one", at), nil, turns, "hash"))
	b.Run("full", func(b *testing.B) {
		for b.Loop() {
			got, err := s.GetTurns(ctx, "one")
			if err != nil || len(got) != len(turns) {
				b.Fatalf("got %d turns, err %v", len(got), err)
			}
		}
	})
	b.Run("around", func(b *testing.B) {
		for b.Loop() {
			got, first, total, err := s.GetTurnsAround(ctx, "one", 10_000, 5)
			if err != nil || len(got) != 11 || got[5].ID != 10_000 || first != 9_995 || total != len(turns) {
				b.Fatalf("got %d turns, err %v", len(got), err)
			}
		}
	})
}
