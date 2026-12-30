package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestShowAroundLocalSearchHit(t *testing.T) {
	goldenStore(t)
	path, err := paths.StorePath()
	require.NoError(t, err)
	s, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	turns := make([]session.Turn, 15)
	for i := range turns {
		turns[i] = session.Turn{Role: "user", Content: fmt.Sprintf("line %d", i), Timestamp: time.Unix(int64(i), 0)}
	}
	turns[7].Content = "needle\nsecond line"
	require.NoError(t, s.InsertTurns(t.Context(), "s1", turns))
	pruned, err := s.MarkPruned(t.Context(), "s1", "hash")
	require.NoError(t, err)
	require.True(t, pruned)
	require.NoError(t, s.Close())

	var hit searchHitJSON
	require.NoError(t, json.Unmarshal([]byte(goldenRun(t, "search", "needle", "--all", "--since", "2026-06-01")), &hit))
	id := strconv.FormatInt(hit.TurnID, 10)
	var got showJSON
	require.NoError(t, json.Unmarshal([]byte(goldenRun(t, "show", "s1", "--around", id, "--max-output-lines", "1")), &got))
	require.Len(t, got.Turns, 11)
	require.Equal(t, "line 2", got.Turns[0].Content)
	require.Equal(t, hit.TurnID, got.Turns[5].TurnID)
	require.Equal(t, 3, got.Turns[0].Turn)
	require.Equal(t, 8, hit.Turn)
	require.Equal(t, hit.Turn, got.Turns[5].Turn)
	require.Equal(t, "needle\n…", got.Turns[5].Content)
	require.Equal(t, "line 12", got.Turns[10].Content)
	require.Len(t, got.Tools, 1)

	out, stderr, err := executeProfilesCommandForTest(t, "show", "s1", "--around", id)
	require.NoError(t, err)
	require.Empty(t, stderr)
	require.Contains(t, out, "[8] user 1970-01-01T00:00:07Z [match]\nneedle\nsecond line")
	require.Contains(t, out, "turns: 15")
	text, _, err := executeProfilesCommandForTest(t, "show", "s1", "--around", id, "--text")
	require.NoError(t, err)
	require.Equal(t, out, text)
	require.NotContains(t, out, "line 13")
	require.NotContains(t, out, "\x1b")
	out, _, err = executeProfilesCommandForTest(t, "show", "s2", "--around", id)
	require.Empty(t, out)
	require.ErrorContains(t, err, "not found in session s2")
}

func TestShowAroundRejectsInvalidFlags(t *testing.T) {
	for _, args := range [][]string{{"--around", "0"}, {"--around", "-1"}, {"--around", "1", "--raw"}, {"--around", "1", "--turns", "2"}} {
		out, _, err := executeProfilesCommandForTest(t, append([]string{"show", "s1"}, args...)...)
		require.Empty(t, out)
		require.ErrorContains(t, err, "--around")
	}
}

type windowServer struct {
	goldenSearchServer
}

func (windowServer) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	r := req.Msg
	if r.Id == "full" {
		if r.TurnId != 0 || r.TurnLimit != 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unexpected window: %v", r))
		}
	} else if r.TurnId != 7 || r.TurnLimit != 11 || r.TurnTail || r.TurnOffset != 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("wrong window: %v", r))
	}
	turn := &prosav1.Turn{Id: 7, Role: "user", Content: "linker"}
	if r.Id == "legacy" {
		turn.Id = 0
	}
	return connect.NewResponse(&prosav1.GetResponse{
		Session:    &prosav1.Session{Id: r.Id},
		Turns:      []*prosav1.Turn{turn},
		TurnOffset: 3, TotalTurns: 4,
	}), nil
}

func TestShowAroundRemoteSearchHit(t *testing.T) {
	freshComputer(t)
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewSessionsServiceHandler(windowServer{}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: server.URL, Token: "made-up"}))

	var hit searchHitJSON
	require.NoError(t, json.Unmarshal([]byte(goldenRun(t, "search", "linker", "--remote", "--all")), &hit))
	id := strconv.FormatInt(hit.TurnID, 10)
	out, _, err := executeProfilesCommandForTest(t, "show", "s1", "--remote", "--around", id)
	require.NoError(t, err)
	require.Contains(t, out, "[4] user")
	require.Contains(t, out, "[match]\nlinker\n")
	require.Contains(t, goldenRun(t, "show", "s1", "--remote", "--around", id), `"turn": 4`)
	require.Contains(t, goldenRun(t, "show", "s1", "--remote", "--around", id), `"turn_id": 7`)
	require.NotContains(t, goldenRun(t, "show", "full", "--remote"), "turn_id")
	out, _, err = executeProfilesCommandForTest(t, "show", "legacy", "--remote", "--around", id)
	require.Empty(t, out)
	require.ErrorContains(t, err, "server version")
}
