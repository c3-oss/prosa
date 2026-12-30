package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
)

type whoamiServer struct {
	prosav1connect.UnimplementedAuthServiceHandler
	answer *prosav1.WhoamiResponse
	err    error
}

func (s whoamiServer) Whoami(context.Context, *connect.Request[prosav1.WhoamiRequest]) (*connect.Response[prosav1.WhoamiResponse], error) {
	if s.err != nil {
		return nil, s.err
	}
	return connect.NewResponse(s.answer), nil
}

func TestSetupChecksTheSavedLogin(t *testing.T) {
	for name, tc := range map[string]struct {
		server whoamiServer
		keeps  bool
		says   string
	}{
		"holds":     {whoamiServer{answer: &prosav1.WhoamiResponse{}}, true, "step=auth\tstatus=cached\n"},
		"of whom":   {whoamiServer{answer: &prosav1.WhoamiResponse{Person: "Marlow", Organization: "Harborline"}}, true, "step=auth\tstatus=cached\nstep=auth\tperson=Marlow, Harborline\n"},
		"ended":     {whoamiServer{err: connect.NewError(connect.CodeUnauthenticated, nil)}, false, "step=auth\tstatus=ended\n"},
		"no answer": {whoamiServer{err: connect.NewError(connect.CodeUnavailable, nil)}, true, "step=auth\tstatus=unchecked\n"},
		"older":     {whoamiServer{err: connect.NewError(connect.CodeUnimplemented, nil)}, true, "step=auth\tstatus=cached\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PROSA_CONFIG_HOME", t.TempDir())
			mux := http.NewServeMux()
			mux.Handle(prosav1connect.NewAuthServiceHandler(tc.server))
			srv := httptest.NewServer(mux)
			defer srv.Close()
			require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: srv.URL, Token: "token", DeviceID: "laptop"}))

			out, into, err := os.Pipe()
			require.NoError(t, err)
			stdout := os.Stdout
			os.Stdout = into
			kept := keepLogin(t.Context(), srv.URL, false)
			os.Stdout = stdout
			require.NoError(t, into.Close())
			said, err := io.ReadAll(out)
			require.NoError(t, err)
			require.Equal(t, tc.keeps, kept)
			require.Equal(t, tc.says, string(said))
		})
	}
}
