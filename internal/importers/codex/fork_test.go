package codex

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

// The records are the ones that Codex 0.80 to 0.180 write, cut to what the parser reads.
func TestForkCountsOnlyItsOwnRequests(t *testing.T) {
	t.Parallel()
	const (
		parent    = "01a2c8b1-0ddf-7272-a1f7-86d2761ecb89"
		forkID    = "01a2c8b1-18f7-7e91-a05a-50204f9e09d7"
		otherTurn = "01a2c8b1-133d-7000-8000-000000000001"
		ownTurn   = "01a2c8b1-1926-7000-8000-000000000002"
	)
	start := time.Date(2026, 12, 30, 20, 42, 59, 0, time.UTC)
	line := func(at time.Duration, kind, payload string) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":%q,"payload":%s}`, start.Add(at).Format(time.RFC3339Nano), kind, payload)
	}
	meta := func(at time.Duration, id, from string) string {
		return line(at, "session_meta", fmt.Sprintf(`{"id":%q%s,"source":"vscode","cwd":"/p"}`, id, from))
	}
	turn := func(at time.Duration, id string) string {
		return line(at, "event_msg", fmt.Sprintf(`{"type":"task_started","turn_id":%q}`, id)) + "\n" +
			line(at, "turn_context", fmt.Sprintf(`{"turn_id":%q,"model":"gpt-5.5"}`, id))
	}
	count := func(at time.Duration, total, last int) string {
		usage := func(n int) string {
			return fmt.Sprintf(`{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d}`, n*1000, n*100, n*1100)
		}
		return line(at, "event_msg", fmt.Sprintf(`{"type":"token_count","info":{"total_token_usage":%s,"last_token_usage":%s}}`, usage(total), usage(last)))
	}
	from := fmt.Sprintf(`,"forked_from_id":%q`, parent)
	ms := time.Millisecond

	for _, tc := range []struct {
		name  string
		lines []string
		own   int
	}{
		{"history and counters copied", []string{
			meta(0, forkID, from), meta(4*ms, parent, ""),
			turn(5*ms, otherTurn), count(6*ms, 1, 1), count(7*ms, 2, 1),
			turn(18*ms, ownTurn), count(400*ms, 2, 1), count(401*ms, 3, 1), count(900*ms, 5, 2),
		}, 3},
		{"copied without turn ids or the id of the other session", []string{
			meta(0, forkID, ""), meta(0, parent, ""),
			turn(1*ms, ""), count(2*ms, 1, 1), count(2*ms, 2, 1),
			turn(28*ms, ""), count(1340*ms, 2, 1), count(1341*ms, 3, 1),
		}, 1},
		{"only the counter goes on", []string{
			meta(0, forkID, from), turn(30*ms, ownTurn), count(200*ms, 3, 1), count(500*ms, 4, 1),
		}, 2},
		{"history copied without counters", []string{
			meta(0, forkID, from), meta(2*ms, parent, ""), turn(3*ms, otherTurn),
			turn(60*ms, ownTurn), count(200*ms, 1, 1),
		}, 1},
		{"not used yet", []string{
			meta(0, forkID, from), meta(4*ms, parent, ""), turn(5*ms, otherTurn), count(6*ms, 2, 1),
		}, 0},
		{"stopped before the first answer", []string{
			meta(0, forkID, from), meta(4*ms, parent, ""), turn(5*ms, otherTurn), count(6*ms, 2, 1),
			turn(18*ms, ownTurn), count(400*ms, 2, 1),
		}, 0},
		{"no fork", []string{
			meta(0, forkID, ""), turn(5*ms, ownTurn), count(6*ms, 1, 1), count(7*ms, 2, 1),
		}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "rollout-2026-12-30T20-42-59-"+forkID+".jsonl")
			require.NoError(t, os.WriteFile(path, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600))
			sess, _, _, state, err := parseSession(context.Background(), path, slog.Default())
			require.NoError(t, err)
			if tc.own == 0 {
				require.Nil(t, sess.Usage)
				require.Empty(t, sess.Requests)
				require.Equal(t, session.UsageStateUnknown, state, "it stays in the timeline")
				return
			}
			require.Equal(t, session.UsageStatePresent, state)
			require.EqualValues(t, tc.own*1100, sess.Usage.TotalTokens)
			require.EqualValues(t, tc.own*1000, sess.Usage.InputTokens)
			require.Equal(t, session.RequestCoverageComplete, sess.RequestCoverage)
			var sum session.TokenUsage
			for _, request := range sess.Requests {
				sum.Add(request.Usage)
			}
			require.Equal(t, *sess.Usage, sum)
		})
	}
}
