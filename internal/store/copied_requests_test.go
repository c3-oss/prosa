package store

import (
	"io/fs"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/migrations/local"
	"github.com/c3-oss/prosa/pkg/session"
)

func claudeSession(id string, at time.Time, requests ...session.RequestUsage) session.Session {
	sess := newSession(id, at)
	sess.Agent = "claude-code"
	sess.Requests, sess.RequestCoverage = requests, session.RequestCoverageComplete
	sess.Usage = &session.TokenUsage{}
	for _, r := range requests {
		sess.Usage.Add(r.Usage)
	}
	return sess
}

func claudeRequest(id string, at time.Time) session.RequestUsage {
	return session.RequestUsage{ID: id, Timestamp: &at, Usage: session.TokenUsage{TotalTokens: 110, InputTokens: 100, OutputTokens: 10}}
}

func TestWriteSessionCountsACopiedRequestOnce(t *testing.T) {
	t.Parallel()
	ctx, s := newStore(t)
	at := time.Date(2026, 12, 30, 10, 0, 0, 123e6, time.UTC)
	one, two, three := claudeRequest("req_1", at), claudeRequest("req_2", at.Add(time.Minute)), claudeRequest("req_3", at.Add(time.Hour))
	write := func(sess session.Session) session.Session {
		t.Helper()
		require.NoError(t, s.WriteSession(ctx, sess, nil, nil, "hash-"+sess.ID))
		got, err := s.GetSession(ctx, sess.ID)
		require.NoError(t, err)
		return got
	}

	original := claudeSession("original", at, one, two)
	require.Equal(t, original.Requests, write(original).Requests)

	fork := write(claudeSession("fork", at, one, two, three))
	require.Equal(t, []session.RequestUsage{three}, fork.Requests)
	require.Equal(t, three.Usage, *fork.Usage)
	require.Equal(t, session.RequestCoverageComplete, fork.RequestCoverage)

	unused := write(claudeSession("unused-fork", at, one, two))
	require.Empty(t, unused.Requests)
	require.Nil(t, unused.Usage)
	require.Equal(t, session.RequestCoverageNone, unused.RequestCoverage)

	require.Equal(t, original.Requests, write(original).Requests, "a new import keeps what the session had")

	sameID := claudeRequest("req_1", at.Add(24*time.Hour))
	require.Equal(t, []session.RequestUsage{sameID}, write(claudeSession("proxy", at, sameID)).Requests,
		"a proxy may give every answer the same id")

	codex := newSession("codex", at)
	codex.Agent = "codex"
	codex.Requests = []session.RequestUsage{one}
	require.Equal(t, codex.Requests, write(codex).Requests)
}

func TestMigrationLeavesCopiedRequestsToTheFirstSession(t *testing.T) {
	t.Parallel()
	ctx, s := newStore(t)
	at := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	one, two, three := claudeRequest("req_1", at), claudeRequest("req_2", at), claudeRequest("req_3", at)
	line := claudeRequest("line:3", at)
	for _, sess := range []session.Session{
		claudeSession("z-original", at, one, two, line),
		claudeSession("fork", at, one, two, three),
		claudeSession("a-unused-fork", at, one),
		claudeSession("other", at, line),
	} {
		sess.ProjectionVersion = 15
		// UpsertSession writes what it gets, as prosa did before the migration.
		require.NoError(t, s.UpsertSession(ctx, sess, nil))
	}
	down, err := fs.ReadFile(local.FS, "0013_copied_requests.down.sql")
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, string(down))
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version = 13`)
	require.NoError(t, err)
	require.NoError(t, s.migrate(ctx))

	for _, want := range []struct {
		id       string
		requests []session.RequestUsage
		tokens   int64
		coverage string
		version  int
	}{
		{"z-original", []session.RequestUsage{one, two, line}, 330, session.RequestCoverageComplete, 15},
		{"fork", []session.RequestUsage{three}, 110, session.RequestCoverageComplete, 16},
		{"a-unused-fork", nil, 0, session.RequestCoverageNone, 16},
		{"other", []session.RequestUsage{line}, 110, session.RequestCoverageComplete, 15},
	} {
		got, err := s.GetSession(ctx, want.id)
		require.NoError(t, err)
		require.Equal(t, want.requests, got.Requests, want.id)
		require.Equal(t, want.coverage, got.RequestCoverage, want.id)
		require.Equal(t, want.version, got.ProjectionVersion, want.id)
		if want.tokens == 0 {
			require.Nil(t, got.Usage, want.id)
			continue
		}
		require.Equal(t, want.tokens, got.Usage.TotalTokens, want.id)
	}
}
