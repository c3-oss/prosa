// Package rpc wraps Connect clients that call prosa-server. Each call carries
// the panel's token and the person it is made for.
package rpc

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

// Clients bundles every server RPC the panel calls.
type Clients struct {
	Sessions      prosav1connect.SessionsServiceClient
	Devices       prosav1connect.DevicesServiceClient
	Auth          prosav1connect.AuthServiceClient
	AppTokens     prosav1connect.AppTokensServiceClient
	Analytics     prosav1connect.AnalyticsServiceClient
	Preferences   prosav1connect.PreferencesServiceClient
	Organizations prosav1connect.OrganizationsServiceClient
	Storage       prosav1connect.StorageServiceClient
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
	about := connect.WithInterceptors(aboutPeople)
	return &Clients{
		Sessions:      prosav1connect.NewSessionsServiceClient(hc, serverURL, about),
		Devices:       prosav1connect.NewDevicesServiceClient(hc, serverURL),
		Auth:          prosav1connect.NewAuthServiceClient(hc, serverURL),
		AppTokens:     prosav1connect.NewAppTokensServiceClient(hc, serverURL),
		Analytics:     prosav1connect.NewAnalyticsServiceClient(hc, serverURL, about),
		Preferences:   prosav1connect.NewPreferencesServiceClient(hc, serverURL),
		Organizations: prosav1connect.NewOrganizationsServiceClient(hc, serverURL),
		Storage:       prosav1connect.NewStorageServiceClient(hc, serverURL),
	}
}

// Viewer is the person that a call is made for, and whose sessions it is about.
type Viewer struct {
	Email, Organization string
	People              []string // empty is everyone they see
}

type viewerKey struct{}

// WithViewer makes the calls under ctx for a person. The server reads nothing
// without one.
func WithViewer(ctx context.Context, v Viewer) context.Context {
	return context.WithValue(ctx, viewerKey{}, v)
}

// Stamp says in the headers of a request who it is for.
func Stamp(req *http.Request, token string) {
	v, _ := req.Context().Value(viewerKey{}).(Viewer)
	req.Header.Set("Authorization", "Admin "+token)
	req.Header.Set("Prosa-Email", v.Email)
	req.Header.Set("Prosa-Organization", v.Organization)
}

// aboutPeople restricts lists and reports to the people of the viewer, so that no
// page can forget to.
var aboutPeople = connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		v, _ := ctx.Value(viewerKey{}).(Viewer)
		switch msg := req.Any().(type) {
		case *prosav1.ListRequest:
			msg.People = v.People
		case *prosav1.SearchRequest:
			msg.People = v.People
		case *prosav1.GetReportRequest:
			msg.People = v.People
		}
		return next(ctx, req)
	}
})

// adminTransport stamps every request.
type adminTransport struct {
	token string
	base  http.RoundTripper
}

func (t *adminTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	Stamp(req, t.token)
	return t.base.RoundTrip(req)
}

// Code wraps connect.CodeOf for convenience in handlers that want to
// decide whether to retry vs surface an error verbatim.
func Code(err error) connect.Code {
	return connect.CodeOf(err)
}
