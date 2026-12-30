package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func TestGitReferencesInListsAndSearch(t *testing.T) {
	ctx, s := newStore(t)
	now := time.Now().UTC()
	for _, id := range []string{"prosa", "other"} {
		row := newSession(id, now)
		row.Branches = []string{"feature/x", "main", "main"}
		row.PullRequests = []string{"owner/" + id + "#42"}
		require.NoError(t, s.UpsertSession(ctx, row, nil))
		require.NoError(t, s.InsertTurns(ctx, row.ID, []session.Turn{{Role: "user", Content: "needle", Timestamp: now}}))
	}
	filter := SessionFilter{Since: now.Add(-2 * time.Hour), Until: now, Branch: "feature/x", PullRequest: "Owner/Prosa#42"}
	rows, err := s.ListSessionSummaries(ctx, filter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "prosa", rows[0].ID)
	require.Equal(t, []string{"feature/x", "main"}, rows[0].Branches)
	require.Equal(t, []string{"owner/prosa#42"}, rows[0].PullRequests)
	hits, err := s.SearchSummaries(ctx, "needle", filter, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, rows[0].PullRequests, hits[0].Session.PullRequests)
	filter.Branch = "Feature/x"
	rows, err = s.ListSessionSummaries(ctx, filter)
	require.NoError(t, err)
	require.Empty(t, rows)

	require.NoError(t, s.UpsertSession(ctx, newSession("prosa", now), nil))
	replaced, err := s.GetSession(ctx, "prosa")
	require.NoError(t, err)
	require.Empty(t, replaced.Branches)
	require.Empty(t, replaced.PullRequests)
}
