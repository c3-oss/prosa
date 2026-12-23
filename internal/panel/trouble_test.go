package panel

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestTroubleIsAPage(t *testing.T) {
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.fail = func(*prosav1.ListRequest) error {
		return connect.NewError(connect.CodeUnavailable, errors.New("no route"))
	}
	ask := func(path string, part bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookieFor(t, p, "owner@example.com"))
		if part {
			req.Header.Set("HX-Request", "true")
		}
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		return rec
	}

	for _, path := range []string{"/", "/sessions?last=7d", "/projects", "/insights/models", "/profiles", "/devices"} {
		rec := ask(path, false)
		require.Equal(t, http.StatusBadGateway, rec.Code, path)
		require.Contains(t, rec.Body.String(), "<h1>The prosa server did not answer</h1>", path)
		require.Contains(t, rec.Body.String(), `href="`+path+`">Try again</a>`)
	}
	for _, path := range []string{"/nowhere", "/insights/nope"} {
		rec := ask(path, false)
		require.Equal(t, http.StatusNotFound, rec.Code, path)
		require.Equal(t, "en-US", rec.Result().Header.Get("Content-Language"), path) //nolint:bodyclose // the recorder keeps it in memory
		require.Contains(t, rec.Body.String(), `href="/">Go to Home</a>`, path)
	}
	part := ask("/projects", true)
	require.Equal(t, http.StatusBadGateway, part.Code)
	require.NotContains(t, part.Body.String(), "<h1>")
}

func TestAListSaysThatItsSessionIsMissing(t *testing.T) {
	server := &fakeServer{}
	server.push("one", "", "/p/a", time.Now(), 1)
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	require.Contains(t, getPage(t, p, "/sessions?session=gone"), "The session in this address was not found.")
	require.NotContains(t, getPage(t, p, "/sessions?session=one"), "The session in this address")
}
