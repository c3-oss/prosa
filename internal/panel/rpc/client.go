// Package rpc wraps Connect clients that call prosa-server, pre-injecting
// "Authorization: Admin <token>" so callers never need to remember it.
package rpc

import (
	"net/http"

	"connectrpc.com/connect"

	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

// Clients bundles every server RPC the panel calls.
type Clients struct {
	Sessions    prosav1connect.SessionsServiceClient
	Devices     prosav1connect.DevicesServiceClient
	Auth        prosav1connect.AuthServiceClient
	AppTokens   prosav1connect.AppTokensServiceClient
	Analytics   prosav1connect.AnalyticsServiceClient
	Preferences prosav1connect.PreferencesServiceClient
	Runs        prosav1connect.RunsServiceClient
	Boards      prosav1connect.BoardsServiceClient
	Agents      prosav1connect.AgentsServiceClient
}

// New builds a Clients tied to serverURL, attaching the admin token on
// every request via an HTTP RoundTripper.
func New(serverURL, adminToken string) *Clients {
	hc := &http.Client{
		Transport: &adminTransport{
			token: adminToken,
			base:  http.DefaultTransport,
		},
	}
	return &Clients{
		Sessions:    prosav1connect.NewSessionsServiceClient(hc, serverURL),
		Devices:     prosav1connect.NewDevicesServiceClient(hc, serverURL),
		Auth:        prosav1connect.NewAuthServiceClient(hc, serverURL),
		AppTokens:   prosav1connect.NewAppTokensServiceClient(hc, serverURL),
		Analytics:   prosav1connect.NewAnalyticsServiceClient(hc, serverURL),
		Preferences: prosav1connect.NewPreferencesServiceClient(hc, serverURL),
		Runs:        prosav1connect.NewRunsServiceClient(hc, serverURL),
		Boards:      prosav1connect.NewBoardsServiceClient(hc, serverURL),
		Agents:      prosav1connect.NewAgentsServiceClient(hc, serverURL),
	}
}

// adminTransport stamps every request with the panel's admin token so
// the server recognizes the caller as owner.
type adminTransport struct {
	token string
	base  http.RoundTripper
}

func (t *adminTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Admin "+t.token)
	return t.base.RoundTrip(req)
}

// Code wraps connect.CodeOf for convenience in handlers that want to
// decide whether to retry vs surface an error verbatim.
func Code(err error) connect.Code {
	return connect.CodeOf(err)
}
