package panel

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// handleSettings renders the owner settings page. The cookie is already
// validated by requireSession, so FromRequest should always succeed here.
func (p *Panel) handleSettings(w http.ResponseWriter, r *http.Request) {
	p.render(w, r, "settings", p.settingsData(r, "", trouble{}))
}

func (p *Panel) settingsData(r *http.Request, newAppTokenSecret string, appTokenTrouble trouble) map[string]any {
	l, email := langOf(r), ""
	if s, ok := p.cookie.FromRequest(r); ok {
		email = s.Email
	}
	prefs, unread := p.preferencesFor(r.Context(), email)
	defaultWindow := defaultWindowFromPrefs(prefs)
	if unread == nil {
		_, unread = p.loadLook(r.Context(), email)
	}
	if unread != nil {
		slog.Warn("preferences.get failed", "email", email, "err", unread)
	}
	appTokens, err := p.appTokens(r.Context(), l)
	noTokens := "" // why there is no list
	if err != nil {
		slog.Error("app_tokens.list failed", "err", err)
		noTokens = err.Error()
	}
	return map[string]any{
		"Title":           l.T("Settings"),
		"Nav":             "settings",
		"Email":           email,
		"CSRF":            p.csrfFromRequest(r),
		"Themes":          Themes,
		"Shapes":          Shapes,
		"DefaultWindow":   defaultWindow,
		"Windows":         windowChoices(l, defaultWindow),
		"AppTokens":       appTokens,
		"NewAppToken":     newAppTokenSecret,
		"AppTokenTrouble": appTokenTrouble,
		"NoTokens":        noTokens,
		"Language":        p.savedLanguage(r),
		"Languages":       p.offeredLanguages(r),
		"Browser":         i18n.Match(r.Header.Get("Accept-Language")),
		"Unread":          unread != nil, // the defaults would look like choices
		"Organization":    organizationSetting(l, viewerFrom(r.Context())),
		"Notice":          doneText(l, r.URL.Query()),
	}
}

// organizationView is what Settings says of the organization the viewer is in.
type organizationView struct {
	Name, Role                  string
	Shared, CanStart, CanDelete bool
	Named                       bool
	Typed                       string // the name to type, without whose it is
}

// organizationSetting is nil on a server without organizations, and for someone
// alone who could not invite anyone.
func organizationSetting(l *i18n.Locale, v *viewer) *organizationView {
	if v.Organization.Id == "" {
		return nil
	}
	owner := v.Person.Role == roleOwner
	return &organizationView{
		Name: v.nameOf(l, v.Organization), Role: v.Person.Role, Shared: !v.alone(),
		CanStart:  !v.alone() && owner,
		CanDelete: owner && len(v.All) > 1 && v.Organization.People < 2, // the last one here
		Named:     v.Organization.Name != "",
		Typed:     v.Organization.Name,
	}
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
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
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
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (p *Panel) handleCreateAppToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		p.render(w, r, "settings", p.settingsData(r, "", trouble{Text: langOf(r).T("Give the token a name.")}))
		return
	}
	resp, err := p.clients.AppTokens.Create(r.Context(),
		connect.NewRequest(&prosav1.AppTokensServiceCreateRequest{Name: name}))
	if err != nil {
		slog.Error("app_tokens.create failed", "err", err)
		p.render(w, r, "settings", p.settingsData(r, "", trouble{Text: langOf(r).T("The token was not created. Try again."), Reason: err.Error()}))
		return
	}
	p.render(w, r, "settings", p.settingsData(r, resp.Msg.Secret, trouble{}))
}

func (p *Panel) handleRevokeAppToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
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
		p.render(w, r, "settings", p.settingsData(r, "", trouble{Text: langOf(r).T("The token was not revoked. Try again."), Reason: err.Error()}))
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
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
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

type appTokenView struct {
	ID       string
	Name     string
	Created  string
	LastUsed string
	Active   bool
}

func (p *Panel) appTokens(ctx context.Context, l *i18n.Locale) ([]appTokenView, error) {
	resp, err := p.clients.AppTokens.List(ctx, connect.NewRequest(&prosav1.AppTokensServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	out := make([]appTokenView, 0, len(resp.Msg.Tokens))
	for _, tok := range resp.Msg.Tokens {
		view := appTokenView{
			ID:      tok.Id,
			Name:    tok.Name,
			Created: tokenTime(l, tok.CreatedAt),
			Active:  true,
		}
		if tok.LastUsedAt != nil {
			view.LastUsed = relativeTime(l, tok.LastUsedAt.AsTime())
		}
		if tok.RevokedAt != nil {
			view.Active = false
		}
		out = append(out, view)
	}
	return out, nil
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
