package rpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

// A server that reads a large file before it answers takes longer than any other call.
func TestWaitingForAnAnswer(t *testing.T) {
	limit := func(c *http.Client) time.Duration {
		return c.Transport.(*bearerTransport).base.(*http.Transport).ResponseHeaderTimeout
	}
	require.Equal(t, time.Minute, limit(httpClient("")))
	require.Equal(t, time.Hour, limit(waitingClient("", time.Hour)))
}

func TestRedirectToAnotherServerIsRefused(t *testing.T) {
	var reached []string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Header.Get("Authorization"))
	}))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer first.Close()

	_, err := Sessions(first.URL, "made-up").Get(context.Background(), connect.NewRequest(&prosav1.GetRequest{Id: "s1"}))
	require.Contains(t, ConnectError(err), "run `prosa login --server "+other.URL+"`")
	require.True(t, connect.IsWireError(err), "sync shows only the text of an error that a server sent")

	_, err = Auth(first.URL).BeginLogin(context.Background(), connect.NewRequest(&prosav1.BeginLoginRequest{}))
	require.Contains(t, ConnectError(err), other.URL)
	require.Empty(t, reached)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRedirectStaysOnSchemeHostAndPort(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		follows  bool
	}{
		{"https://prosa.example.com/a", "/b", true},
		{"https://prosa.example.com/a", "https://PROSA.example.com:443/b", true},
		{"https://prosa.example.com/a", "https://elsewhere.example.com/a", false},
		{"https://prosa.example.com/a", "//elsewhere.example.com/a", false},
		{"https://prosa.example.com/a", "https://prosa.example.com:8443/a", false},
		{"https://prosa.example.com/a", "http://prosa.example.com/a", false},
		{"http://localhost:7070/a", "http://127.0.0.1:7070/a", false},
	} {
		t.Run(tc.from+" to "+tc.to, func(t *testing.T) {
			var sent []string
			client := &http.Client{Transport: &bearerTransport{token: "made-up", base: roundTrip(func(r *http.Request) (*http.Response, error) {
				sent = append(sent, r.Header.Get("Authorization"))
				rec := httptest.NewRecorder()
				if len(sent) == 1 {
					rec.Header().Set("Location", tc.to)
					rec.WriteHeader(http.StatusPermanentRedirect)
				}
				resp := rec.Result()
				resp.Request = r
				return resp, nil
			})}}
			resp, err := client.Post(tc.from, "application/json", strings.NewReader("{}"))
			if tc.follows {
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				require.Equal(t, []string{"Bearer made-up", "Bearer made-up"}, sent)
				return
			}
			require.ErrorContains(t, err, "prosa login --server ")
			require.Len(t, sent, 1)
		})
	}
}

type pushRecorder struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	raw []byte
}

func (p *pushRecorder) Push(_ context.Context, req *connect.Request[prosav1.PushRequest]) (*connect.Response[prosav1.PushResponse], error) {
	p.raw = req.Msg.Raw
	return connect.NewResponse(&prosav1.PushResponse{}), nil
}

func TestPushIsCompressed(t *testing.T) {
	raw := []byte(strings.Repeat(`{"type":"user","message":"hello"}`+"\n", 10_000))
	var got pushRecorder
	_, handler := prosav1connect.NewSessionsServiceHandler(&got, connect.WithReadMaxBytes(2*len(raw)))
	var encoding string
	var sent int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoding, sent = r.Header.Get("Content-Encoding"), r.ContentLength
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	_, err := Sessions(srv.URL, "token").Push(context.Background(), connect.NewRequest(&prosav1.PushRequest{Raw: raw}))
	require.NoError(t, err)
	require.Equal(t, "gzip", encoding)
	require.Less(t, sent, int64(len(raw)/10))
	require.Equal(t, raw, got.raw)
}
