package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func seedSearchStore(t *testing.T) (context.Context, *Store, time.Time) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	now := time.Now().UTC()

	mk := func(id, agent, project string, ago time.Duration) {
		p := project
		sess := session.Session{
			ID:             id,
			Agent:          agent,
			DeviceID:       "local",
			ProjectPath:    &p,
			StartedAt:      now.Add(-ago),
			LastActivityAt: now.Add(-ago + time.Minute),
			RawPath:        "/tmp/" + id + ".jsonl",
			RawHash:        "h-" + id,
			RawSize:        100,
		}
		require.NoError(t, s.UpsertSession(ctx, sess, nil))
	}

	mk("a", "claude-code", "/u/proj-alpha", time.Hour)
	mk("b", "claude-code", "/u/proj-beta", 2*time.Hour)
	mk("c", "codex", "/u/proj-alpha", 30*time.Minute)

	put := func(sid, role, content string, atAgo time.Duration) {
		require.NoError(t, s.InsertTurns(ctx, sid, []session.Turn{{
			Role: role, Content: content, Timestamp: now.Add(-atAgo),
		}}))
	}

	put("a", "user", "explain quantum entanglement in plain terms", time.Hour)
	put("b", "user", "deploy the terraform module to production", 2*time.Hour)
	put("c", "assistant", "quantum mechanics describes particle behavior", 30*time.Minute)
	return ctx, s, now
}

func TestSearchSingleTerm(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	hits, err := s.Search(ctx, "quantum", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 2)
	for _, h := range hits {
		require.Contains(t, h.Snippet, SnippetMarkStart)
		require.Contains(t, h.Snippet, SnippetMarkEnd)
	}
}

// Search must populate ParentSessionID for subagent children, matching the
// server's Search shape. See issue #97.
func TestSearchReturnsParentSessionID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	now := time.Now().UTC()

	mk := func(id string, parent *string) {
		require.NoError(t, s.UpsertSession(ctx, session.Session{
			ID:              id,
			Agent:           "claude-code",
			DeviceID:        "local",
			StartedAt:       now,
			LastActivityAt:  now,
			RawPath:         "/tmp/" + id + ".jsonl",
			RawHash:         "h-" + id,
			RawSize:         1,
			ParentSessionID: parent,
		}, nil))
	}
	parent := "parent-1"
	mk(parent, nil)
	mk("child-1", &parent)
	require.NoError(t, s.InsertTurns(ctx, "child-1", []session.Turn{{
		Role: "user", Content: "subagent quantum task", Timestamp: now,
	}}))

	hits, err := s.Search(ctx, "quantum", SessionFilter{
		Since: now.Add(-time.Hour), Until: now.Add(time.Hour),
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.NotNil(t, hits[0].Session.ParentSessionID)
	require.Equal(t, parent, *hits[0].Session.ParentSessionID)
}

func TestSearchReturnsWhatTheTimelineShows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	now := time.Now().UTC().Truncate(time.Second)

	require.NoError(t, s.WriteSession(ctx, session.Session{
		ID: "one", Agent: "codex", DeviceID: "local", StartedAt: now, LastActivityAt: now,
		RawPath: "/tmp/one.jsonl", RawHash: "h", RawSize: 1, Kinds: []string{"goal"},
	}, nil, []session.Turn{{Role: "user", Content: "a needle", Timestamp: now}}, "h"))
	_, err = s.MarkPruned(ctx, "one", "h")
	require.NoError(t, err)

	window := SessionFilter{Since: now.Add(-time.Hour), Until: now.Add(time.Hour)}
	hits, err := s.Search(ctx, "needle", window, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.NotNil(t, hits[0].Session.PrunedAt)
	list, err := s.ListSessions(ctx, window)
	require.NoError(t, err)
	require.Equal(t, list[0], hits[0].Session)
}

func TestSearchNoMatches(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	hits, err := s.Search(ctx, "zzznotpresent", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Empty(t, hits)
}

func TestSearchFilterByAgent(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	hits, err := s.Search(ctx, "quantum", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
		Agent: ptrStr("codex"),
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "c", hits[0].Session.ID)
	require.Equal(t, "assistant", hits[0].Role)
}

func TestSearchFilterByProfileAndReturnsProfile(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	project := "/u/proj-alpha"
	require.NoError(t, s.UpsertSession(ctx, session.Session{
		ID:             "c",
		Agent:          "codex",
		DeviceID:       "local",
		ProjectPath:    &project,
		Profile:        "work",
		StartedAt:      now.Add(-30 * time.Minute),
		LastActivityAt: now.Add(-29 * time.Minute),
		RawPath:        "/tmp/c.jsonl",
		RawHash:        "h-c",
		RawSize:        100,
	}, nil))

	workHits, err := s.Search(ctx, "quantum", SessionFilter{
		Since:   now.Add(-24 * time.Hour),
		Until:   now,
		Profile: ptrStr("work"),
	}, 10)
	require.NoError(t, err)
	require.Len(t, workHits, 1)
	require.Equal(t, "c", workHits[0].Session.ID)
	require.Equal(t, "work", workHits[0].Session.Profile)

	defaultHits, err := s.Search(ctx, "quantum", SessionFilter{
		Since:   now.Add(-24 * time.Hour),
		Until:   now,
		Profile: ptrStr(session.DefaultProfile),
	}, 10)
	require.NoError(t, err)
	require.Len(t, defaultHits, 1)
	require.Equal(t, "a", defaultHits[0].Session.ID)
	require.Equal(t, session.DefaultProfile, defaultHits[0].Session.Profile)
}

func TestSearchFilterByProjectExact(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	hits, err := s.Search(ctx, "terraform", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
		ProjectExact: ptrStr("/u/proj-beta"),
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "b", hits[0].Session.ID)
}

func TestSearchOnePerSession(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	require.NoError(t, s.InsertTurns(ctx, "a", []session.Turn{
		{Role: "user", Content: "explain quantum entanglement in plain terms", Timestamp: now.Add(-time.Hour)},
		{Role: "assistant", Content: "quantum is the unit of light energy", Timestamp: now.Add(-time.Hour + time.Minute)},
	}))
	hits, err := s.Search(ctx, "quantum", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	ids := map[string]int{}
	for _, h := range hits {
		ids[h.Session.ID]++
	}
	for id, n := range ids {
		require.Equal(t, 1, n, "session %s should appear once, got %d", id, n)
	}
}

func TestSearchLimitCountsDistinctSessions(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	turns := make([]session.Turn, 1100)
	for i := range turns {
		turns[i] = session.Turn{Role: "user", Content: "quantum", Timestamp: now}
	}
	turns[0] = session.Turn{Role: "assistant", Content: "quantum " + strings.Repeat("other ", 40), Timestamp: now.Add(-time.Minute)}
	require.NoError(t, s.InsertTurns(ctx, "a", turns))

	filter := SessionFilter{Since: now.Add(-24 * time.Hour), Until: now}
	for _, limit := range []int{2, 20} {
		hits, err := s.Search(ctx, "quantum", filter, limit)
		require.NoError(t, err)
		require.Len(t, hits, 2)
		require.Equal(t, "a", hits[0].Session.ID)
		require.Equal(t, "c", hits[1].Session.ID)
		require.Equal(t, "user", hits[0].Role)
		require.Equal(t, "«quantum»", hits[0].Snippet)
		require.Less(t, hits[0].Rank, hits[1].Rank)
		require.Equal(t, "assistant", hits[1].Role)
		require.Contains(t, hits[1].Snippet, "«quantum»")
	}
}

func TestSearchLimit(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	require.NoError(t, s.InsertTurns(ctx, "b", []session.Turn{
		{Role: "user", Content: "quantum", Timestamp: now},
	}))
	require.NoError(t, s.InsertTurns(ctx, "c", []session.Turn{
		{Role: "assistant", Content: "quantum", Timestamp: now},
	}))
	all := SessionFilter{Since: now.Add(-24 * time.Hour), Until: now}
	filtered := all
	filtered.ProjectMatch = ptr("alpha")
	filtered.DeviceName = ptr("local")

	for _, tc := range []struct {
		filter SessionFilter
		want   string
	}{
		{all, "b"},
		{filtered, "c"},
	} {
		page, err := s.Search(ctx, "quantum", tc.filter, 20)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(page), 2)
		require.Equal(t, tc.want, page[0].Session.ID)
		hits, err := s.Search(ctx, "quantum", tc.filter, 1)
		require.NoError(t, err)
		require.Equal(t, page[:1], hits)
	}

	filtered.DeviceName = ptr("missing")
	hits, err := s.Search(ctx, "quantum", filtered, 1)
	require.NoError(t, err)
	require.Empty(t, hits)
}

func TestSearchEmptyQuery(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	_, err := s.Search(ctx, "   ", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.Error(t, err)
}

func TestSearchSnippetContainsMatch(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	hits, err := s.Search(ctx, "terraform", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.True(
		t,
		strings.Contains(hits[0].Snippet, SnippetMarkStart+"terraform"+SnippetMarkEnd),
		"snippet should wrap the matched term: got %q", hits[0].Snippet,
	)
}

func TestSearchHyphenatedTerms(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	project := "/u/proj-security"
	require.NoError(t, s.UpsertSession(ctx, session.Session{
		ID:             "hyphen",
		Agent:          "codex",
		DeviceID:       "local",
		ProjectPath:    &project,
		StartedAt:      now.Add(-10 * time.Minute),
		LastActivityAt: now.Add(-9 * time.Minute),
		RawPath:        "/tmp/hyphen.jsonl",
		RawHash:        "h-hyphen",
		RawSize:        100,
	}, nil))
	require.NoError(t, s.InsertTurns(ctx, "hyphen", []session.Turn{{
		Role:      "user",
		Content:   "PR agregador found security issues in mz-irm-api mz-core-api and mz-intelligence-api",
		Timestamp: now.Add(-10 * time.Minute),
	}}))

	for _, q := range []string{
		"mz-irm-api mz-core-api mz-intelligence-api security issues",
		"PR agregador mz-core-api mz-intelligence-api",
		"security issues mz-irm-api",
	} {
		t.Run(q, func(t *testing.T) {
			hits, err := s.Search(ctx, q, SessionFilter{
				Since: now.Add(-24 * time.Hour), Until: now,
			}, 10)
			require.NoError(t, err)
			require.NotEmpty(t, hits)
			require.Equal(t, "hyphen", hits[0].Session.ID)
			require.Contains(t, hits[0].Snippet, SnippetMarkStart)
			require.Contains(t, hits[0].Snippet, SnippetMarkEnd)
		})
	}
}

func TestSearchPreservesORAndPrefixOperators(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	project := "/u/proj-security"
	require.NoError(t, s.UpsertSession(ctx, session.Session{
		ID:             "hyphen-prefix",
		Agent:          "codex",
		DeviceID:       "local",
		ProjectPath:    &project,
		StartedAt:      now.Add(-10 * time.Minute),
		LastActivityAt: now.Add(-9 * time.Minute),
		RawPath:        "/tmp/hyphen-prefix.jsonl",
		RawHash:        "h-hyphen-prefix",
		RawSize:        100,
	}, nil))
	require.NoError(t, s.InsertTurns(ctx, "hyphen-prefix", []session.Turn{{
		Role:      "assistant",
		Content:   "mz-core-api deployment notes",
		Timestamp: now.Add(-10 * time.Minute),
	}}))

	orHits, err := s.Search(ctx, "quantum OR terraform", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Len(t, orHits, 3)

	prefixHits, err := s.Search(ctx, "terr*", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Len(t, prefixHits, 1)
	require.Equal(t, "b", prefixHits[0].Session.ID)

	hyphenPrefixHits, err := s.Search(ctx, "mz-core-ap*", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Len(t, hyphenPrefixHits, 1)
	require.Equal(t, "hyphen-prefix", hyphenPrefixHits[0].Session.ID)
}

func TestSearchTreatsPunctuationAndDanglingOperatorsAsLiterals(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	require.NoError(t, s.InsertTurns(ctx, "a", []session.Turn{{
		Role:      "user",
		Content:   "foo bar audit trail",
		Timestamp: now.Add(-time.Hour),
	}}))

	hits, err := s.Search(ctx, "foo(bar)", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "a", hits[0].Session.ID)

	for _, q := range []string{"(", "audit OR", "NOT audit"} {
		t.Run(q, func(t *testing.T) {
			_, err := s.Search(ctx, q, SessionFilter{
				Since: now.Add(-24 * time.Hour), Until: now,
			}, 10)
			require.NoError(t, err)
		})
	}
}

func TestSearchWrapsInvalidFTSQuerySyntax(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)

	_, err := s.Search(ctx, "NEAR (audit profile, )", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid search query")
	require.NotContains(t, err.Error(), "SQL logic error")
	require.NotContains(t, err.Error(), "fts5:")
}

func TestSearchProjectMatchSpansPathRemoteMarker(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	// Tag the alpha sessions with a remote; the beta session with a marker.
	_, _, err := s.FillProjectIdentity(ctx, "/u/proj-alpha", "git@github.com:movaincentivo/iac.git", "")
	require.NoError(t, err)
	_, _, err = s.FillProjectIdentity(ctx, "/u/proj-beta", "", "movaincentivo-monorepo")
	require.NoError(t, err)

	// Common query term that matches every session content.
	hits, err := s.Search(ctx, "quantum OR terraform", SessionFilter{
		Since:        now.Add(-24 * time.Hour),
		Until:        now,
		ProjectMatch: ptrStr("movaincentivo"),
	}, 10)
	require.NoError(t, err)
	ids := map[string]struct{}{}
	for _, h := range hits {
		ids[h.Session.ID] = struct{}{}
	}
	require.Contains(t, ids, "a", "alpha session matches via project_remote")
	require.Contains(t, ids, "c", "alpha session matches via project_remote")
	require.Contains(t, ids, "b", "beta session matches via project_marker")
}

func TestSearchFilterByProjectRemote(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	_, _, err := s.FillProjectIdentity(ctx, "/u/proj-alpha", "git@github.com:org/alpha.git", "")
	require.NoError(t, err)

	url := "git@github.com:org/alpha.git"
	hits, err := s.Search(ctx, "quantum", SessionFilter{
		Since:         now.Add(-24 * time.Hour),
		Until:         now,
		ProjectRemote: &url,
	}, 10)
	require.NoError(t, err)
	for _, h := range hits {
		require.NotNil(t, h.Session.ProjectRemote)
		require.Equal(t, url, *h.Session.ProjectRemote)
	}
	require.NotEmpty(t, hits)
}

func TestSearchFilterByProjectMarker(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	_, _, err := s.FillProjectIdentity(ctx, "/u/proj-beta", "", "beta-monorepo")
	require.NoError(t, err)

	marker := "beta-monorepo"
	hits, err := s.Search(ctx, "terraform", SessionFilter{
		Since:         now.Add(-24 * time.Hour),
		Until:         now,
		ProjectMarker: &marker,
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "b", hits[0].Session.ID)
}

func TestSearchSurfacesEvidenceMetadata(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)

	// Project a tool_result into session "a".
	require.NoError(t, s.InsertTurns(ctx, "a", []session.Turn{
		{Role: "user", Content: "explain quantum entanglement in plain terms", Timestamp: now.Add(-time.Hour)},
		{
			Role:      "tool",
			Content:   "npm test failed with exit code 1\nNetworkError: ECONNREFUSED",
			Timestamp: now.Add(-50 * time.Minute),
			Kind:      session.KindToolResult,
			ToolName:  "Bash",
		},
	}))

	hits, err := s.Search(ctx, "ECONNREFUSED", SessionFilter{
		Since: now.Add(-24 * time.Hour), Until: now,
	}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	h := hits[0]
	require.Equal(t, "a", h.Session.ID)
	require.Equal(t, "tool", h.Role)
	require.Equal(t, session.KindToolResult, h.Kind)
	require.Equal(t, "Bash", h.ToolName)
	require.Equal(t, MatchFieldTurnContent, h.MatchField)
	require.NotZero(t, h.TurnID)
	require.False(t, h.TurnTS.IsZero())
}

func TestInsertTurnsRoundTripsKindAndToolName(t *testing.T) {
	t.Parallel()
	ctx, s, _ := seedSearchStore(t)
	now := time.Now().UTC()
	require.NoError(t, s.InsertTurns(ctx, "a", []session.Turn{
		{Role: "user", Content: "hi", Timestamp: now, Kind: session.KindMessage},
		{
			Role: "tool", Content: "exit 0", Timestamp: now.Add(time.Second),
			Kind: session.KindToolResult, ToolName: "exec_command",
		},
	}))
	got, err := s.GetTurns(ctx, "a")
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, session.KindMessage, got[0].Kind)
	require.Empty(t, got[0].ToolName)
	require.Equal(t, session.KindToolResult, got[1].Kind)
	require.Equal(t, "exec_command", got[1].ToolName)
}

func TestInsertTurnsDefaultsEmptyKindToMessage(t *testing.T) {
	t.Parallel()
	ctx, s, _ := seedSearchStore(t)
	require.NoError(t, s.InsertTurns(ctx, "a", []session.Turn{
		{Role: "user", Content: "plain content", Timestamp: time.Now().UTC()},
	}))
	got, err := s.GetTurns(ctx, "a")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, session.KindMessage, got[0].Kind)
}

// TestSearchExcludesThinkingFromFTS verifies that KindThinking turns
// (Claude extended-thinking, Codex reasoning summary) are stored on
// the base table but never indexed in turns_fts, so search results
// stay focused on chat content. Mirrors the WHEN guard added on the
// AI/AD triggers in migration 0007.
func TestSearchExcludesThinkingFromFTS(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	require.NoError(t, s.InsertTurns(ctx, "a", []session.Turn{
		{
			Role:      "assistant",
			Content:   "thinkinguniqueword inside reasoning",
			Timestamp: now.Add(-time.Hour),
			Kind:      session.KindThinking,
		},
		{
			Role:      "assistant",
			Content:   "chatuniqueword in normal reply",
			Timestamp: now.Add(-30 * time.Minute),
			Kind:      session.KindMessage,
		},
	}))

	// The thinking content survives on the base table.
	turns, err := s.GetTurns(ctx, "a")
	require.NoError(t, err)
	require.Len(t, turns, 2)
	require.Equal(t, session.KindThinking, turns[0].Kind)
	require.Contains(t, turns[0].Content, "thinkinguniqueword")

	// …but FTS does not surface it.
	thinkingHits, err := s.Search(ctx, "thinkinguniqueword",
		SessionFilter{Since: now.Add(-24 * time.Hour), Until: now}, 10)
	require.NoError(t, err)
	require.Empty(t, thinkingHits, "thinking content must not appear in FTS")

	// Regular message content still does.
	chatHits, err := s.Search(ctx, "chatuniqueword",
		SessionFilter{Since: now.Add(-24 * time.Hour), Until: now}, 10)
	require.NoError(t, err)
	require.Len(t, chatHits, 1)
}

func TestSearchSummariesNumbersTurnsBeforeReimport(t *testing.T) {
	t.Parallel()
	ctx, s, now := seedSearchStore(t)
	filter := SessionFilter{Since: now.Add(-24 * time.Hour), Until: now}
	hits, err := s.SearchSummaries(ctx, "deploy", filter, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)

	// A sync between search and display can give the matching turn a new ID.
	turns, err := s.GetTurns(ctx, "b")
	require.NoError(t, err)
	turns = append(turns, session.Turn{Role: "assistant", Content: "done", Timestamp: now})
	require.NoError(t, s.InsertTurns(ctx, "b", turns))
	again, err := s.SearchSummaries(ctx, "deploy", filter, 1)
	require.NoError(t, err)
	require.Len(t, again, 1)
	require.NotEqual(t, hits[0].TurnID, again[0].TurnID)
	require.Equal(t, 1, hits[0].Turn)
	require.Equal(t, 1, again[0].Turn)
}

func TestSearchTurnFollowsGetTurns(t *testing.T) {
	ctx, s := newStore(t)
	at := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"abc-1", "abc-2", "a_c-3"} {
		require.NoError(t, s.UpsertDevice(ctx, Device{ID: "d", FingerprintedAt: at}))
		require.NoError(t, s.UpsertSession(ctx, session.Session{ID: id, Agent: "codex", DeviceID: "d", StartedAt: at, LastActivityAt: at}, nil))
		at = at.Add(time.Minute)
		// The needle comes first by insertion and third by time; one turn shares its time.
		require.NoError(t, s.InsertTurns(ctx, id, []session.Turn{
			{Role: "tool", Content: "needle", Timestamp: at.Add(2 * time.Second)},
			{Role: "user", Content: "one", Timestamp: at},
			{Role: "assistant", Content: "two", Timestamp: at.Add(time.Second)},
			{Role: "assistant", Content: "four", Timestamp: at.Add(2 * time.Second)},
		}))
	}
	hits, err := s.Search(ctx, "needle", SessionFilter{Until: at.Add(time.Hour)}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 3)
	for _, hit := range hits {
		n := hit.Turn
		require.Equal(t, 3, n)
		turns, err := s.GetTurns(ctx, hit.Session.ID)
		require.NoError(t, err)
		require.Equal(t, "needle", turns[n-1].Content)
	}

	ids := func(prefix string, limit int) []string {
		ids, err := s.SessionIDs(ctx, prefix, limit)
		require.NoError(t, err)
		return ids
	}
	require.Equal(t, []string{"abc-2", "abc-1"}, ids("ab", 5))
	require.Equal(t, []string{"abc-2"}, ids("ab", 1))
	require.Equal(t, []string{"a_c-3"}, ids("a_", 5), "a wildcard of LIKE is a letter here")
	require.Empty(t, ids("%", 5))
}
