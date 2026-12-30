// Package handlers binds the Connect-generated service interfaces to
// the prosa internal/server services (auth, sessions, devices).
package handlers

import (
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// AuthHandler is the Connect implementation backed by *auth.Service.
type AuthHandler struct {
	prosav1connect.UnimplementedAuthServiceHandler
	Svc *auth.Service
}

func NewAuthHandler(svc *auth.Service) *AuthHandler {
	return &AuthHandler{Svc: svc}
}

func (h *AuthHandler) BeginLogin(ctx context.Context, req *connect.Request[prosav1.BeginLoginRequest]) (*connect.Response[prosav1.BeginLoginResponse], error) {
	if req.Msg.Hostname == "" || req.Msg.DeviceFingerprint == "" ||
		req.Msg.CodeChallenge == "" || req.Msg.RedirectUri == "" || req.Msg.ClientState == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			missingFields("hostname", "device_fingerprint", "code_challenge", "redirect_uri", "client_state"))
	}
	res, err := h.Svc.Begin(ctx,
		req.Msg.Hostname, req.Msg.DeviceFingerprint,
		req.Msg.CodeChallenge, req.Msg.RedirectUri, req.Msg.ClientState)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return connect.NewResponse(&prosav1.BeginLoginResponse{
		AuthorizeUrl: res.AuthorizeURL,
		RequestId:    res.RequestID,
		ExpiresIn:    res.ExpiresIn,
	}), nil
}

func (h *AuthHandler) ExchangeCode(ctx context.Context, req *connect.Request[prosav1.ExchangeCodeRequest]) (*connect.Response[prosav1.ExchangeCodeResponse], error) {
	if req.Msg.Code == "" || req.Msg.CodeVerifier == "" || req.Msg.RedirectUri == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			missingFields("code", "code_verifier", "redirect_uri"))
	}
	res, err := h.Svc.Exchange(ctx, req.Msg.Code, req.Msg.CodeVerifier, req.Msg.RedirectUri)
	if err != nil {
		return nil, connect.NewError(connect.CodePermissionDenied, err)
	}
	return connect.NewResponse(&prosav1.ExchangeCodeResponse{
		Token:    res.Token,
		DeviceId: res.DeviceID,
	}), nil
}

func (h *AuthHandler) GetLoginRequest(ctx context.Context, req *connect.Request[prosav1.GetLoginRequestRequest]) (*connect.Response[prosav1.GetLoginRequestResponse], error) {
	if req.Msg.RequestId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("request_id"))
	}
	res, err := h.Svc.GetRequest(ctx, req.Msg.RequestId)
	if errors.Is(err, auth.ErrUnknownRequest) {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&prosav1.GetLoginRequestResponse{
		Hostname:    res.Hostname,
		Fingerprint: res.Fingerprint,
		ExpiresAt:   timestamppb.New(res.ExpiresAt),
		State:       res.State,
	}), nil
}

func (h *AuthHandler) ApproveLogin(ctx context.Context, req *connect.Request[prosav1.ApproveLoginRequest]) (*connect.Response[prosav1.ApproveLoginResponse], error) {
	if req.Msg.RequestId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("request_id"))
	}
	if !slices.Contains([]string{"", auth.KeepEarlier, auth.ShareEarlier}, req.Msg.Earlier) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(`earlier must be "keep" or "share"`))
	}
	res, err := h.Svc.Approve(ctx, auth.CallerFrom(ctx), req.Msg.RequestId, req.Msg.Earlier)
	if err != nil {
		return nil, connect.NewError(connect.CodePermissionDenied, err)
	}
	return connect.NewResponse(&prosav1.ApproveLoginResponse{
		Code:        res.Code,
		RedirectUri: res.RedirectURI,
		ClientState: res.ClientState,
	}), nil
}

func (h *AuthHandler) Whoami(ctx context.Context, _ *connect.Request[prosav1.WhoamiRequest]) (*connect.Response[prosav1.WhoamiResponse], error) {
	caller := auth.CallerFrom(ctx)
	out := &prosav1.WhoamiResponse{DeviceId: caller.Device}
	var organization, name, email string
	var alone bool
	err := h.Svc.Pool.QueryRow(ctx, `
		SELECT d.hostname, d.friendly_name, o.name, p.name,
		       `+addressIn("o.id", "p.id")+`,
		       NOT EXISTS (SELECT 1 FROM people q WHERE q.id <> p.id)
		       AND NOT EXISTS (SELECT 1 FROM organization_people op WHERE op.person_id = p.id AND op.organization_id <> o.id AND op.left_at IS NULL)
		FROM devices d
		JOIN organizations o ON o.id = d.organization_id
		JOIN people p ON p.id = d.person_id
		WHERE d.id = $1`, caller.Device).Scan(&out.Hostname, &out.FriendlyName, &organization, &name, &email, &alone)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if !alone {
		out.Organization, out.Person = organization, auth.NameOf(name, email)
		if email != "" {
			out.Person += " (" + email + ")"
		}
	}
	return connect.NewResponse(out), nil
}
