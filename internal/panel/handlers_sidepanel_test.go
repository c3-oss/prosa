package panel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

type rawPagesService struct {
	fakeSessionsService
	raw   string
	reads *atomic.Int32
	away  error
}

func (s rawPagesService) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	return connect.NewResponse(&prosav1.GetResponse{Session: pricedPanelSession(req.Msg.Id, "hello", 100)}), nil
}

func (s rawPagesService) GetRaw(_ context.Context, req *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
	s.reads.Add(1)
	if s.away != nil {
		return nil, s.away
	}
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
	var reads atomic.Int32
	p := newPanelWithFakeSessions(t, rawPagesService{raw: first + second + last, reads: &reads})
	_, err := p.loadSidePanel(t.Context(), en, "one", nil)
	require.NoError(t, err)
	require.Zero(t, reads.Load())

	body := getPage(t, p, "/raw/one?offset=0")
	require.Equal(t, int32(1), reads.Load())
	require.Contains(t, body, first+"</pre>")
	require.Contains(t, body, `hx-get="/raw/one?offset=65535"`)
	body = getPage(t, p, "/raw/one?offset=65535")
	require.Contains(t, body, second+"</pre>")
	require.Contains(t, body, `hx-get="/raw/one?offset=131069"`)
	body = getPage(t, p, "/raw/one?offset=131069")
	require.Contains(t, body, last+"</pre>")
	require.NotContains(t, body, "raw-more")
}

func TestRawTroubleStaysInTheDisclosure(t *testing.T) {
	var reads atomic.Int32
	p := newPanelWithFakeSessions(t, rawPagesService{reads: &reads, away: refusal(t, "unreachable")})
	body := getPage(t, p, "/sessions/one")
	require.Contains(t, body, "hello")
	require.NotContains(t, body, "The server says why.")
	require.Zero(t, reads.Load())
	fragment := getPage(t, p, "/raw/one?offset=321")
	require.Contains(t, fragment, "The server says why.")
	require.Contains(t, fragment, `href="/settings/storage"`)
	require.Contains(t, fragment, `hx-get="/raw/one?offset=321"`)
	require.NotContains(t, fragment, `<pre class="raw"`)
}

type anchoredService struct{ pagesService }

func (s anchoredService) Get(ctx context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	if id := req.Msg.TurnId; id > 0 {
		if id > int64(len(s.turns)) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("no such turn"))
		}
		half := int64(req.Msg.TurnLimit) / 2
		req.Msg.TurnOffset = max(0, id-1-half)
		req.Msg.TurnLimit = int32(id - 1 + half - req.Msg.TurnOffset)
	}
	resp, err := s.pagesService.Get(ctx, req)
	resp.Msg.TurnOffset = req.Msg.TurnOffset
	return resp, err
}

func TestTranscriptAnchorAndBothDirections(t *testing.T) {
	s := pagesService{session: pricedPanelSession("one", "A long task", 100)}
	for i := range 1000 {
		s.turns = append(s.turns, &prosav1.Turn{Id: int64(i + 1), Role: "assistant", Content: strconv.Itoa(i + 1)})
	}
	p := newPanelWithFakeSessions(t, anchoredService{s})
	for _, tc := range []struct{ id, first, last int64 }{
		{1, 1, 100}, {500, 400, 599}, {1000, 900, 1000},
	} {
		q := url.Values{"turn": {strconv.FormatInt(tc.id, 10)}}
		sp, err := p.loadSidePanel(t.Context(), en, "one", q)
		require.NoError(t, err)
		require.Equal(t, tc.id, sp.Anchor)
		require.Len(t, sp.Turns, int(tc.last-tc.first+1))
		require.Equal(t, tc.first, sp.Turns[0].ID)
		require.Equal(t, tc.last, sp.Turns[len(sp.Turns)-1].ID)
		require.Equal(t, tc.first-1, sp.OlderCount)
		require.Equal(t, 1000-tc.last, sp.NewerCount)
		require.Equal(t, "/sessions?session=child", sp.RelatedURL("child"))
	}
	get := func(path string, status int) string {
		req := httptest.NewRequest(http.MethodGet, "/sessions/one"+path, nil)
		req.Header.Set("HX-Current-URL", "https://panel.test/sessions?q=task&turn=11")
		req.AddCookie(cookieFor(t, p, "owner@example.com"))
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code)
		return rec.Body.String()
	}
	body := get("?turn=500", 200)
	require.Contains(t, body, `data-anchor="500"`)
	require.Contains(t, body, `data-turn="500"`)
	require.Contains(t, body, `hx-get="/sessions/one/turns?before=399"`)
	require.Contains(t, body, `hx-get="/sessions/one/turns?after=599"`)
	before := get("/turns?before=399", 200)
	require.Contains(t, before, `data-turn="399"`)
	require.NotContains(t, before, `data-turn="400"`)
	require.Contains(t, before, `hx-get="/sessions/one/turns?before=199"`)
	require.NotContains(t, before, "transcript-newer")
	after := get("/turns?after=599", 200)
	require.Contains(t, after, `data-turn="600"`)
	require.NotContains(t, after, `data-turn="599"`)
	require.Contains(t, after, `hx-get="/sessions/one/turns?after=799"`)
	require.NotContains(t, after, "transcript-older")
	require.NotContains(t, get("/turns?after=999", 200), "transcript-newer")
	require.NotContains(t, get("", 200), "data-anchor=")
	gone := get("?turn=1001", 200)
	require.Contains(t, gone, "This turn could not be found")
	require.Contains(t, gone, `data-turn="1000"`)
	get("/turns?before=3&after=7", 400)
	get("/turns?after=-1", 400)
}
