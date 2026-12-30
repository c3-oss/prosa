package panel

import (
	"context"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/c3-oss/prosa/internal/httpserver"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/rpc"
	"github.com/c3-oss/prosa/internal/panel/session"
	"github.com/c3-oss/prosa/internal/panel/templates"
)

// Panel is the assembled HTTP server. Build via New, drive with Serve.
type Panel struct {
	cfg     Config
	mux     *http.ServeMux
	views   map[look]func() (views, error) // by shape and language
	cookie  *session.Manager
	clients *rpc.Clients

	// lookCache memoizes the per-owner theme and shape so full-page renders
	// don't hit the server on every request; saving either one updates it.
	lookMu     sync.RWMutex
	lookSave   sync.Mutex // one change of look at a time
	lookCache  map[string]look
	lookWrites int

	index   *sessionIndex
	reports *reportCache // set by Serve; nil means every report is fetched

	familyMu sync.Mutex
	families map[string]*families // by owner email
}

// New parses the embedded templates and wires every route. Each view gets
// its own clone so per-view `{{define "content"}}` / `{{define "side"}}`
// blocks don't collide, while shared templates are parsed once.
func New(cfg Config) (*Panel, error) {
	cookie, err := session.NewManager(cfg.CookieKey, cfg.CookieSecure)
	if err != nil {
		return nil, fmt.Errorf("invalid panel cookie key: %w", err)
	}
	views, err := allViews()
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	p := &Panel{
		cfg:     cfg,
		mux:     http.NewServeMux(),
		views:   views,
		cookie:  cookie,
		clients: rpc.New(cfg.ServerURL, cfg.AdminToken),
	}
	p.index = newSessionIndex(p.clients.Sessions)
	p.routes()
	return p, nil
}

// views has a template tree for each page.
type views map[string]*template.Template

// sharedTemplates are parsed for every page. What they define has to be in the
// gallery, except in the files of one screen (gallery_test.go).
var sharedTemplates = []string{
	"base.html", "icons.html", "side_panel.html", "raw_chunk.html", "filters.html", "charts.html",
	"components.html", "select.html", "calendar.html", "storage_parts.html",
}

// loadViews builds one template tree per top-level view. Shared templates
// (base layout, icons, side-panel body) are parsed once, then cloned before
// each view-specific file is parsed into the clone. That keeps the current
// per-view content/side block isolation without requiring every view spec to
// remember which shared partials it indirectly references.
func loadViews() (views, error) {
	type viewSpec struct{ name, file string }
	specs := []viewSpec{
		{"home", "home.html"},
		{"insights", "insights.html"},
		{"sessions", "sessions.html"},
		{"projects", "projects.html"},
		{"place", "place.html"},
		{"profiles", "profiles.html"},
		{"storage_progress", ""},
		{"storage_words", ""},
		{"storage_tested", ""},
		{"storage_waits", ""},
		{"storage_routine", ""},
		{"storage_alert", ""},
		{"devices", "devices.html"},
		{"disk", "disk.html"},
		{"disk_choice", "disk.html"},
		{"trouble", "trouble.html"},
		{"login", "login.html"},
		{"cli_authorize", "cli_authorize.html"},
		{"side_panel", ""},
		{"raw_chunk", ""},
		{"transcript_page", "transcript_page.html"},
		{"gallery", "gallery.html"},
	}
	settings, err := fs.Glob(templates.FS, "settings_*.html")
	if err != nil {
		return nil, fmt.Errorf("find the pages of Settings: %w", err)
	}
	for _, file := range settings {
		specs = append(specs, viewSpec{strings.TrimSuffix(file, ".html"), file})
	}
	shared, err := template.New("").Funcs(templateFuncs(i18n.English, false)).ParseFS(templates.FS, sharedTemplates...)
	if err != nil {
		return nil, fmt.Errorf("parse shared templates: %w", err)
	}
	out := make(views, len(specs))
	for _, sp := range specs {
		parsed, err := shared.Clone()
		if err != nil {
			return nil, fmt.Errorf("clone shared templates for %s: %w", sp.name, err)
		}
		if sp.file != "" {
			files := []string{sp.file}
			if strings.HasPrefix(sp.name, "settings_") {
				files = []string{"settings.html", sp.file} // the list around it
			}
			parsed, err = parsed.ParseFS(templates.FS, files...)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", sp.name, err)
			}
		}
		out[sp.name] = parsed
	}
	return out, nil
}

// allViews binds the pages to each language, and to each shape because charts
// are drawn differently. A pair is made when somebody first uses it.
func allViews() (map[look]func() (views, error), error) {
	parsed, err := loadViews()
	if err != nil {
		return nil, err
	}
	out := map[look]func() (views, error){}
	for _, l := range append([]*i18n.Locale{i18n.Pseudo}, i18n.All...) {
		for _, shape := range Shapes {
			out[look{Shape: shape.ID, Lang: l.Tag}] = sync.OnceValues(func() (views, error) {
				own := make(views, len(parsed))
				for name, view := range parsed {
					one, err := view.Clone()
					if err != nil {
						return nil, fmt.Errorf("clone %s: %w", name, err)
					}
					own[name] = one.Funcs(templateFuncs(l, shape.ID == shapeRound))
				}
				return own, nil
			})
		}
	}
	return out, nil
}

// Serve binds the configured listener and blocks until ctx fires.
func (p *Panel) Serve(ctx context.Context) error {
	srv := &http.Server{
		Addr:    p.cfg.ListenAddr,
		Handler: p.securityHeaders(p.mux),
		// ReadTimeout bounds slow form bodies. It does not limit the SSE
		// response; a WriteTimeout would cut that stream off.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	p.reports = &reportCache{}
	go p.warm(ctx)
	slog.Info("prosa-panel listening",
		"addr", p.cfg.ListenAddr, "server", p.cfg.ServerURL,
		"dev_login", p.cfg.DevLoginEmail != "")
	return httpserver.Run(ctx, srv, 5*time.Second)
}

// warm loads what the first pages need, recent sessions first.
func (p *Panel) warm(ctx context.Context) {
	if err := p.index.warm(ctx, nowFn().UTC().AddDate(0, 0, -65)); err != nil {
		return
	}
	for _, last := range []string{defaultWindowValue, "7d", "365d", "all"} {
		p.warmInsights(ctx, filterChoice{}, last)
	}
}

func (p *Panel) routes() {
	assets, err := assetHandler()
	if err != nil {
		slog.Error("panel asset handler unavailable", "err", err)
		assets = http.NotFoundHandler()
	}
	p.mux.Handle("/assets/", assets)

	p.mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	p.mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusNoContent)
	})

	p.mux.HandleFunc("/login", p.handleLogin)
	p.mux.HandleFunc("/oauth/github/callback", p.handleGitHubCallback)
	logout := p.csrfProtected(p.handleLogout)
	p.mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if _, ok := p.cookie.FromRequest(r); !ok {
				p.loginPage(w, r, http.StatusForbidden, "expired", "")
				return
			}
		}
		logout(w, r)
	})
	if p.cfg.DevLoginEmail != "" {
		slog.Warn("dev-login enabled — DO NOT use in production",
			"email", p.cfg.DevLoginEmail)
		p.mux.HandleFunc("/dev-login", p.csrfProtected(p.handleDevLogin))
		p.mux.HandleFunc("/design", p.requireSession(p.handleGallery))
		p.mux.HandleFunc("/design/", p.requireSession(p.handleGallery))
		slog.Info("gallery of parts", "url", strings.TrimSuffix(p.cfg.PublicBaseURL, "/")+"/design")
	}

	p.mux.HandleFunc("/cli/authorize", p.requireSession(p.handleCliAuthorize))
	p.mux.HandleFunc("/cli/authorize/approve", p.requireSession(p.csrfProtected(p.handleCliAuthorizeApprove)))

	// Gated app routes — each one wraps p.requireSession around its handler.
	// "/sessions" (exact) is the list page; "/sessions/" (subtree prefix)
	// dispatches to the side-panel detail handler — http.ServeMux resolves
	// the longer match first, so they coexist. Don't tighten one without
	// minding the other.
	p.mux.HandleFunc("/", p.requireSession(p.handleHome))
	p.mux.HandleFunc("/insights", p.requireSession(p.handleInsights))
	p.mux.HandleFunc("/insights/", p.requireSession(p.handleInsights))
	p.mux.HandleFunc("/calendar", p.requireSession(p.handleCalendar))
	p.mux.HandleFunc("/sessions", p.requireSession(p.handleSessions))
	p.mux.HandleFunc("/sessions/", p.requireSession(p.handleSessionDetail))
	p.mux.HandleFunc("/projects", p.requireSession(p.handleProjects))
	p.mux.HandleFunc("/projects/", p.requireSession(p.handlePlace))
	p.mux.HandleFunc("/profiles", p.requireSession(p.handleProfiles))
	p.settingsRoutes()
	p.mux.HandleFunc("/settings/theme", p.requireSession(p.csrfProtected(p.handleSetTheme)))
	p.mux.HandleFunc("/settings/shape", p.requireSession(p.csrfProtected(p.handleSetShape)))
	p.mux.HandleFunc("/settings/language", p.requireSession(p.csrfProtected(p.handleSetLanguage)))
	p.mux.HandleFunc("/settings/keep", p.requireSession(p.csrfProtected(p.handleKeep)))
	p.mux.HandleFunc("/settings/window", p.requireSession(p.csrfProtected(p.handleSetDefaultWindow)))
	p.mux.HandleFunc("/settings/reset", p.requireSession(p.csrfProtected(p.handleResetPreferences)))
	p.mux.HandleFunc("/raw/", p.requireSession(p.handleRawChunk))
	p.mux.HandleFunc("/devices", p.requireSession(p.handleDevices))
	p.mux.HandleFunc("/devices/", p.requireSession(p.csrfProtected(p.handleDevicesAction)))
	p.mux.HandleFunc("/devices/{id}/disk", p.requireSession(p.handleDisk))
	p.mux.HandleFunc("/devices/{id}/disk/live", p.requireSession(p.handleDiskLive))
	p.mux.HandleFunc("/devices/{id}/disk/{do}", p.requireSession(p.csrfProtected(p.handleDiskAction)))
	p.mux.HandleFunc("/events", p.requireSession(p.handleSSE))
}

// requireSession is the auth gate. Anonymous browsers get a 302 to
// /login; logged-in browsers proceed.
func (p *Panel) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		s, ok := p.cookie.FromRequest(r)
		if !ok {
			nextURL := r.URL.Path
			if r.URL.RawQuery != "" {
				nextURL += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, "/login?next="+url.QueryEscape(nextURL), http.StatusFound)
			return
		}
		// Re-check the owner whitelist on every request, not just at issue
		// time: removing an email from PROSA_OWNER_EMAILS is the documented
		// incident-response lever, and it must force-logout an existing
		// (HMAC-valid) cookie immediately rather than waiting out its TTL.
		if !p.cfg.IsOwnerEmail(s.Email) {
			slog.Warn("panel session rejected: email no longer whitelisted", "email", s.Email)
			p.cookie.Clear(w)
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		if s.CSRF == "" {
			if err := p.cookie.Issue(w, s.Email); err != nil {
				slog.Error("session csrf refresh failed", "err", err)
				http.Error(w, "internal panel error", http.StatusInternalServerError)
				return
			}
			nextURL := r.URL.Path
			if r.URL.RawQuery != "" {
				nextURL += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, nextURL, http.StatusFound)
			return
		}
		if r = withLanguage(r, p.language(r)); staleLanguage(w, r) {
			return
		}
		next(w, r)
	}
}

// render executes the named template into w. Each view has its own
// template tree so block redefinitions ("content", "search", "side")
// in sibling views don't shadow each other.
func (p *Panel) render(w http.ResponseWriter, r *http.Request, name string, data any) {
	l, seen := langOf(r), p.currentLook(r)
	own, err := p.views[look{Shape: seen.Shape, Lang: l.Tag}]()
	t, ok := own[name]
	if !ok {
		slog.Error("template not found", "name", name, "err", err)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", l.Tag)
	// Layered views render via "base"; standalone helpers render their
	// own top-level define directly.
	root := "base"
	switch name {
	case "login", "cli_authorize", "side_panel", "raw_chunk", "transcript_page", "storage_progress", "storage_words", "storage_tested", "storage_waits", "storage_routine", "storage_alert", "disk_choice":
		root = name
	}
	// Full-page (base layout) renders resolve the owner's look so
	// <html data-theme data-shape> is correct on first paint. Partial swaps
	// and pre-auth pages skip the lookup.
	if root == "base" {
		if m, ok := data.(map[string]any); ok {
			m["Theme"], m["Shape"] = seen.Theme, seen.Shape
			m["Me"], m["Bar"], m["BarNote"] = p.whoIs(r), p.barItems(r), p.barNote(r)
		}
	}
	if err := t.ExecuteTemplate(w, root, data); err != nil {
		slog.Error("template render failed", "name", name, "err", err)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
	}
}

// trouble is a page that says why there is no other.
type trouble struct {
	Title, Text, Reason string
	URL, Action         string
}

// answer sends t as a page, or its status alone when only a part of a page
// was asked for.
func (p *Panel) answer(w http.ResponseWriter, r *http.Request, status int, t trouble) {
	if r.Header.Get("HX-Request") != "" {
		http.Error(w, t.Title, status)
		return
	}
	p.status(w, r, status)
	p.render(w, r, "trouble", map[string]any{"Title": t.Title, "Nav": "", "CSRF": p.csrfFromRequest(r), "Trouble": t})
}

// status starts a page that is not all right.
func (p *Panel) status(w http.ResponseWriter, r *http.Request, code int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", langOf(r).Tag)
	w.WriteHeader(code)
}

func (p *Panel) missing(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	p.answer(w, r, http.StatusNotFound, trouble{
		Title: l.T("There is nothing at this address"), Text: l.T("The address may be mistyped, or what it named is gone."),
		URL: "/", Action: l.T("Go to Home"),
	})
}

// badWindow answers an address whose window makes no sense.
func (p *Panel) badWindow(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	p.answer(w, r, http.StatusBadRequest, trouble{
		Title: l.T("There is no such time window"), Text: l.T("The address asks for a window that prosa does not know."),
		URL: withQuery(r.URL.Path, stripQuery(r.URL.Query(), "last")), Action: l.T("Open the page without it"),
	})
}

// unavailable answers for the prosa server when it failed to.
func (p *Panel) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	if connect.CodeOf(err) == connect.CodeNotFound {
		p.missing(w, r)
		return
	}
	l := langOf(r)
	t := trouble{
		Title: l.T("The prosa server did not answer"), Text: l.T("Check that it is running and that this panel can reach it."),
		Reason: err.Error(), URL: "/", Action: l.T("Go to Home"),
	}
	if r.Method == http.MethodGet {
		t.URL, t.Action = r.URL.RequestURI(), l.T("Try again")
	}
	p.answer(w, r, http.StatusBadGateway, t)
}

// templateFuncs are the helpers exposed to every template, bound to a language.
func templateFuncs(l *i18n.Locale, soft bool) template.FuncMap {
	return template.FuncMap{
		"t":            l.T,
		"n":            l.N,
		"rich":         l.Rich,
		"richn":        l.RichN,
		"lang":         func() string { return l.Tag },
		"scriptWords":  func() template.JS { return scriptWords(l) },
		"hasPrefix":    strings.HasPrefix,
		"kindBadge":    func(kind string) template.HTML { return kindBadge(l, kind) },
		"assetPath":    assetPath,
		"displayModel": func(raw string) string { return displayModel(l, raw) },
		"displayAgent": displayAgent,
		"agentMark":    agentMark,
		"avatar":       avatar,
		"icon":         icon,
		"grouped":      l.Whole,
		"fileSize":     l.Size,
		"hours":        l.HoursOf,
		"hour":         l.HourOf,
		"compact":      l.CompactNum,
		"figure":       newFigure,
		"commas":       commas,
		"clockSeconds": func(t time.Time) string { return clockSeconds(l, t) },
		"stamp":        func(t time.Time) string { return stamp(l, t) },
		"stampSeconds": func(t time.Time) string { return stampSeconds(l, t) },
		"weekStart":    func() int { return int(l.FirstDay) },
		"soft":         func() bool { return soft },
		"list":         func(v ...any) []any { return v },
		// A word joiner after a hyphen keeps a name on one line.
		"unbroken": func(s string) string { return strings.ReplaceAll(s, "-", "-\u2060") },
	}
}

// kindBadge renders a special-session classification as a small tag. The
// title carries the full kind; unknown kinds pass through as they are.
func kindBadge(l *i18n.Locale, kind string) template.HTML {
	k := template.HTMLEscapeString(strings.TrimSpace(kind))
	if k == "" {
		return ""
	}
	short := template.HTMLEscapeString(kindShortLabel(kind))
	return template.HTML(fmt.Sprintf(
		`<span class="tag" data-kind="%s" title="%s">%s</span>`,
		k, template.HTMLEscapeString(l.T("{kind} session // kind: workflow, goal", "kind", strings.TrimSpace(kind))), short,
	))
}

// kindShortLabel collapses a kind to the compact label shown in the
// table; the title attribute keeps the full kind on hover.
func kindShortLabel(kind string) string {
	switch strings.TrimSpace(kind) {
	case "goal":
		return "goal"
	case "workflow":
		return "workflow"
	case "ralph-loop":
		return "ralph"
	case "orchestrator":
		return "orch"
	default:
		return kind
	}
}
