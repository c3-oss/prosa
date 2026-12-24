package panel

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// handleAppearance is what the panel looks like for its owner.
func (p *Panel) handleAppearance(w http.ResponseWriter, r *http.Request) {
	l, email := langOf(r), p.whoIs(r).Email
	prefs, unread := p.preferencesFor(r.Context(), email)
	defaultWindow := defaultWindowFromPrefs(prefs)
	if unread == nil {
		_, unread = p.loadLook(r.Context(), email)
	}
	if unread != nil {
		slog.Warn("preferences.get failed", "email", email, "err", unread)
	}
	p.drawSettings(w, r, "appearance", "appearance", map[string]any{
		"Themes":        Themes,
		"Shapes":        Shapes,
		"DefaultWindow": defaultWindow,
		"Windows":       windowChoices(l, defaultWindow),
		"Language":      p.savedLanguage(r),
		"Languages":     p.offeredLanguages(r),
		"Browser":       i18n.Match(r.Header.Get("Accept-Language")),
		"Unread":        unread != nil, // the defaults would look like choices
	})
}

func (p *Panel) handleAccount(w http.ResponseWriter, r *http.Request) {
	p.drawSettings(w, r, "account", "account", map[string]any{"GitHub": p.cfg.OAuthGHClientID != ""})
}

func windowChoices(l *i18n.Locale, current string) []choice {
	out := make([]choice, 0, len(windowOptions))
	for _, value := range windowOptions {
		out = append(out, choice{Value: value, Label: windowShort(l, value), Title: windowTitle(l, value), Current: value == current})
	}
	return out
}

// handleSetTheme and handleSetShape persist one part of the owner's look. The
// pickers post here on every change; a no-JS submit falls back to a redirect.
func (p *Panel) handleSetTheme(w http.ResponseWriter, r *http.Request) {
	p.setLook(w, r, themePrefKey, validTheme, func(o *look, v string) { o.Theme = v })
}

func (p *Panel) handleSetShape(w http.ResponseWriter, r *http.Request) {
	p.setLook(w, r, shapePrefKey, validShape, func(o *look, v string) { o.Shape = v })
}

// handleKeep saves how a page is shown, from the control that changed it.
func (p *Panel) handleKeep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	key, value := r.FormValue("name"), r.FormValue("value")
	if valid := keptChoices[key]; valid == nil || !valid(value) {
		http.Error(w, "unknown choice", http.StatusBadRequest)
		return
	}
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	p.lookSave.Lock()
	defer p.lookSave.Unlock()
	if err := p.setPreferenceValue(r.Context(), s.Email, key, value); err != nil {
		slog.Error("preferences.set failed", "email", s.Email, "key", key, "err", err)
		p.unavailable(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *Panel) setLook(w http.ResponseWriter, r *http.Request, key string, valid func(string) bool, set func(*look, string)) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	value := strings.TrimSpace(r.FormValue(key))
	if !valid(value) {
		http.Error(w, "unknown "+key, http.StatusBadRequest)
		return
	}
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	p.lookSave.Lock()
	defer p.lookSave.Unlock()
	saved, unread := p.loadLook(r.Context(), s.Email)
	if err := p.setPreferenceValue(r.Context(), s.Email, key, value); err != nil {
		slog.Error("preferences.set failed", "email", s.Email, "err", err)
		p.unavailable(w, r, err)
		return
	}
	if unread != nil {
		p.forgetLook(s.Email)
	} else {
		set(&saved, value)
		p.cacheLook(s.Email, saved)
	}
	if r.Header.Get("HX-Request") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/settings/appearance", http.StatusSeeOther)
}

func (p *Panel) handleSetDefaultWindow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	window := strings.TrimSpace(r.FormValue("window"))
	if !validWindow(window) {
		http.Error(w, "unknown window", http.StatusBadRequest)
		return
	}
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	var err error
	if window == defaultWindowValue {
		err = p.deletePreferenceValue(r.Context(), s.Email, windowDefaultKey)
	} else {
		err = p.setPreferenceValue(r.Context(), s.Email, windowDefaultKey, window)
	}
	if err != nil {
		slog.Error("preferences.window failed", "email", s.Email, "err", err)
		p.unavailable(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/settings/appearance", http.StatusSeeOther)
}

// handleAppTokens lists the tokens, those in use first.
func (p *Panel) handleAppTokens(w http.ResponseWriter, r *http.Request) {
	notice := ""
	if r.URL.Query().Get("notice") == "revoked" {
		notice = langOf(r).T("Token revoked.")
	}
	p.showAppTokens(w, r, notice, trouble{})
}

func (p *Panel) showAppTokens(w http.ResponseWriter, r *http.Request, notice string, wrong trouble) {
	l, unread := langOf(r), ""
	tokens, err := p.appTokens(r.Context(), l)
	if err != nil {
		slog.Error("app_tokens.list failed", "err", err)
		unread = err.Error()
	}
	p.drawSettings(w, r, "app-tokens", "app_tokens", map[string]any{
		"Tokens": tokens, "Unread": unread, "Notice": notice, "Wrong": wrong,
		"Blank": blank{
			Title: l.T("No app tokens yet"), Text: l.T("Let another program read your analytics. A token cannot change anything."),
			Action: l.T("New token"), URL: "/settings/app-tokens/new", Dialog: true,
		},
	})
}

// handleNewAppToken shows the form, and then the token, which nobody can read again.
func (p *Panel) handleNewAppToken(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	name := formField{Name: "name", Label: l.T("Name"), Hint: l.T("For example, the program that will use it."), Value: r.PostFormValue("name"), First: true}
	show := func(secret string, wrong trouble) {
		p.drawSettings(w, r, "app-tokens", "app_token_new", map[string]any{"Title": l.T("New token"), "Name": name, "Secret": secret, "Wrong": wrong})
	}
	if r.Method != http.MethodPost {
		show("", trouble{})
		return
	}
	if strings.TrimSpace(name.Value) == "" {
		name.Problem = l.T("Give the token a name.")
		p.status(w, r, http.StatusUnprocessableEntity)
		show("", trouble{})
		return
	}
	resp, err := p.clients.AppTokens.Create(r.Context(),
		connect.NewRequest(&prosav1.AppTokensServiceCreateRequest{Name: strings.TrimSpace(name.Value)}))
	if err != nil {
		slog.Error("app_tokens.create failed", "err", err)
		show("", trouble{Text: l.T("The token was not created. Try again."), Reason: err.Error()})
		return
	}
	show(resp.Msg.Secret, trouble{})
}

func (p *Panel) handleRevokeAppToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/settings/app-tokens", http.StatusSeeOther)
		return
	}
	id := strings.TrimSpace(r.FormValue("id"))
	if id == "" {
		http.Error(w, "missing token id", http.StatusBadRequest)
		return
	}
	if _, err := p.clients.AppTokens.Revoke(r.Context(),
		connect.NewRequest(&prosav1.AppTokensServiceRevokeRequest{Id: id})); err != nil {
		slog.Error("app_tokens.revoke failed", "err", err)
		p.showAppTokens(w, r, "", trouble{Text: langOf(r).T("The token was not revoked. Try again."), Reason: err.Error()})
		return
	}
	http.Redirect(w, r, "/settings/app-tokens?notice=revoked", http.StatusSeeOther)
}

func (p *Panel) handleResetPreferences(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	p.lookSave.Lock()
	defer p.lookSave.Unlock()
	for _, key := range []string{
		themePrefKey,
		shapePrefKey,
		languagePrefKey,
		homeViewKey,
		calendarViewKey,
		homeTotalsKey,
		homeYearKey,
		windowDefaultKey,
		windowPageKey(windowPageHome),
		windowPageKey(windowPageInsights),
		windowPageKey(windowPageSessions),
		windowPageKey(windowPageProjects),
		windowPageKey(windowPageProfiles),
		windowPageKey(windowPagePlace),
		windowPageKey(windowPageDevices),
	} {
		if err := p.deletePreferenceValue(r.Context(), s.Email, key); err != nil {
			slog.Error("preferences.reset failed", "email", s.Email, "key", key, "err", err)
			p.forgetLook(s.Email)
			p.unavailable(w, r, err)
			return
		}
	}
	p.cacheLook(s.Email, defaultLook)
	p.rememberLanguage(w, "")
	http.Redirect(w, r, "/settings/appearance", http.StatusSeeOther)
}

type appTokenView struct {
	ID                string
	Row               thing
	Created, LastUsed string
	CreatedAt, UsedAt string // to the minute
	Active            bool
}

func (p *Panel) appTokens(ctx context.Context, l *i18n.Locale) ([]appTokenView, error) {
	resp, err := p.clients.AppTokens.List(ctx, connect.NewRequest(&prosav1.AppTokensServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	var active, revoked []appTokenView
	for _, tok := range resp.Msg.Tokens {
		view := appTokenView{ID: tok.Id, Row: thing{Face: avatar("icon", "key"), Name: tok.Name}, CreatedAt: tokenTime(l, tok.CreatedAt), LastUsed: l.T("never // used"), Active: tok.RevokedAt == nil}
		if tok.CreatedAt != nil {
			view.Created = l.Format(tok.CreatedAt.AsTime().In(time.Local), l.Dates.DayYear)
		}
		if tok.LastUsedAt != nil {
			view.LastUsed, view.UsedAt = relativeTime(l, tok.LastUsedAt.AsTime()), tokenTime(l, tok.LastUsedAt)
		}
		if view.Active {
			active = append(active, view)
		} else {
			view.Row.Tag, view.Row.Off = l.T("Revoked // a token or a device"), true
			revoked = append(revoked, view)
		}
	}
	return append(active, revoked...), nil
}

func tokenTime(l *i18n.Locale, ts *timestamppb.Timestamp) string {
	if ts == nil {
		return ""
	}
	t := ts.AsTime()
	if t.IsZero() {
		return ""
	}
	return stamp(l, t)
}
