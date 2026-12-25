package panel

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/oauth"
	"github.com/c3-oss/prosa/internal/panel/session"
)

// handleLogin is the front door. With the development login, ?switch lists the people
// to become, also for someone who is in.
func (p *Panel) handleLogin(w http.ResponseWriter, r *http.Request) {
	_, in := p.cookie.FromRequest(r)
	q := r.URL.Query()
	choosing := p.cfg.DevLoginEmail != "" && q.Has("switch")
	if in && !choosing && (p.cfg.DevLoginEmail == "" || !q.Has("error")) {
		http.Redirect(w, r, cmp.Or(safeNextPath(q.Get("next")), consumeNextOrDefault(r, "/")), http.StatusFound)
		return
	}
	if next := safeNextPath(q.Get("next")); next != "" {
		setNextCookie(w, p.cfg.CookieSecure, next)
	}
	if tag := q.Get("lang"); tag != "" {
		p.chooseAtLogin(w, tag)
		if code := q.Get("error"); loginErrors[code] != "" {
			redirectLoginError(w, r, code)
			return
		}
		to := "/login"
		if choosing {
			to += "?switch=1"
		}
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	if choosing {
		p.drawChooser(w, r, http.StatusOK, newcomer{})
		return
	}
	p.loginPage(w, r, http.StatusOK, q.Get("error"))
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
	invitation := p.lookAt(r, nextOf(r))
	data := map[string]any{
		"Languages": i18n.All, "Me": person{}, "Agents": knownAgents, "Error": message, "Problem": problem,
		"Open": p.cfg.SignUpOpen, "Invitation": invitation,
	}
	if p.cfg.DevLoginEmail != "" {
		data["Continue"], data["Choose"] = chooserPath, p.cfg.OAuthGHClientID != ""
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
		data["Continue"] = oauth.GitHubAuthURL(
			p.cfg.OAuthGHClientID,
			p.cfg.PublicBaseURL+"/oauth/github/callback",
			state,
			p.cfg.SignUpOpen || invitation != nil,
		)
	}
	p.drawDoor(w, r, status, "login", l.T("Sign in"), data)
}

// chooserPath lists the people of the development login.
const chooserPath = "/login?switch=1"

// newcomer is somebody new on the development login, as they were typed.
type newcomer struct{ Name, Email, NameProblem, EmailProblem string }

// drawChooser asks who to be, where the development login stands in for GitHub.
func (p *Panel) drawChooser(w http.ResponseWriter, r *http.Request, status int, typed newcomer) {
	l := p.browserLanguage(r)
	r = withLanguage(r, l)
	s, in := p.cookie.FromRequest(r)
	csrf := s.CSRF
	if !in {
		var err error
		if csrf, err = setLoginCSRFCookie(w, p.cfg.CookieSecure); err != nil {
			slog.Error("login csrf mint failed", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}
	p.drawDoor(w, r, status, "choose", l.T("Sign in"), map[string]any{
		"Languages": i18n.All, "Switch": true, "Me": person{}, "CSRF": csrf, "Accounts": p.devAccounts(r.Context(), l, s),
		"Name":  formField{Name: "name", Label: l.T("Name"), Value: typed.Name, Problem: typed.NameProblem},
		"Email": formField{Name: "email", Label: l.T("Email"), Kind: "email", Value: typed.Email, Problem: typed.EmailProblem},
	})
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

// devAccounts lists everyone to become, by organization, and those in none last. The
// address of PROSA_PANEL_DEV_LOGIN is there before anyone has signed in.
func (p *Panel) devAccounts(ctx context.Context, l *i18n.Locale, now session.Session) []accountGroup {
	resp, err := p.clients.Organizations.ListAccounts(ctx, connect.NewRequest(&prosav1.OrganizationsServiceListAccountsRequest{}))
	if err != nil {
		slog.Warn("accounts not listed", "err", err)
		resp = connect.NewResponse(&prosav1.OrganizationsServiceListAccountsResponse{})
	}
	var out []accountGroup
	at := map[string]int{}
	add := func(id, title string, one accountChoice) {
		i, known := at[id]
		if !known {
			i = len(out)
			at[id] = i
			out = append(out, accountGroup{Name: title})
		}
		out[i].People = append(out[i].People, one)
	}
	first := accountChoice{Email: p.cfg.DevLoginEmail, Name: p.cfg.DevLoginEmail, Current: p.cfg.DevLoginEmail == now.Email}
	for _, a := range resp.Msg.Accounts {
		if a.Email == p.cfg.DevLoginEmail {
			first.Email = ""
		}
		for _, place := range a.Places {
			id, name := place.OrganizationId, cmp.Or(a.Name, a.Email)
			one := accountChoice{Email: a.Email, Organization: id, Name: name, Current: a.Email == now.Email && id == now.Organization}
			switch {
			case id == "": // nobody has invited them, or they have left
				one.rank = 4
			case place.Invited: // they are not in it yet
				one.Organization, one.Note, one.rank = "", l.T("Invited // a person who has yet to answer"), 3
			default:
				one.rank = slices.Index([]string{roleOwner, roleAdmin, roleMember}, place.Role)
				one.Note = strings.Join(append([]string{roleTitle(l, place.Role)}, place.Teams...), ", ")
			}
			title := cmp.Or(place.Organization, l.T("The organization of {name}", "name", name))
			if id == "" {
				title = l.T("In no organization")
			}
			add(id, title, one)
		}
	}
	// The biggest first, and each from the most to the least they may change.
	for _, g := range out {
		slices.SortStableFunc(g.People, func(a, b accountChoice) int { return a.rank - b.rank })
	}
	slices.SortStableFunc(out, func(a, b accountGroup) int {
		return cmp.Or(btoi(a.People[0].rank == 4)-btoi(b.People[0].rank == 4), len(b.People)-len(a.People))
	})
	if first.Email != "" {
		out = append(out, accountGroup{People: []accountChoice{first}})
	}
	return out
}

// handleDevLogin sets the cookie without going through GitHub, for one of the people
// here or for somebody new. The route only exists when PROSA_PANEL_DEV_LOGIN is
// non-empty.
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
	made := newcomer{Name: strings.TrimSpace(r.FormValue("name")), Email: strings.ToLower(strings.TrimSpace(r.FormValue("email")))}
	isNew := email == "" && (r.Form.Has("name") || r.Form.Has("email"))
	if isNew {
		l := p.browserLanguage(r)
		if made.Name == "" {
			made.NameProblem = l.T("Type a name.")
		}
		if at, err := mail.ParseAddress(made.Email); err != nil || at.Address != made.Email {
			made.EmailProblem = l.T("Type an email address, like ana@example.com.")
		}
		if made.NameProblem+made.EmailProblem != "" {
			p.drawChooser(w, r, http.StatusUnprocessableEntity, made)
			return
		}
		email = made.Email
	}
	email, err := p.signIn(r.Context(), []string{cmp.Or(email, p.cfg.DevLoginEmail)}, made.Name)
	if errors.Is(err, errNoAccess) {
		if isNew {
			made.EmailProblem = p.browserLanguage(r).T("Nobody invited this address, and this server is by invitation.")
			p.drawChooser(w, r, http.StatusUnprocessableEntity, made)
			return
		}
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

// nextOf is where someone was going when they had to sign in.
func nextOf(r *http.Request) string {
	return cmp.Or(safeNextPath(r.URL.Query().Get("next")), consumeNextOrDefault(r, ""))
}

// safeNextPath rejects open redirects; only same-origin relative paths. A browser
// drops a tab or a line break and reads a backslash as a slash, and a redirect is
// cleaned of dots, so any of them could leave two slashes at the start.
func safeNextPath(raw string) string {
	if strings.ContainsFunc(raw, unicode.IsControl) || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.Contains(raw, `\`) {
		return ""
	}
	return raw
}
