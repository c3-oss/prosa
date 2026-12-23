package panel

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/oauth"
)

// handleLogin renders the login page. Read-only; the only POST surface
// is the GitHub redirect (a link) plus the optional dev-login button.
func (p *Panel) handleLogin(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.cookie.FromRequest(r); ok {
		http.Redirect(w, r, consumeNextOrDefault(r, "/"), http.StatusFound)
		return
	}
	if next := safeNextPath(r.URL.Query().Get("next")); next != "" {
		setNextCookie(w, p.cfg.CookieSecure, next)
	}
	if tag := r.URL.Query().Get("lang"); tag != "" {
		p.chooseAtLogin(w, tag)
		if code := r.URL.Query().Get("error"); loginErrors[code] != "" {
			redirectLoginError(w, r, code)
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	p.loginPage(w, r, http.StatusOK, r.URL.Query().Get("error"), "")
}

// loginErrors say what went wrong with a sign-in, by the code in the address.
var loginErrors = map[string]string{
	"expired": i18n.Msg("This sign-in expired. Try again."),
	"denied":  i18n.Msg("You cancelled the sign-in on GitHub."),
	"github":  i18n.Msg("GitHub did not finish the sign-in. Try again."),
	"email":   i18n.Msg("GitHub did not share a verified email address. Check that yours is verified there and try again."),
	"owner":   i18n.Msg("{email} does not own this panel. Sign in with another account."),
}

func (p *Panel) loginPage(w http.ResponseWriter, r *http.Request, status int, problem, email string) {
	l := p.browserLanguage(r)
	r = withLanguage(r, l)
	message := ""
	switch {
	case problem == "owner" && email == "": // the address does not carry it
		message = l.T("This account does not own this panel. Sign in with another account.")
	case problem != "":
		message = l.T(firstNonEmpty(loginErrors[problem], loginErrors["github"]), "email", email)
	}
	w.Header().Add("Vary", "Accept-Language, Cookie")
	w.Header().Set("Cache-Control", "no-store")
	data := map[string]any{
		"Languages":       i18n.All,
		"DevLoginEnabled": p.cfg.DevLoginEmail != "",
		"DevLoginEmail":   p.cfg.DevLoginEmail,
		"Error":           message,
		"Problem":         problem,
	}
	if p.cfg.DevLoginEmail != "" {
		csrf, err := setLoginCSRFCookie(w, p.cfg.CookieSecure)
		if err != nil {
			slog.Error("login csrf mint failed", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		data["CSRF"] = csrf
	}
	if p.cfg.OAuthGHClientID != "" {
		state, err := newState()
		if err != nil {
			slog.Error("login state mint failed", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     "prosa_oauth_state",
			Value:    state,
			Path:     "/",
			MaxAge:   600,
			HttpOnly: true,
			Secure:   p.cfg.CookieSecure,
			SameSite: http.SameSiteLaxMode,
		})
		data["GitHubURL"] = oauth.GitHubAuthURL(
			p.cfg.OAuthGHClientID,
			p.cfg.PublicBaseURL+"/oauth/github/callback",
			state,
		)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", l.Tag)
	w.WriteHeader(status)
	p.render(w, r, "login", data)
}

// handleGitHubCallback exchanges the code and lights up the session
// when the verified email is in the whitelist.
func (p *Panel) handleGitHubCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		code := "github"
		if e == "access_denied" {
			code = "denied"
		}
		redirectLoginError(w, r, code)
		return
	}
	code := q.Get("code")
	state := q.Get("state")
	if code == "" || state == "" {
		redirectLoginError(w, r, "expired")
		return
	}
	cookie, err := r.Cookie("prosa_oauth_state")
	if err != nil || cookie.Value != state {
		redirectLoginError(w, r, "expired")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "prosa_oauth_state", Value: "", Path: "/", MaxAge: -1,
	})

	tok, err := oauth.GitHubExchange(r.Context(), oauth.ExchangeArgs{
		ClientID:     p.cfg.OAuthGHClientID,
		ClientSecret: p.cfg.OAuthGHSecret,
		RedirectURI:  p.cfg.PublicBaseURL + "/oauth/github/callback",
		Code:         code,
	})
	if err != nil {
		slog.Error("oauth exchange failed", "err", err)
		redirectLoginError(w, r, "github")
		return
	}
	email, err := oauth.GitHubPrimaryEmail(r.Context(), tok)
	if err != nil {
		slog.Error("oauth email fetch failed", "err", err)
		reason := "github"
		if errors.Is(err, oauth.ErrNoVerifiedEmail) {
			reason = "email"
		}
		redirectLoginError(w, r, reason)
		return
	}
	if !p.cfg.IsOwnerEmail(email) {
		slog.Warn("login denied — email not in whitelist", "email", email)
		p.loginPage(w, r, http.StatusForbidden, "owner", email)
		return
	}
	if err := p.cookie.Issue(w, email); err != nil {
		slog.Error("cookie issue failed", "err", err)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
		return
	}
	slog.Info("login ok", "email", email, "source", "github")
	p.keepLoginLanguage(w, r, email)
	redirectAfterLogin(w, r)
}

// handleDevLogin sets the cookie without going through GitHub. The
// route only exists when PROSA_PANEL_DEV_LOGIN is non-empty.
func (p *Panel) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if p.cfg.DevLoginEmail == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := p.cookie.Issue(w, p.cfg.DevLoginEmail); err != nil {
		slog.Error("dev-login cookie issue failed", "err", err)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
		return
	}
	clearLoginCSRFCookie(w, p.cfg.CookieSecure)
	slog.Warn("dev-login used — bypassing OAuth", "email", p.cfg.DevLoginEmail,
		"remote", r.RemoteAddr)
	p.keepLoginLanguage(w, r, p.cfg.DevLoginEmail)
	redirectAfterLogin(w, r)
}

// handleLogout drops the cookie and what the browser kept, and bounces back to
// /login.
func (p *Panel) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p.cookie.Clear(w)
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	http.Redirect(w, r, "/login", http.StatusFound)
}

func redirectLoginError(w http.ResponseWriter, r *http.Request, code string) {
	url := &url.URL{Path: "/login", RawQuery: "error=" + queryEscape(code)}
	http.Redirect(w, r, url.String(), http.StatusFound)
}

func queryEscape(s string) string {
	return url.QueryEscape(s)
}

func newState() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("entropy unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

const nextCookieName = "prosa_panel_next"

func setNextCookie(w http.ResponseWriter, secure bool, next string) {
	http.SetCookie(w, &http.Cookie{
		Name:     nextCookieName,
		Value:    next,
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func redirectAfterLogin(w http.ResponseWriter, r *http.Request) {
	dest := consumeNextOrDefault(r, "/")
	clearNextCookie(w)
	http.Redirect(w, r, dest, http.StatusFound)
}

func clearNextCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: nextCookieName, Value: "", Path: "/", MaxAge: -1,
	})
}

func consumeNextOrDefault(r *http.Request, fallback string) string {
	c, err := r.Cookie(nextCookieName)
	if err != nil || c.Value == "" {
		return fallback
	}
	next := safeNextPath(c.Value)
	if next == "" {
		return fallback
	}
	return next
}

// safeNextPath rejects open redirects; only same-origin relative paths.
func safeNextPath(raw string) string {
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return ""
	}
	return raw
}
