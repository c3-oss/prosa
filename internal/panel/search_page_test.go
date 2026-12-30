package panel

import (
	"html"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestSearchFetchesOnlyVisibleResultsAndLinksToTurn(t *testing.T) {
	row := atlasSessions()[0]
	var calls []*prosav1.ListRequest
	p := newPanelWithFakeSessions(t, fakeSessionsService{listPage: func(req *prosav1.ListRequest) *prosav1.ListResponse {
		if req.Query == "" {
			return &prosav1.ListResponse{}
		}
		calls = append(calls, req)
		out := &prosav1.ListResponse{TotalCount: 10000}
		if req.Offset < 10000 {
			out.Sessions = []*prosav1.Session{row}
			out.Matches = map[string]*prosav1.SearchHit{row.Id: {TurnId: 73, Snippet: "«needle» <b>found</b>"}}
		}
		return out
	}})
	body := getPage(t, p, "/sessions?q=needle&page=2&turn=22")
	require.Len(t, calls, 1)
	require.Equal(t, int32(50), calls[0].Limit)
	require.Equal(t, int32(50), calls[0].Offset)
	require.True(t, calls[0].IncludeMatches)
	require.Contains(t, body, "10,000 matches")
	require.Contains(t, body, "Page 2 of 200")
	require.Contains(t, body, "«needle» &lt;b&gt;found&lt;/b&gt;")
	require.Contains(t, body, `hx-get="/sessions/one?turn=73"`)
	require.Contains(t, html.UnescapeString(body), `href="/sessions?page=2&q=needle&session=one&turn=73"`)
	require.NotContains(t, body, "turn=22")

	body = getPage(t, p, "/sessions?q=needle&page=500")
	require.Len(t, calls, 3)
	require.Equal(t, int32(9950), calls[2].Offset)
	require.Contains(t, body, "Page 200 of 200")
}
