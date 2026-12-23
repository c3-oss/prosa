package panel

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

func TestIsLoopbackCallback(t *testing.T) {
	ok := []string{
		"http://127.0.0.1:54321/callback",
		"http://localhost:8080/callback",
		"http://127.0.0.1/callback",
	}
	for _, raw := range ok {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		require.True(t, isLoopbackCallback(u), raw)
	}

	bad := []string{
		"https://127.0.0.1/callback", // not http
		"http://evil.example/callback",
		"http://127.0.0.1/other",
		"http://localhost/", // wrong path
	}
	for _, raw := range bad {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		require.False(t, isLoopbackCallback(u), raw)
	}
}

// The panel must refuse to redirect to a non-loopback target even if the
// server (incorrectly) returns one — defense-in-depth against an open
// redirect. See issue #136.
func TestCliAuthorizeApproveRejectsNonLoopbackRedirect(t *testing.T) {
	t.Parallel()
	fake := &fakeAuthService{redirectURI: "http://evil.example/callback"}
	path, handler := prosav1connect.NewAuthServiceHandler(fake)
	authMux := http.NewServeMux()
	authMux.Handle(path, handler)
	authServer := httptest.NewServer(authMux)
	t.Cleanup(authServer.Close)

	p, err := New(Config{
		ServerURL:     authServer.URL,
		AdminToken:    "secret",
		CookieKey:     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OwnerEmails:   []string{"dev@localhost"},
		ListenAddr:    ":0",
		PublicBaseURL: "http://panel.test",
	})
	require.NoError(t, err)

	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/cli/authorize/approve",
		strings.NewReader(url.Values{
			"request_id": {"req-123"},
			"csrf":       {csrfForTestSessionCookie(t, p, cookie)},
		}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotContains(t, rec.Header().Get("Location"), "evil.example")
}

// Each way to fail says its own reason, before and after the approval.
func TestCliAuthorizeSaysWhatWentWrong(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		state  string
		lookup error
		status int
		says   string
	}{
		"expired":  {state: "EXPIRED", status: http.StatusOK, says: "This login request expired or does not exist."},
		"answered": {state: "APPROVED", status: http.StatusOK, says: "This login request was already answered."},
		"unknown":  {state: "PENDING", lookup: connect.NewError(connect.CodeNotFound, errors.New("unknown")), status: http.StatusOK, says: "This login request expired or does not exist."},
		"no route": {state: "PENDING", lookup: connect.NewError(connect.CodeUnavailable, errors.New("no route")), status: http.StatusBadGateway, says: "The prosa server did not answer"},
		"refused":  {state: "PENDING", status: http.StatusOK, says: "The prosa server did not authorize this device."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path, handler := prosav1connect.NewAuthServiceHandler(&fakeAuthService{state: tc.state, lookup: tc.lookup})
			mux := http.NewServeMux()
			mux.Handle(path, handler)
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			p, _ := newPanelWithPreferences(t)
			p.clients.Auth = prosav1connect.NewAuthServiceClient(server.Client(), server.URL)
			cookie := issueTestSessionCookie(t, p)
			owner := func(r *http.Request) { r.AddCookie(cookie) }

			rec := ask(t, p, http.MethodGet, "/cli/authorize?request_id=one", nil, owner)
			require.Equal(t, tc.status, rec.Code)
			if name == "refused" {
				require.NotContains(t, rec.Body.String(), tc.says, "nobody approved it yet")
			} else {
				require.Contains(t, rec.Body.String(), tc.says)
			}

			rec = ask(t, p, http.MethodPost, "/cli/authorize/approve", url.Values{"request_id": {"one"}, "csrf": {csrfForTestSessionCookie(t, p, cookie)}}, owner)
			require.Equal(t, http.StatusSeeOther, rec.Code)
			rec = ask(t, p, http.MethodGet, rec.Header().Get("Location"), nil, owner)
			require.Equal(t, tc.status, rec.Code)
			require.Contains(t, rec.Body.String(), tc.says)
			require.Equal(t, name == "refused", strings.Contains(rec.Body.String(), "Authorize this device</button>"), "only a pending request can be tried again")
		})
	}
}
