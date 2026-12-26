package panel

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// cliErrors say why a device was not let in.
var cliErrors = map[string]string{
	"link":    i18n.Msg("This login link is incomplete."),
	"expired": i18n.Msg("This login request expired or does not exist."),
	"used":    i18n.Msg("This login request was already answered."),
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
	problem := ""
	if r.URL.Query().Get("approve_error") != "" {
		problem = langOf(r).T(cliErrors["failed"])
	}
	p.render(w, r, "cli_authorize", map[string]any{
		"Problem":     problem,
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
		http.Redirect(w, r, "/cli/authorize", http.StatusSeeOther)
		return
	}
	resp, err := p.clients.Auth.ApproveLogin(r.Context(),
		connect.NewRequest(&prosav1.ApproveLoginRequest{RequestId: requestID, ApprovedBy: p.whoIs(r).Email}))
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
	p.render(w, r, "cli_authorize", map[string]any{
		"Error": langOf(r).T(cliErrors[code]),
	})
}
