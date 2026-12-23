package panel

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/oauth"
	"github.com/c3-oss/prosa/internal/panel/session"
)

// handleLogin renders the login page. Read-only; the only POST surface
// is the GitHub redirect (a link) plus the optional dev login, which also lets
// someone who is in become someone else.
func (p *Panel) handleLogin(w http.ResponseWriter, r *http.Request) {
	_, in := p.cookie.FromRequest(r)
	if in && (p.cfg.DevLoginEmail == "" || !r.URL.Query().Has("switch") && !r.URL.Query().Has("error")) {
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
		to := "/login"
		if in {
			to += "?switch=1"
		}
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	p.loginPage(w, r, http.StatusOK, r.URL.Query().Get("error"))
}

// loginErrors say what went wrong with a sign-in, by the code in the address.
var loginErrors = map[string]string{
	"expired": i18n.Msg("This sign-in expired. Try again."),
	"denied":  i18n.Msg("You cancelled the sign-in on GitHub."),
	"github":  i18n.Msg("GitHub did not finish the sign-in. Try again."),
	"email":   i18n.Msg("GitHub did not share a verified email address. Check that yours is verified there and try again."),
	"server":  i18n.Msg("The prosa server did not answer. Try again."),
	"gone":    i18n.Msg("This person has no access any more."),
}

func (p *Panel) loginPage(w http.ResponseWriter, r *http.Request, status int, problem string) {
	l := p.browserLanguage(r)
	r = withLanguage(r, l)
	message := ""
	if problem != "" {
		message = l.T(firstNonEmpty(loginErrors[problem], loginErrors["github"]))
	}
	s, in := p.cookie.FromRequest(r)
	w.Header().Add("Vary", "Accept-Language, Cookie")
	w.Header().Set("Cache-Control", "no-store")
	data := map[string]any{
		"Languages":       i18n.All,
		"DevLoginEnabled": p.cfg.DevLoginEmail != "",
		"DevLoginEmail":   p.cfg.DevLoginEmail,
		"Error":           message,
		"Problem":         problem,
		"Switch":          in,
	}
	if p.cfg.DevLoginEmail != "" {
		csrf := s.CSRF
		if !in {
			var err error
			if csrf, err = setLoginCSRFCookie(w, p.cfg.CookieSecure); err != nil {
				slog.Error("login csrf mint failed", "err", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
		}
		data["CSRF"], data["Accounts"] = csrf, p.devAccounts(r.Context(), l, s)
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

// handleGitHubCallback exchanges the code and lights up the session of the
// person behind the verified addresses.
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
	emails, err := oauth.GitHubEmails(r.Context(), tok)
	if err != nil {
		slog.Error("oauth email fetch failed", "err", err)
		reason := "github"
		if errors.Is(err, oauth.ErrNoVerifiedEmail) {
			reason = "email"
		}
		redirectLoginError(w, r, reason)
		return
	}
	name, err := oauth.GitHubName(r.Context(), tok)
	if err != nil {
		slog.Warn("oauth name fetch failed", "err", err)
	}
	email, err := p.signIn(r.Context(), emails, name)
	if errors.Is(err, errNoAccess) {
		slog.Warn("login denied", "email", emails[0])
		p.noAccess(w, r, emails[0])
		return
	}
	if err != nil {
		slog.Error("sign-in failed", "err", err)
		redirectLoginError(w, r, "server")
		return
	}
	if err := p.cookie.Issue(w, email, ""); err != nil {
		slog.Error("cookie issue failed", "err", err)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
		return
	}
	slog.Info("login ok", "email", email, "source", "github")
	p.keepLoginLanguage(w, r, email)
	redirectAfterLogin(w, r)
}

// accountGroup is an organization on the development login.
type accountGroup struct {
	Name   string
	People []accountChoice
}

type accountChoice struct {
	Email, Organization, Name, Note string
	Current                         bool
	rank                            int // who can change more comes first
}

// devAccounts lists everyone to become, by organization. With one person there is
// nothing to choose.
func (p *Panel) devAccounts(ctx context.Context, l *i18n.Locale, now session.Session) []accountGroup {
	resp, err := p.clients.Organizations.ListAccounts(ctx, connect.NewRequest(&prosav1.OrganizationsServiceListAccountsRequest{}))
	if err != nil || len(resp.Msg.Accounts) < 2 {
		return nil
	}
	var out []accountGroup
	at := map[string]int{}
	for _, a := range resp.Msg.Accounts {
		for _, place := range a.Places {
			id := place.OrganizationId
			title := cmp.Or(place.Organization, a.Name)
			i, known := at[id]
			if !known {
				i = len(out)
				at[id] = i
				out = append(out, accountGroup{Name: title})
			}
			kind := place.Role
			switch {
			case place.Invited:
				kind, id = "invited", "" // they are not in it yet
			case place.People < 2:
				kind = "alone"
			}
			note := map[string]string{
				roleOwner: roleTitle(l, roleOwner), roleAdmin: roleTitle(l, roleAdmin), roleMember: roleTitle(l, roleMember),
				"invited": l.T("invited // a person who has yet to answer"), "alone": l.T("alone // a person without an organization"),
			}[kind]
			if len(place.Teams) > 0 {
				note += ", " + l.List(place.Teams)
			}
			out[i].People = append(out[i].People, accountChoice{
				Email: a.Email, Organization: id, Name: a.Name, Note: strings.ToLower(note[:1]) + note[1:],
				rank:    slices.Index([]string{roleOwner, roleAdmin, roleMember, "alone", "invited"}, kind),
				Current: a.Email == now.Email && id == now.Organization,
			})
		}
	}
	// The biggest first, and each from the most to the least they may change.
	for _, g := range out {
		slices.SortStableFunc(g.People, func(a, b accountChoice) int { return a.rank - b.rank })
	}
	slices.SortStableFunc(out, func(a, b accountGroup) int { return len(b.People) - len(a.People) })
	return out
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
	email, organization, _ := strings.Cut(r.FormValue("as"), " ")
	email, err := p.signIn(r.Context(), []string{cmp.Or(email, p.cfg.DevLoginEmail)}, "")
	if errors.Is(err, errNoAccess) {
		redirectLoginError(w, r, "gone")
		return
	}
	if err != nil {
		slog.Error("dev-login failed", "err", err)
		redirectLoginError(w, r, "server")
		return
	}
	if err := p.cookie.Issue(w, email, organization); err != nil {
		slog.Error("dev-login cookie issue failed", "err", err)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
		return
	}
	clearLoginCSRFCookie(w, p.cfg.CookieSecure)
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	slog.Warn("dev-login used — bypassing OAuth", "email", email,
		"remote", r.RemoteAddr)
	p.keepLoginLanguage(w, r, email)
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
	http.Redirect(w, r, withQuery("/login", nil, "next", safeNextPath(r.FormValue("next"))), http.StatusFound)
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
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `/\`) {
		return ""
	}
	return raw
}
