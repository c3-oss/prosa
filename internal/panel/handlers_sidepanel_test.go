package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

type rawPagesService struct {
	fakeSessionsService
	raw string
}

func (s rawPagesService) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	return connect.NewResponse(&prosav1.GetResponse{Session: pricedPanelSession(req.Msg.Id, "hello", 100)}), nil
}

func (s rawPagesService) GetRaw(_ context.Context, req *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
	size := int64(len(s.raw))
	start := min(req.Msg.Offset, size)
	end := min(start+int64(req.Msg.Limit), size)
	return connect.NewResponse(&prosav1.GetRawResponse{
		Chunk: []byte(s.raw[start:end]), TotalSize: size, Eof: end == size,
	}), nil
}

func TestRawOffsetsAcrossUTF8Boundaries(t *testing.T) {
	first := strings.Repeat("a", 65535)
	second := "é" + strings.Repeat("b", 65532)
	last := "🚀 café"
	p := newPanelWithFakeSessions(t, rawPagesService{raw: first + second + last})
	sp, err := p.loadSidePanel(t.Context(), en, "one", nil)
	require.NoError(t, err)
	require.Equal(t, first, sp.Chunk)
	require.Equal(t, "/raw/one?offset=65535", sp.NextURL)

	get := func(path string) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookieFor(t, p, "owner@example.com"))
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}
	body := get(sp.NextURL)
	require.Contains(t, body, second+"</pre>")
	require.Contains(t, body, `hx-get="/raw/one?offset=131069"`)
	body = get("/raw/one?offset=131069")
	require.Contains(t, body, last+"</pre>")
	require.NotContains(t, body, "raw-more")
}
