package panel

import (
	"bytes"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestSessionPagerDropsSelection(t *testing.T) {
	listed := &prosav1.ListResponse{TotalCount: 150}
	for i := range 150 {
		one := pricedPanelSession(strconv.Itoa(i), "hello", 20)
		one.Agent, one.ProjectRemote = "codex", "A&B"
		listed.Sessions = append(listed.Sessions, one)
	}
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: listed})
	const query = "last=7d&agent=codex&agent=gemini&project=A%26B&sort=started_at&dir=asc&limit=50"
	req := httptest.NewRequest(http.MethodGet, "/sessions?"+query+"&page=2&session=child-a", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	body := html.UnescapeString(rec.Body.String())
	want, err := url.ParseQuery(query)
	require.NoError(t, err)
	for page, label := range map[string]string{"1": "Previous", "3": "Next"} {
		want.Set("page", page)
		require.Contains(t, body, `href="?`+want.Encode()+`">`+label)
	}
}

func TestRelatedSessionLinksPreserveListQuery(t *testing.T) {
	const current = "/sessions?last=7d&agent=codex&agent=gemini&project=A%26B&page=2&sort=cost&dir=asc&q=x%2By&session=one&session=two"
	req := httptest.NewRequest(http.MethodGet, "/sessions/one", nil)
	req.Header.Set("HX-Current-URL", "https://panel.test"+current)
	query := (&Panel{}).sessionListQuery(req)
	original, err := url.Parse(current)
	require.NoError(t, err)
	require.Equal(t, original.Query(), query)

	views, err := loadViews()
	require.NoError(t, err)
	sp := sidePanelData{
		listQuery: query,
		Session:   &prosav1.Session{Id: "one", StartedAt: timestamppb.Now()},
		ParentId:  "parent", PrevSiblingId: "prev", NextSiblingId: "next",
		Children: []*prosav1.Session{{Id: "child & 1", StartedAt: timestamppb.Now()}},
	}
	sp.Branches = buildBranchMap(sp.Session, sp.Children, "one", sp.RelatedURL)
	var out bytes.Buffer
	require.NoError(t, views["side_panel"].ExecuteTemplate(&out, "side_panel_body", sp))
	body := html.UnescapeString(out.String())
	for _, id := range []string{"parent", "prev", "next", "child & 1"} {
		want := original.Query()
		want.Set("session", id)
		target := "/sessions?" + want.Encode()
		require.Contains(t, body, `href="`+target+`"`)
		require.Contains(t, body, `hx-push-url="`+target+`"`)
	}
	require.Equal(t, original.Query(), query)
}

func TestRelatedSessionLinksStayOnSessions(t *testing.T) {
	for _, current := range []string{"", "https://elsewhere.test/other?page=2", ":malformed"} {
		req := httptest.NewRequest(http.MethodGet, "/sessions/one", nil)
		req.Header.Set("HX-Current-URL", current)
		sp := sidePanelData{listQuery: (&Panel{}).sessionListQuery(req)}
		require.Equal(t, "/sessions?session=child", sp.RelatedURL("child"))
	}
}
