package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"strings"

	"connectrpc.com/connect"
)

// ctxKey is the unexported context key for the resolved device id.
type ctxKey struct{}

// ownerKey is the unexported context key for the owner-caller flag.
// The panel attaches this by presenting `Authorization: Admin <token>`;
// device callers (bearer) never see it.
type ownerKey struct{}

// appTokenKey is the unexported context key for app-token callers.
type appTokenKey struct{}

// runKey is the unexported context key for the agent of a run.
type runKey struct{}

// RunCaller is an agent at work on a card. All of it is read from the server's
// own records, and nothing from the request.
type RunCaller struct {
	Run     string
	Message int64
	Agent   string
	Name    string
	Card    int64
	Board   string
	Freedom string
}

// AppToken is the context projection for a live application token.
type AppToken struct {
	ID   string
	Name string
}

// DeviceFromContext returns the device id stamped by Interceptor. The
// caller MUST treat a missing value as an unauthenticated condition.
func DeviceFromContext(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(ctxKey{}).(string)
	return v, ok && v != ""
}

// IsOwner returns true when the caller authenticated via the admin
// header (panel-to-server).
func IsOwner(ctx context.Context) bool {
	v, _ := ctx.Value(ownerKey{}).(bool)
	return v
}

// AppTokenFromContext returns the app token stamped by Interceptor.
func AppTokenFromContext(ctx context.Context) (AppToken, bool) {
	v, ok := ctx.Value(appTokenKey{}).(AppToken)
	return v, ok && v.ID != ""
}

// RunFromContext returns the agent stamped by Interceptor.
func RunFromContext(ctx context.Context) (RunCaller, bool) {
	v, ok := ctx.Value(runKey{}).(RunCaller)
	return v, ok && v.Run != ""
}

func withRun(ctx context.Context, run RunCaller) context.Context {
	return context.WithValue(ctx, runKey{}, run)
}

func withDevice(ctx context.Context, deviceID string) context.Context {
	return context.WithValue(ctx, ctxKey{}, deviceID)
}

func withOwner(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerKey{}, true)
}

func withAppToken(ctx context.Context, token AppToken) context.Context {
	return context.WithValue(ctx, appTokenKey{}, token)
}

// PublicRPCs are the procedure paths that skip bearer enforcement.
// Anything not in this set must present a valid Authorization header.
var PublicRPCs = map[string]struct{}{
	"/prosa.v1.HealthService/Check":      {},
	"/prosa.v1.AuthService/BeginLogin":   {},
	"/prosa.v1.AuthService/ExchangeCode": {},
}

// AppTokenRPCs are the read-only procedures available to app tokens.
var AppTokenRPCs = map[string]struct{}{
	"/prosa.v1.AnalyticsService/GetReport": {},
}

// RunRPCs are the procedures that the agent of a run may call, on the board of
// its card. What it may do with each is up to the handler.
var RunRPCs = map[string]struct{}{
	"/prosa.v1.BoardsService/GetBoard":    {},
	"/prosa.v1.BoardsService/GetCard":     {},
	"/prosa.v1.BoardsService/CreateCard":  {},
	"/prosa.v1.BoardsService/MoveCard":    {},
	"/prosa.v1.BoardsService/CommentCard": {},
}

// Interceptor is a Connect unary interceptor that pulls the bearer
// from the request, resolves it to a device_id, and stamps the
// context. Public RPCs pass through untouched. Admin callers (panel)
// present `Authorization: Admin <PROSA_ADMIN_TOKEN>` and get an
// owner-flagged context with no device id.
func Interceptor(svc *Service) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return connect.UnaryFunc(func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if _, public := PublicRPCs[req.Spec().Procedure]; public {
				return next(ctx, req)
			}
			h := req.Header().Get("Authorization")
			if tok, ok := adminToken(h); ok {
				if !svc.IsAdminToken(tok) {
					return nil, connect.NewError(connect.CodeUnauthenticated,
						errors.New("admin token mismatch"))
				}
				return next(withOwner(ctx), req)
			}
			if tok, ok := appTokenHeader(h); ok {
				if _, allowed := AppTokenRPCs[req.Spec().Procedure]; !allowed {
					return nil, connect.NewError(connect.CodePermissionDenied,
						errors.New("app token cannot access this procedure"))
				}
				app, err := svc.AppTokenFromBearer(ctx, tok)
				if err != nil {
					return nil, connect.NewError(connect.CodeUnauthenticated, err)
				}
				return next(withAppToken(ctx, app), req)
			}
			if tok, ok := schemeToken(h, "run "); ok {
				if _, allowed := RunRPCs[req.Spec().Procedure]; !allowed {
					return nil, connect.NewError(connect.CodePermissionDenied,
						errors.New("an agent cannot do this"))
				}
				run, err := svc.RunFromBearer(ctx, tok)
				if err != nil {
					return nil, connect.NewError(connect.CodeUnauthenticated, err)
				}
				return next(withRun(ctx, run), req)
			}
			bearer, ok := bearerToken(h)
			if !ok {
				return nil, connect.NewError(connect.CodeUnauthenticated,
					errors.New("missing or malformed Authorization header"))
			}
			deviceID, err := svc.DeviceFromBearer(ctx, bearer)
			if err != nil {
				return nil, connect.NewError(connect.CodeUnauthenticated, err)
			}
			return next(withDevice(ctx, deviceID), req)
		})
	}
}

// IsAdminToken is a constant-time comparison helper used by the
// interceptor; exposed so handlers that want to gate explicit admin
// paths (e.g. ApproveLogin) can reuse the same check.
func (s *Service) IsAdminToken(tok string) bool {
	if s.AdminToken == "" {
		// Admin auth was attempted against a server with no admin token
		// configured. Log it so the misconfiguration is diagnosable rather
		// than presenting as a silent Unauthenticated.
		slog.Error("admin auth attempted but PROSA_ADMIN_TOKEN is not configured")
		return false
	}
	if tok == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(s.AdminToken)) == 1
}

// bearerToken extracts the raw token from "Bearer <token>", trimming
// whitespace and matching case-insensitively on the scheme.
func bearerToken(h string) (string, bool) {
	return schemeToken(h, "bearer ")
}

// adminToken extracts the raw token from "Admin <token>" — the
// panel-to-server auth handshake.
func adminToken(h string) (string, bool) {
	return schemeToken(h, "admin ")
}

// appTokenHeader extracts the raw token from "App <token>".
func appTokenHeader(h string) (string, bool) {
	return schemeToken(h, "app ")
}

func schemeToken(h, prefix string) (string, bool) {
	if h == "" {
		return "", false
	}
	if len(h) <= len(prefix) {
		return "", false
	}
	if !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	tok := strings.TrimSpace(h[len(prefix):])
	if tok == "" {
		return "", false
	}
	return tok, true
}
