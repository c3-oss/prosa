package panel

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/rpc"
)

// cliErrors say why a device was not let in.
var cliErrors = map[string]string{
	"link":    i18n.Msg("This login link is incomplete."),
	"expired": i18n.Msg("This login request expired or does not exist."),
	"used":    i18n.Msg("This login request was already answered."),
	"left":    i18n.Msg("You are no longer in that organization, so nothing was approved."),
	"failed":  i18n.Msg("The prosa server did not authorize this device."),
}

func (p *Panel) handleCliAuthorize(w http.ResponseWriter, r *http.Request) {
	requestID := strings.TrimSpace(r.URL.Query().Get("request_id"))
	if requestID == "" {
		p.renderCliAuthorizeError(w, r, "link")
		return
	}
	resp, err := p.clients.Auth.GetLoginRequest(r.Context(),
		connect.NewRequest(&prosav1.GetLoginRequestRequest{RequestId: requestID}))
	if err != nil && connect.CodeOf(err) == connect.CodeNotFound {
		p.renderCliAuthorizeError(w, r, "expired")
		return
	}
	if err != nil {
		slog.Warn("get login request failed", "request_id", requestID, "err", err)
		p.unavailable(w, r, err)
		return
	}
	msg := resp.Msg
	if msg.State != "PENDING" {
		code := "used"
		if msg.State == "EXPIRED" {
			code = "expired"
		}
		p.renderCliAuthorizeError(w, r, code)
		return
	}
	expires := "—"
	if msg.ExpiresAt != nil {
		expires = stamp(langOf(r), msg.ExpiresAt.AsTime())
	}
	fp := msg.Fingerprint
	if len(fp) > 16 {
		fp = fp[:8] + "…" + fp[len(fp)-8:]
	}
	l := langOf(r)
	v := viewerFrom(r.Context())
	var places []choice
	shared := false
	for _, o := range v.All {
		shared = shared || o.Shared
		places = append(places, choice{Value: o.Id, Label: v.nameOf(l, o), Current: o.Id == v.Organization.Id})
	}
	if len(places) < 2 {
		places = nil
	}
	problem := ""
	if reason := r.URL.Query().Get("approve_error"); reason != "" {
		problem = l.T(firstNonEmpty(cliErrors[reason], cliErrors["failed"]))
	}
	p.drawDoor(w, r, http.StatusOK, "authorize", l.T("Connect this computer?"), map[string]any{
		"Places": places, "Organization": v.Organization.Id, "Shared": shared, "Email": v.Email, "Person": v.Person.Name, "Name": organizationName(l, v.Organization),
		"Again":       "/cli/authorize?request_id=" + url.QueryEscape(requestID),
		"Problem":     problem,
		"RequestID":   requestID,
		"Hostname":    msg.Hostname,
		"Fingerprint": fp,
		"ExpiresAt":   expires,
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
		http.Redirect(w, r, "/cli/authorize", http.StatusSeeOther)
		return
	}
	ctx, there := inOrganization(r.Context(), r.FormValue("organization"))
	if !there {
		http.Redirect(w, r, "/cli/authorize?request_id="+url.QueryEscape(requestID)+"&approve_error=left", http.StatusSeeOther)
		return
	}
	resp, err := p.clients.Auth.ApproveLogin(ctx,
		connect.NewRequest(&prosav1.ApproveLoginRequest{RequestId: requestID, Earlier: r.FormValue("earlier"), ApprovedBy: p.whoIs(r).Email}))
	if err != nil {
		slog.Warn("approve login failed", "request_id", requestID, "err", err)
		// The page looks the request up again, and so knows the reason.
		http.Redirect(w, r, "/cli/authorize?approve_error=1&request_id="+url.QueryEscape(requestID), http.StatusSeeOther)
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

func (p *Panel) renderCliAuthorizeError(w http.ResponseWriter, r *http.Request, code string) {
	p.drawDoor(w, r, http.StatusOK, "authorize", langOf(r).T("This computer was not connected"), map[string]any{
		"Error": langOf(r).T(cliErrors[code]),
	})
}
