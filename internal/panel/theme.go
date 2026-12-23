package panel

import (
	"context"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// defaultTheme applies when the owner has never picked a theme or the stored
// value is unknown.
const defaultTheme = "atlas"

// Shapes set corners, gaps and the typeface; every theme works with each.
const (
	shapeSharp   = "sharp"
	shapeRound   = "round"
	shapePrefKey = "shape"
)

var Shapes = []ThemeMeta{
	{shapeSharp, "Sharp", "Straight edges, tiles side by side"},
	{shapeRound, "Round", "Soft corners, tiles apart"},
}

func validShape(id string) bool { return id == shapeSharp || id == shapeRound }

// look is how the owner chose to see the panel.
type look struct{ Theme, Shape string }

var defaultLook = look{defaultTheme, shapeSharp}

// themePrefKey is the panel_preferences row key the theme lives under.
const themePrefKey = "theme"

// ThemeMeta drives the Settings picker. The palette lives in tokens.css under
// [data-theme="<ID>"], and each option previews it by carrying that attribute.
type ThemeMeta struct {
	ID    string
	Label string
	Hint  string
}

// Themes is the single source of truth for the catalog: the picker
// renders from it and the Set handler validates against it, so the two
// can never drift. Order here is the order shown on the Settings page.
var Themes = []ThemeMeta{
	{"atlas", "Atlas", "Daylight map (default)"},
	{"atlas-night", "Night map", "Atlas after dark"},
	{"almanac", "Almanac", "Warm editorial"},
	{"colorblind", "Colorblind", "Colorblind-safe Okabe-Ito"},
	{"light", "Light", "Always light"},
	{"nord", "Nord", "Cool arctic"},
	{"solarized-dark", "Solarized Dark", "Solarized dark"},
	{"solarized-light", "Solarized Light", "Solarized light"},
	{"dracula", "Dracula", "Purple night"},
	{"gruvbox", "Gruvbox", "Warm retro"},
	{"high-contrast", "High Contrast", "Maximum contrast"},
	{"system", "System", "Follow OS preference"},
}

// validTheme reports whether id is a known theme id.
func validTheme(id string) bool {
	for _, t := range Themes {
		if t.ID == id {
			return true
		}
	}
	return false
}

// currentLook resolves the look for the request's owner, with the defaults
// for anonymous requests or on any lookup failure.
func (p *Panel) currentLook(r *http.Request) look {
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		return defaultLook
	}
	return p.lookFor(r.Context(), s.Email)
}

// lookFor returns the owner's stored look, with the defaults when it cannot be
// read. Every write updates the cache, so a single-process panel never serves
// a stale value to its own owner.
func (p *Panel) lookFor(ctx context.Context, email string) look {
	l, err := p.loadLook(ctx, email)
	if err != nil {
		slog.Error("preferences.get failed", "email", email, "err", err)
	}
	return l
}

func (p *Panel) loadLook(ctx context.Context, email string) (look, error) {
	if email == "" {
		return defaultLook, nil
	}
	p.lookMu.RLock()
	cached, ok := p.lookCache[email]
	writes := p.lookWrites
	p.lookMu.RUnlock()
	if ok {
		return cached, nil
	}
	resp, err := p.clients.Preferences.Get(ctx,
		connect.NewRequest(&prosav1.PreferencesServiceGetRequest{OwnerEmail: email}))
	if err != nil {
		return defaultLook, err
	}
	l := look{resp.Msg.Preferences[themePrefKey], resp.Msg.Preferences[shapePrefKey]}
	if !validTheme(l.Theme) {
		l.Theme = defaultLook.Theme
	}
	if !validShape(l.Shape) {
		l.Shape = defaultLook.Shape
	}
	p.lookMu.Lock()
	defer p.lookMu.Unlock()
	if p.lookWrites == writes { // the answer may be older than a write
		p.storeLook(email, l)
	} else if saved, ok := p.lookCache[email]; ok {
		return saved, nil
	}
	return l, nil
}

// cacheLook remembers what a write stored.
func (p *Panel) cacheLook(email string, l look) {
	p.lookMu.Lock()
	defer p.lookMu.Unlock()
	p.lookWrites++
	p.storeLook(email, l)
}

// forgetLook has the next page read the look again.
func (p *Panel) forgetLook(email string) {
	p.lookMu.Lock()
	defer p.lookMu.Unlock()
	p.lookWrites++
	delete(p.lookCache, email)
}

func (p *Panel) storeLook(email string, l look) {
	if p.lookCache == nil {
		p.lookCache = make(map[string]look)
	}
	p.lookCache[email] = l
}
