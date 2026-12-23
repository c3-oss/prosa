package panel

import (
	"net/url"
	"regexp"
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
		require.Equal(t, 2, strings.Count(body, `title="Sorted `), "its column and the menu of narrow pages")
	}
}

// A search starts with its best matches. The panel puts them in any other
// order.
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
	order := func(query string) (first, body string) {
		asked = nil
		body = getPage(t, p, "/sessions?q=match"+query)
		rows := regexp.MustCompile(`<span class="line-title">(best|weaker) match</span>`).FindAllStringSubmatch(body, -1)
		require.Len(t, rows, 2, query)
		require.NotEqual(t, rows[0], rows[1], query)
		first = map[string]string{"best": "older", "weaker": "newer"}[rows[0][1]]
		searches := 0
		for _, req := range asked {
			if req.Query != "" {
				searches++
				require.Empty(t, req.SortBy)
			}
		}
		require.Equal(t, 1, searches, "the feed and the projects beside it share a search")
		return first, body
	}
	for _, place := range []string{"", "&place=acme%2Frocket"} {
		first, body := order(place)
		require.Equal(t, "older", first)
		require.Contains(t, body, `aria-current="true" title="Best matches first">Relevance`)
		require.NotContains(t, body, `class="feed-day"`, "days would split a list that is not in order of time")
		require.Contains(t, body, `sort=started_at`)

		first, body = order(place + "&sort=cost")
		require.Equal(t, "newer", first)
		require.Contains(t, body, `aria-current="true" title="Sorted high to low">Spend`)

		first, body = order(place + "&sort=started_at")
		require.Equal(t, "newer", first)
		require.Contains(t, body, `class="feed-day"`)
		first, _ = order(place + "&sort=agent")
		require.Equal(t, "newer", first, "equal rows go from the newest to the oldest")
		first, _ = order(place + "&sort=nonsense")
		require.Equal(t, "older", first)
	}
}
