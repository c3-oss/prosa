package panel

import (
	"bytes"
	"html"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestGitReferencesInDetailsAndSessionFilters(t *testing.T) {
	one := pricedPanelSession("one", "fix login", 24)
	one.ProjectRemote = "git@github.com:acme/rocket.git"
	one.Branches = []string{"fix/a+b"}
	one.PullRequests = []string{"acme/rocket#12"}
	sp := sidePanelData{Session: one, Place: placeOf(one.ProjectRemote)}
	views, err := loadViews()
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, views["side_panel"].ExecuteTemplate(&out, "side_panel_body", sp))
	body := html.UnescapeString(out.String())
	require.Contains(t, body, `href="/sessions?branch=fix%2Fa%2Bb&group_subagents=off&last=all&place=acme%2Frocket"`)
	require.Contains(t, body, `href="/sessions?group_subagents=off&last=all&pr=acme%2Frocket%2312"`)

	other := pricedPanelSession("other", "other PR", 5)
	other.Branches = one.Branches
	other.PullRequests = []string{"acme/other#12"}
	unrelated := pricedPanelSession("unrelated", "unrelated branch", 7)
	unrelated.PullRequests = one.PullRequests
	p := newPanelWithFakeSessions(t, fakeSessionsService{listPage: func(req *prosav1.ListRequest) *prosav1.ListResponse {
		if req.Query != "" {
			if req.Branch != "fix/a+b" || req.PullRequest != "acme/rocket#12" {
				t.Errorf("search lost filters, got %s and %s", req.Branch, req.PullRequest)
			}
			return &prosav1.ListResponse{Sessions: []*prosav1.Session{one}, TotalCount: 1}
		}
		return &prosav1.ListResponse{Sessions: []*prosav1.Session{one, other, unrelated}, TotalCount: 3}
	}})
	for _, extra := range []string{"", "&q=login"} {
		body = html.UnescapeString(getPage(t, p, "/sessions?branch=fix%2Fa%2Bb&pr=acme%2Frocket%2312"+extra))
		require.Contains(t, body, `hx-get="/sessions/one`)
		require.NotContains(t, body, `hx-get="/sessions/other`)
		require.NotContains(t, body, `hx-get="/sessions/unrelated`)
		require.Contains(t, body, `name="branch" value="fix/a+b"`)
		require.Contains(t, body, `name="pr" value="acme/rocket#12"`)
	}
}
