package panel

import (
	"context"
	"encoding/json"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/assets"
)

const (
	languagePrefKey = "language"
	followBrowser   = "auto" // in the form; nothing is saved

	// languageCookie remembers the choice for the pages before the login.
	// newChoice marks one made there, which the login saves.
	languageCookie = "prosa_panel_lang"
	newChoice      = "+"

	// languageHeader has the language of the page that asks for a part of itself.
	languageHeader = "X-Prosa-Language"
)

type languageKey struct{}

func withLanguage(r *http.Request, l *i18n.Locale) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), languageKey{}, l))
}

// langOf is the language that r is answered in.
func langOf(r *http.Request) *i18n.Locale {
	if l, ok := r.Context().Value(languageKey{}).(*i18n.Locale); ok {
		return l
	}
	return i18n.English
}

// findLanguage knows the pseudo-language only next to the dev login.
func (p *Panel) findLanguage(tag string) *i18n.Locale {
	l := i18n.Find(tag)
	if l == i18n.Pseudo && p.cfg.DevLoginEmail == "" {
		return nil
	}
	return l
}

// language is what the owner chose, or what their browser asks for. The cookie
// only counts while the choice cannot be read.
func (p *Panel) language(r *http.Request) *i18n.Locale {
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		return p.browserLanguage(r)
	}
	seen, err := p.loadLook(r.Context(), s.Email)
	if err != nil {
		return p.browserLanguage(r)
	}
	if l := p.findLanguage(seen.Lang); l != nil {
		return l
	}
	return i18n.Match(r.Header.Get("Accept-Language"))
}

// browserLanguage is the language before the login.
func (p *Panel) browserLanguage(r *http.Request) *i18n.Locale {
	if c, err := r.Cookie(languageCookie); err == nil {
		if l := p.findLanguage(strings.TrimPrefix(c.Value, newChoice)); l != nil {
			return l
		}
	}
	return i18n.Match(r.Header.Get("Accept-Language"))
}

// savedLanguage is the choice that Settings shows.
func (p *Panel) savedLanguage(r *http.Request) string {
	if l := p.findLanguage(p.currentLook(r).Lang); l != nil {
		return l.Tag
	}
	return followBrowser
}

// offeredLanguages has the pseudo-language only while it is the choice.
func (p *Panel) offeredLanguages(r *http.Request) []*i18n.Locale {
	if p.savedLanguage(r) == i18n.Pseudo.Tag {
		return append(slices.Clone(i18n.All), i18n.Pseudo)
	}
	return i18n.All
}

// staleLanguage reloads a page that asks for a part of itself after the
// language has changed.
func staleLanguage(w http.ResponseWriter, r *http.Request) bool {
	has := r.Header.Get(languageHeader)
	if r.Method != http.MethodGet || r.Header.Get("HX-Request") == "" || has == "" || has == langOf(r).Tag {
		return false
	}
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusNoContent)
	return true
}

func (p *Panel) rememberLanguage(w http.ResponseWriter, value string) {
	c := &http.Cookie{
		Name: languageCookie, Value: value, Path: "/", MaxAge: 365 * 24 * 60 * 60,
		HttpOnly: true, Secure: p.cfg.CookieSecure, SameSite: http.SameSiteLaxMode,
	}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// chooseAtLogin keeps a language picked before there is an owner to save it for.
func (p *Panel) chooseAtLogin(w http.ResponseWriter, tag string) {
	if l := p.findLanguage(tag); l != nil {
		p.rememberLanguage(w, newChoice+l.Tag)
	}
}

func (p *Panel) keepLoginLanguage(w http.ResponseWriter, r *http.Request, email string) {
	c, err := r.Cookie(languageCookie)
	if err != nil {
		return
	}
	tag, chosen := strings.CutPrefix(c.Value, newChoice)
	if !chosen || p.findLanguage(tag) == nil {
		return
	}
	if err := p.saveLanguage(r.Context(), email, tag); err != nil {
		slog.Warn("language of the login page not saved", "email", email, "err", err)
		return
	}
	p.rememberLanguage(w, tag)
}

func (p *Panel) saveLanguage(ctx context.Context, email, tag string) error {
	p.lookSave.Lock()
	defer p.lookSave.Unlock()
	saved, unread := p.loadLook(ctx, email)
	var err error
	if tag == "" {
		err = p.deletePreferenceValue(ctx, email, languagePrefKey)
	} else {
		err = p.setPreferenceValue(ctx, email, languagePrefKey, tag)
	}
	if err != nil {
		return err
	}
	if unread != nil {
		p.forgetLook(email)
		return nil
	}
	saved.Lang = tag
	p.cacheLook(email, saved)
	return nil
}

// handleSetLanguage saves the language for every browser of the owner. A GET
// changes nothing: staleLanguage has answered the page that is out of date.
func (p *Panel) handleSetLanguage(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tag := strings.TrimSpace(r.FormValue(languagePrefKey))
	if tag == followBrowser {
		tag = ""
	} else if p.findLanguage(tag) == nil {
		http.Error(w, "unknown language", http.StatusBadRequest)
		return
	}
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	if err := p.saveLanguage(r.Context(), s.Email, tag); err != nil {
		slog.Error("preferences.set failed", "email", s.Email, "key", languagePrefKey, "err", err)
		p.unavailable(w, r, err)
		return
	}
	p.rememberLanguage(w, tag)
	if r.Header.Get("HX-Request") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/settings/appearance", http.StatusSeeOther)
}

// scriptMessage finds t('…') and tn(count, '…') in the scripts.
var scriptMessage = regexp.MustCompile(`\bt(?:n\([^,']+,\s*|\(\s*)'((?:[^'\\]|\\.)*)'`)

// scriptMessages are the keys that the scripts ask for.
var scriptMessages = sync.OnceValue(func() []string {
	var out []string
	files, _ := fs.Glob(assets.FS, "*.js")
	for _, name := range files {
		if strings.HasSuffix(name, ".min.js") {
			continue
		}
		body, _ := fs.ReadFile(assets.FS, name)
		for _, m := range scriptMessage.FindAllStringSubmatch(string(body), -1) {
			out = append(out, strings.ReplaceAll(m[1], `\'`, `'`))
		}
	}
	return dedupe(out)
})

// scriptWords gives a page the messages of its scripts.
func scriptWords(l *i18n.Locale) template.JS {
	words := map[string]string{}
	for _, msg := range scriptMessages() {
		words[msg] = l.Message(msg)
	}
	b, _ := json.Marshal(words)
	return template.JS(b) //nolint:gosec // json.Marshal escapes <, > and &
}
