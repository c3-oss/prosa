package panel

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestResolveSessionsSort(t *testing.T) {
	t.Parallel()
	sort, dir := resolveSessionsSort("", "", false)
	if sort != "started_at" || dir != "desc" {
		t.Fatalf("default got %q %q", sort, dir)
	}
	sort, dir = resolveSessionsSort("agent", "", false)
	if sort != "agent" || dir != "asc" {
		t.Fatalf("agent default got %q %q", sort, dir)
	}
	sort, dir = resolveSessionsSort("total_tokens", "asc", false)
	if sort != "total_tokens" || dir != "asc" {
		t.Fatalf("explicit got %q %q", sort, dir)
	}
}

func TestNextSortURL_threeState_descDefault(t *testing.T) {
	t.Parallel()
	base := url.Values{"q": {"hello"}, "last": {"30d"}}
	activeSort, activeDir := resolveSessionsSort("", "", false)

	// inactive column -> sort with default dir (no dir param)
	got := nextSortURL(base, "total_tokens", activeSort, activeDir, "started_at")
	if !strings.Contains(got, "sort=total_tokens") || strings.Contains(got, "dir=") {
		t.Fatalf("first click: %q", got)
	}

	// active default -> reverse
	activeSort, activeDir = resolveSessionsSort("total_tokens", "", false)
	got = nextSortURL(base, "total_tokens", activeSort, activeDir, "started_at")
	if !strings.Contains(got, "sort=total_tokens") || !strings.Contains(got, "dir=asc") {
		t.Fatalf("second click: %q", got)
	}

	// active reversed -> clear
	activeSort, activeDir = resolveSessionsSort("total_tokens", "asc", false)
	got = nextSortURL(base, "total_tokens", activeSort, activeDir, "started_at")
	if strings.Contains(got, "sort=") || strings.Contains(got, "dir=") {
		t.Fatalf("third click: %q", got)
	}
	if !strings.Contains(got, "q=hello") {
		t.Fatalf("filters preserved: %q", got)
	}
}

func TestNextSortURL_threeState_ascDefault(t *testing.T) {
	t.Parallel()
	base := url.Values{}
	activeSort, activeDir := resolveSessionsSort("", "", false)

	got := nextSortURL(base, "agent", activeSort, activeDir, "started_at")
	if !strings.Contains(got, "sort=agent") || strings.Contains(got, "dir=") {
		t.Fatalf("first click: %q", got)
	}

	activeSort, activeDir = resolveSessionsSort("agent", "", false)
	got = nextSortURL(base, "agent", activeSort, activeDir, "started_at")
	if !strings.Contains(got, "dir=desc") {
		t.Fatalf("second click: %q", got)
	}

	activeSort, activeDir = resolveSessionsSort("agent", "desc", false)
	got = nextSortURL(base, "agent", activeSort, activeDir, "started_at")
	if strings.Contains(got, "sort=") {
		t.Fatalf("third click: %q", got)
	}
}

func TestSessionsPageMarksTheActiveSort(t *testing.T) {
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{pricedPanelSession("one", "hello", 20)}, TotalCount: 1},
	})
	for query, want := range map[string]string{
		"":                    `aria-current="true" title="Sorted high to low">Time`,
		"?sort=agent&dir=asc": `aria-current="true" title="Sorted low to high">Agent`,
	} {
		body := getPage(t, p, "/sessions"+query)
		require.Contains(t, body, want)
		require.Equal(t, 1, strings.Count(body, `title="Sorted `))
	}
}

// A search starts with its best matches. Any other order is one the reader
// chose, and reaches the server.
func TestSearchKeepsTheChosenOrder(t *testing.T) {
	var asked []*prosav1.ListRequest
	older, newer := pricedPanelSession("older", "best match", 20), pricedPanelSession("newer", "weaker match", 5000)
	older.StartedAt, newer.StartedAt = timestamppb.New(time.Now().Add(-49*time.Hour)), timestamppb.New(time.Now().Add(-time.Hour))
	for _, s := range []*prosav1.Session{older, newer} {
		s.ProjectRemote = "git@github.com:acme/rocket.git"
	}
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{older, newer}, TotalCount: 2},
		onList:       func(req *prosav1.ListRequest) { asked = append(asked, req) },
	})
	order := func(query string) (first, sort, dir, body string) {
		asked = nil
		body = getPage(t, p, "/sessions?q=match"+query)
		first = "older"
		if strings.Index(body, "weaker match") < strings.Index(body, "best match") {
			first = "newer"
		}
		return first, asked[0].SortBy, asked[0].SortDir, body
	}
	for _, place := range []string{"", "&place=acme%2Frocket"} {
		first, sort, _, body := order(place)
		searches := 0
		for _, req := range asked {
			if req.Query != "" {
				searches++
			}
		}
		require.Equal(t, 1, searches, "the feed and the projects beside it share a search")
		require.Equal(t, []string{"older", ""}, []string{first, sort})
		require.Contains(t, body, `aria-current="true" title="Best matches first">Relevance`)
		require.NotContains(t, body, `class="feed-day"`, "days would split a list that is not in order of time")
		require.Contains(t, body, `sort=started_at`)

		first, _, _, body = order(place + "&sort=cost")
		require.Equal(t, "newer", first)
		require.Contains(t, body, `aria-current="true" title="Sorted high to low">Spend`)
	}
	_, sort, dir, body := order("&sort=started_at")
	require.Equal(t, []string{"started_at", "desc"}, []string{sort, dir})
	require.Contains(t, body, `class="feed-day"`)
	_, sort, dir, _ = order("&sort=device&dir=desc")
	require.Equal(t, []string{"device", "desc"}, []string{sort, dir})
	_, sort, _, _ = order("&sort=nonsense")
	require.Empty(t, sort)
}
