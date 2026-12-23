package panel

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestDeviceNamesTellTwinsApart(t *testing.T) {
	t.Parallel()
	d := deviceNames{"0123456789": "MacBook", "abcdefghij": "MacBook", "k": "Studio", "nameless": "nameless"}
	require.Equal(t, "MacBook (01234567)", d.of("0123456789"))
	require.Equal(t, "MacBook (abcdefgh)", d.of("abcdefghij"))
	require.Equal(t, "Studio", d.of("k"))
	require.Equal(t, "nameless", d.of("nameless"))
	require.Equal(t, "unknown", d.of("unknown"))
	require.Equal(t, []string{"0123456789", "abcdefghij", "k", "nameless"}, d.all())
	require.Equal(t, []string{"0123456789", "abcdefghij"}, d.ids([]string{"MacBook", "abcdefghij"}), "a link may carry a name")
	require.Equal(t, []string{"gone"}, d.ids([]string{"gone"}))
	require.Equal(t, "x", deviceNames(nil).of("x"))
}

// A link to a device shows the sessions its list counted, also when another
// device has the same name.
func TestDeviceLinksMeanOneDevice(t *testing.T) {
	p := newFleetPanel(t, nil,
		&prosav1.Device{Id: "dev-1", FriendlyName: "Laptop"}, &prosav1.Device{Id: "dev-2", FriendlyName: "Laptop"})
	for page, want := range map[string]string{
		"/profiles":                          `/sessions?device=dev-1&last=30d`,
		"/profiles?agent=codex&profile=work": `/sessions?agent=codex&device=dev-1&last=30d&profile=work`,
		"/devices":                           `/sessions?device=dev-1&last=30d`,
	} {
		require.Contains(t, html.UnescapeString(getPage(t, p, page)), want, page)
	}
}

func TestProjectPageListsTwinDevicesApart(t *testing.T) {
	p := newFleetPanel(t, nil,
		&prosav1.Device{Id: "dev-1", FriendlyName: "Laptop"}, &prosav1.Device{Id: "dev-2", FriendlyName: "Laptop"})
	p.index.list = func(context.Context, *prosav1.ListRequest) (*prosav1.ListResponse, error) {
		sessions := atlasSessions()
		for i, s := range sessions {
			s.DeviceId = []string{"dev-1", "dev-2"}[i%2]
			s.ProjectRemote = "git@github.com:acme/rocket.git"
		}
		return &prosav1.ListResponse{Sessions: sessions, TotalCount: int64(len(sessions))}, nil
	}
	place := html.UnescapeString(getPage(t, p, "/projects/acme/rocket"))
	for _, id := range []string{"dev-1", "dev-2"} {
		require.Contains(t, place, `/sessions?device=`+id+`&last=30d&place=acme%2Frocket`)
		require.Contains(t, place, "Laptop ("+id+")")
	}
}

func TestDeviceFilterTakesIDsAndNames(t *testing.T) {
	p := newFleetPanel(t, nil,
		&prosav1.Device{Id: "dev-1", FriendlyName: "Laptop"}, &prosav1.Device{Id: "dev-2", FriendlyName: "Laptop"})
	body := getPage(t, p, "/?device=dev-1")
	require.Contains(t, body, `name="device" value="dev-1" checked`)
	require.NotContains(t, body, `name="device" value="dev-2" checked`)
	require.Contains(t, body, "Laptop (dev-1)")
	require.Contains(t, body, "were in rocket")
	require.Contains(t, getPage(t, p, "/?device=dev-2"), "No work recorded in this window")

	body = getPage(t, p, "/?device=Laptop")
	require.Contains(t, body, `name="device" value="dev-1" checked`)
	require.Contains(t, body, `name="device" value="dev-2" checked`)
	require.Contains(t, body, "were in rocket")
}

// The project page opens with the filters and window of the list behind it.
func TestOpenSessionLinksToItsProjectAsListed(t *testing.T) {
	p := newAtlasPanel(t, nil)
	open := func(current string) string {
		req := httptest.NewRequest(http.MethodGet, "/sessions/one", nil)
		req.Header.Set("HX-Current-URL", "https://panel.test"+current)
		req.AddCookie(cookieFor(t, p, "owner@example.com"))
		sp := sidePanelData{listQuery: sessionListQuery(req), Session: &prosav1.Session{Id: "one", ProjectRemote: "git@github.com:acme/rocket.git"}}
		p.locate(req, &sp)
		return sp.PlaceURL
	}
	require.Equal(t, "/projects/acme/rocket?agent=codex&last=7d", open("/sessions?last=7d&agent=codex&q=x&sort=cost&page=2"))
	require.Equal(t, "/projects/acme/rocket?last=30d", open("/sessions"))

	require.Equal(t, "/projects/acme/rocket?device=dev-1&last=30d", open("/sessions?device=dev-1"))
}

// The address of a list has the IDs it was made with, which an open session
// takes from there. A device may get the name of another one meanwhile.
func TestListOfANamedDeviceKeepsItsID(t *testing.T) {
	p := newFleetPanel(t, nil, &prosav1.Device{Id: "dev-1", FriendlyName: "Laptop"}, &prosav1.Device{Id: "dev-2", FriendlyName: "Studio"})
	for page, want := range map[string]string{
		"/sessions?last=7d&device=Laptop&session=one":  "/sessions?device=dev-1&last=7d&session=one",
		"/sessions?device=Studio&device=dev-1&last=7d": "/sessions?device=dev-1&device=dev-2&last=7d",
		"/sessions?device=dev-2&device=dev-1&last=7d":  "",
		"/sessions?device=gone&last=7d":                "",
	} {
		require.Equal(t, want, redirectOf(t, p, page), page)
	}
}

func redirectOf(t *testing.T, p *Panel, page string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, page, nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec.Header().Get("Location")
}

// follow is getPage for an address that may lead to another.
func follow(t *testing.T, p *Panel, page string) string {
	t.Helper()
	return getPage(t, p, firstNonEmpty(redirectOf(t, p, page), page))
}

func TestProjectPageSaysWhatNeverChanges(t *testing.T) {
	row, other := []barRow{{Name: "Codex"}}, []barRow{{Name: "a"}, {Name: "b"}}
	require.Equal(t, "Every session here ran in Codex, on Laptop.", allWith(row, []barRow{{Name: displayModel(noModel)}}, other, []barRow{{Name: "Laptop"}}))
	require.Empty(t, allWith(other, other, other, other))
}
