package panel

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/rpc"
)

func (p *Panel) handleCliAuthorize(w http.ResponseWriter, r *http.Request) {
	requestID := strings.TrimSpace(r.URL.Query().Get("request_id"))
	if requestID == "" {
		p.renderCliAuthorizeError(w, r, "missing request_id")
		return
	}
	if errMsg := r.URL.Query().Get("approve_error"); errMsg != "" {
		p.renderCliAuthorizeError(w, r, errMsg)
		return
	}
	resp, err := p.clients.Auth.GetLoginRequest(r.Context(),
		connect.NewRequest(&prosav1.GetLoginRequestRequest{RequestId: requestID}))
	if err != nil {
		slog.Warn("get login request failed", "request_id", requestID, "err", err)
		p.renderCliAuthorizeError(w, r, "login request not found or expired")
		return
	}
	msg := resp.Msg
	if msg.State != "PENDING" {
		p.renderCliAuthorizeError(w, r, fmt.Sprintf("login request is %s", msg.State))
		return
	}
	expires := "—"
	if msg.ExpiresAt != nil {
		expires = stamp(msg.ExpiresAt.AsTime())
	}
	fp := msg.Fingerprint
	if len(fp) > 16 {
		fp = fp[:8] + "…" + fp[len(fp)-8:]
	}
	v := viewerFrom(r.Context())
	var places []choice
	shared := false
	for _, o := range v.All {
		shared = shared || o.Shared
		places = append(places, choice{Value: o.Id, Label: organizationName(o), Current: o.Id == v.Organization.Id})
	}
	if len(places) < 2 {
		places = nil
	}
	p.render(w, r, "cli_authorize", map[string]any{
		"Places": places, "Organization": v.Organization.Id, "Shared": shared, "Email": v.Email,
		"RequestID":   requestID,
		"Hostname":    msg.Hostname,
		"Fingerprint": fp,
		"ExpiresAt":   expires,
		"CSRF":        p.csrfFromRequest(r),
	})
}

func (p *Panel) handleCliAuthorizeApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	requestID := strings.TrimSpace(r.FormValue("request_id"))
	if requestID == "" {
		http.Redirect(w, r, "/cli/authorize?approve_error=missing+request_id", http.StatusSeeOther)
		return
	}
	ctx, there := inOrganization(r.Context(), r.FormValue("organization"))
	if !there {
		http.Redirect(w, r, "/cli/authorize?request_id="+url.QueryEscape(requestID)+"&approve_error="+queryEscape("You are no longer in that organization, so nothing was approved."), http.StatusSeeOther)
		return
	}
	resp, err := p.clients.Auth.ApproveLogin(ctx,
		connect.NewRequest(&prosav1.ApproveLoginRequest{RequestId: requestID, KeepEarlier: r.FormValue("earlier") == "keep"}))
	if err != nil {
		slog.Warn("approve login failed", "request_id", requestID, "err", err)
		http.Redirect(w, r,
			"/cli/authorize?request_id="+url.QueryEscape(requestID)+"&approve_error="+queryEscape(err.Error()),
			http.StatusSeeOther)
		return
	}
	msg := resp.Msg
	target, err := url.Parse(msg.RedirectUri)
	if err != nil {
		slog.Error("cli login: invalid redirect_uri from server",
			"request_id", requestID, "redirect_uri", msg.RedirectUri, "err", err)
		http.Error(w, "invalid redirect_uri from server", http.StatusInternalServerError)
		return
	}
	// Defense-in-depth: the server already enforces a loopback /callback
	// target, but re-validate here so a future server-side relaxation can't
	// turn the panel into an open redirect.
	if !isLoopbackCallback(target) {
		slog.Error("cli login: server returned non-loopback redirect_uri",
			"request_id", requestID, "redirect_uri", msg.RedirectUri)
		http.Error(w, "invalid redirect_uri from server", http.StatusInternalServerError)
		return
	}
	q := target.Query()
	q.Set("code", msg.Code)
	q.Set("state", msg.ClientState)
	target.RawQuery = q.Encode()
	slog.Info("cli login approved", "request_id", requestID, "redirect_host", target.Host)
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// inOrganization makes calls for the viewer in another organization of theirs, and
// says whether they are in it. No ID is where they are.
func inOrganization(ctx context.Context, id string) (context.Context, bool) {
	v := viewerFrom(ctx)
	if id == "" {
		return ctx, true
	}
	if !slices.ContainsFunc(v.All, func(o *prosav1.Organization) bool { return o.Id == id }) {
		return ctx, false
	}
	return rpc.WithViewer(ctx, rpc.Viewer{Email: v.Email, Organization: id}), true
}

// isLoopbackCallback mirrors the server's validateLoopbackRedirect: an
// http loopback host (127.0.0.1 or localhost) with the /callback path.
func isLoopbackCallback(u *url.URL) bool {
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return false
	}
	return u.Path == "/callback"
}

func (p *Panel) renderCliAuthorizeError(w http.ResponseWriter, r *http.Request, msg string) {
	p.render(w, r, "cli_authorize", map[string]any{
		"Error": msg,
	})
}
