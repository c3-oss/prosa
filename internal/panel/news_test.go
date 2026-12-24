package panel

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// newsOn is the notice of a page as somebody reads it.
func newsOn(body string) string {
	_, rest, found := strings.Cut(body, `<section class="access-news"`)
	if !found {
		return ""
	}
	box, _, _ := strings.Cut(rest, "</section>")
	_, box, _ = strings.Cut(box, ">")
	return strings.Join(strings.Fields(html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(box, " "))), " ")
}

func TestNewViewersAreTold(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	bia := cookieIn(t, p, "bia", "acme")
	require.Empty(t, newsOn(visit(p, bia, "/").Body.String()))

	at := nowFn().Add(-time.Second)
	one := func(name, level, by string, self bool, at time.Time) *prosav1.NewViewer {
		return &prosav1.NewViewer{Name: name, Level: level, By: by, ByThemselves: self, At: timestamppb.New(at)}
	}
	s.set(func() {
		s.until = 7
		s.news = []*prosav1.NewViewer{
			one("ana", "sessions", "ana", true, at), one("leo", "sessions", "ana", false, at), one("rui", "sessions", "ana", false, at),
			one("<b>eva", "figures", "rui", false, time.Date(2025, 3, 4, 12, 0, 0, 0, time.Local)),
		}
	})
	for _, path := range []string{"/", "/sessions", "/settings", "/people/activity"} {
		said := newsOn(visit(p, bia, path).Body.String())
		require.Contains(t, said, "ana can now read your sessions . This person gave the access to themselves.", path)
		require.Contains(t, said, "leo and rui can now read your sessions . Access given by ana.", path)
		require.Contains(t, said, "<b>eva can now see the figures of your sessions, but not what was said. Access given by rui. Mar 4, 2025, 12:00", path)
		require.Contains(t, said, "See who sees you", path)
	}
	page := visit(p, bia, "/people/you?done=named").Body.String()
	require.NotContains(t, newsOn(page), "See who sees you", "they are there")
	require.Contains(t, page, `name="until" value="7"`)
	require.Contains(t, page, `name="back" value="/people/you"`)
	require.Empty(t, newsOn(visit(p, cookieIn(t, p, "ana", "acme"), "/").Body.String()), "it is for bia only")

	put := submit(p, bia, "/people/you/seen", url.Values{"csrf": {p.tokenOf(bia)}, "until": {"7"}, "back": {"/sessions?last=7d"}})
	require.Equal(t, http.StatusSeeOther, put.Code)
	require.Equal(t, "/sessions?last=7d", put.Header().Get("Location"))
	require.Equal(t, int64(7), s.changes[0].(*prosav1.OrganizationsServicePutAwayNewViewersRequest).Until)
	require.Empty(t, newsOn(visit(p, bia, "/").Body.String()))
	require.Equal(t, "/", submit(p, bia, "/people/you/seen", url.Values{"csrf": {p.tokenOf(bia)}, "back": {"//elsewhere.example"}}).Header().Get("Location"))
	require.Equal(t, http.StatusForbidden, submit(p, bia, "/people/you/seen", url.Values{"until": {"9"}}).Code)
}

// Many changes are still one notice of a few lines.
func TestNewViewersAreNoPile(t *testing.T) {
	t.Parallel()
	s, p := newPeople(t)
	bia := cookieIn(t, p, "bia", "acme")
	add := func(n int) {
		s.set(func() {
			s.news = nil
			for i := range n {
				s.news = append(s.news, &prosav1.NewViewer{Name: fmt.Sprint("p", i), Level: "figures", By: fmt.Sprint("by", i), At: timestamppb.New(nowFn())})
			}
		})
	}
	add(5)
	said := newsOn(visit(p, bia, "/").Body.String())
	require.Contains(t, said, "by4")
	require.NotContains(t, said, "more change")
	add(9)
	said = newsOn(visit(p, bia, "/").Body.String())
	require.NotContains(t, said, "by4")
	require.Contains(t, said, "And 5 more changes")

	s.set(func() {
		for _, one := range s.news {
			one.By = "ana"
		}
	})
	require.Contains(t, newsOn(visit(p, bia, "/").Body.String()), "p0, p1, p2, p3 and 5 more can now see the figures")
}
