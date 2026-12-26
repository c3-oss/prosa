package handlers

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestTurnCopySourceStreamsManyTinyTurns(t *testing.T) {
	const count = 200_000
	turns := make([]*prosav1.Turn, count)
	for i := range turns {
		turns[i] = &prosav1.Turn{Role: "user", Content: "x"}
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	turns[count-1] = &prosav1.Turn{Role: "tool", Content: "last\x00turn", Ts: timestamppb.New(at), Kind: session.KindToolResult, ToolName: "shell"}

	// Constructing the source must not allocate one projected row per turn.
	allocs := testing.AllocsPerRun(3, func() {
		source := turnCopySource(context.Background(), "s", turns)
		runtime.KeepAlive(source)
	})
	require.Less(t, allocs, 20.0)

	source := turnCopySource(context.Background(), "s", turns)
	for i := range count {
		require.True(t, source.Next())
		values, err := source.Values()
		require.NoError(t, err)
		if i == 0 {
			require.Equal(t, []any{"s", "user", "x", time.Time{}, session.KindMessage, nil}, values)
		}
		if i == count-1 {
			require.Equal(t, []any{"s", "tool", "last turn", at, session.KindToolResult, "shell"}, values)
		}
	}
	require.False(t, source.Next())
	require.NoError(t, source.Err())

	missing := turnCopySource(context.Background(), "s", []*prosav1.Turn{nil})
	require.True(t, missing.Next())
	_, err := missing.Values()
	require.ErrorContains(t, err, "turn 0 is missing")
}
