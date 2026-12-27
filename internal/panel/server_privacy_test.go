package panel

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Pages hold transcripts, and the browser may be shared.
func TestTheBrowserKeepsNoPages(t *testing.T) {
	t.Parallel()
	p := newAtlasPanel(t, nil)
	require.Contains(t, getPage(t, p, "/sessions"), `<meta name="htmx-config" content='{"historyCacheSize": 0}'>`)

	cookie := cookieFor(t, p, "owner@example.com")
	for _, path := range []string{"/", "/sessions", "/sessions/one", "/raw/one"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"), path)
	}

	req := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(url.Values{"csrf": {csrfForTestSessionCookie(t, p, cookie)}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, `"cache", "storage"`, rec.Header().Get("Clear-Site-Data"))
}

func TestLogoutRejectsAnonymousMultipartBeforeReading(t *testing.T) {
	p := newPanelWithOwners(t, "owner@example.com")
	body := strings.NewReader(strings.Repeat("x", maxFormBytes+1))
	req := httptest.NewRequest(http.MethodPost, "/logout", body)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusFound, rec.Code)
	require.Contains(t, rec.Header().Get("Location"), "/login")
	require.Equal(t, maxFormBytes+1, body.Len())
}

func TestFormLimitWithUnknownLength(t *testing.T) {
	p := newPanelWithOwners(t, "owner@example.com")
	for _, path := range []string{"/logout", "/settings/theme"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("name="+strings.Repeat("x", maxFormBytes)))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookieFor(t, p, "owner@example.com"))
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	}
}
