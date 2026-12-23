package panel

import (
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/c3-oss/prosa/internal/httpserver"
	"github.com/c3-oss/prosa/internal/panel/rpc"
	"github.com/c3-oss/prosa/internal/panel/session"
	"github.com/c3-oss/prosa/internal/panel/templates"
)

// Panel is the assembled HTTP server. Build via New, drive with Serve.
type Panel struct {
	cfg     Config
	mux     *http.ServeMux
	views   map[string]*template.Template
	round   map[string]*template.Template // views for the Round shape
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
	views, err := loadViews()
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	round, err := roundViews(views)
	if err != nil {
		return nil, fmt.Errorf("clone templates: %w", err)
	}
	p := &Panel{
		cfg:     cfg,
		mux:     http.NewServeMux(),
		views:   views,
		round:   round,
		cookie:  session.NewManager(cfg.CookieKey, cfg.CookieSecure),
		clients: rpc.New(cfg.ServerURL, cfg.AdminToken),
	}
	p.index = newSessionIndex(p.clients.Sessions)
	p.routes()
	return p, nil
}

// loadViews builds one template tree per top-level view. Shared templates
// (base layout, icons, side-panel body) are parsed once, then cloned before
// each view-specific file is parsed into the clone. That keeps the current
// per-view content/side block isolation without requiring every view spec to
// remember which shared partials it indirectly references.
func loadViews() (map[string]*template.Template, error) {
	type viewSpec struct {
		name string
		file string
	}
	specs := []viewSpec{
		{"home", "home.html"},
		{"insights", "insights.html"},
		{"sessions", "sessions.html"},
		{"projects", "projects.html"},
		{"place", "place.html"},
		{"profiles", "profiles.html"},
		{"settings", "settings.html"},
		{"storage", "storage.html"},
		{"storage_move", "storage_move.html"},
		{"storage_progress", "storage.html"},
		{"storage_test", "storage.html"},
		{"storage_alert", "storage.html"},
		{"devices", "devices.html"},
		{"trouble", "trouble.html"},
		{"login", "login.html"},
		{"cli_authorize", "cli_authorize.html"},
		{"side_panel", ""},
		{"raw_chunk", ""},
		{"transcript_page", "transcript_page.html"},
	}
	shared, err := template.New("").Funcs(templateFuncs()).ParseFS(
		templates.FS,
		"base.html",
		"icons.html",
		"side_panel.html",
		"raw_chunk.html",
		"filters.html",
		"charts.html",
		"components.html",
		"calendar.html",
	)
	if err != nil {
		return nil, fmt.Errorf("parse shared templates: %w", err)
	}
	out := make(map[string]*template.Template, len(specs))
	for _, sp := range specs {
		parsed, err := shared.Clone()
		if err != nil {
			return nil, fmt.Errorf("clone shared templates for %s: %w", sp.name, err)
		}
		if sp.file != "" {
			parsed, err = parsed.ParseFS(templates.FS, sp.file)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", sp.name, err)
			}
		}
		out[sp.name] = parsed
	}
	return out, nil
}

// roundViews are the views with charts drawn soft.
func roundViews(views map[string]*template.Template) (map[string]*template.Template, error) {
	out := make(map[string]*template.Template, len(views))
	for name, view := range views {
		c, err := view.Clone()
		if err != nil {
			return nil, err
		}
		out[name] = c.Funcs(template.FuncMap{"soft": func() bool { return true }})
	}
	return out, nil
}

// Serve binds the configured listener and blocks until ctx fires.
func (p *Panel) Serve(ctx context.Context) error {
	srv := &http.Server{
		Addr:    p.cfg.ListenAddr,
		Handler: p.securityHeaders(p.mux),
		// ReadHeaderTimeout blocks slowloris-style slow-header attacks.
		// No ReadTimeout/WriteTimeout: /events proxies a long-lived SSE
		// stream, so bounding the write side would cut it off.
		ReadHeaderTimeout: 10 * time.Second,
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
	p.mux.HandleFunc("/logout", p.csrfProtected(p.handleLogout))
	if p.cfg.DevLoginEmail != "" {
		slog.Warn("dev-login enabled — DO NOT use in production",
			"email", p.cfg.DevLoginEmail)
		p.mux.HandleFunc("/dev-login", p.csrfProtected(p.handleDevLogin))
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
	p.mux.HandleFunc("/settings", p.requireSession(p.handleSettings))
	p.mux.HandleFunc("/settings/theme", p.requireSession(p.csrfProtected(p.handleSetTheme)))
	p.mux.HandleFunc("/settings/shape", p.requireSession(p.csrfProtected(p.handleSetShape)))
	p.mux.HandleFunc("/settings/keep", p.requireSession(p.csrfProtected(p.handleKeep)))
	p.mux.HandleFunc("/settings/window", p.requireSession(p.csrfProtected(p.handleSetDefaultWindow)))
	p.mux.HandleFunc("/settings/app-tokens", p.requireSession(p.csrfProtected(p.handleCreateAppToken)))
	p.mux.HandleFunc("/settings/app-tokens/revoke", p.requireSession(p.csrfProtected(p.handleRevokeAppToken)))
	p.mux.HandleFunc("/settings/reset", p.requireSession(p.csrfProtected(p.handleResetPreferences)))
	p.mux.HandleFunc(storagePath, p.requireSession(p.handleStorage))
	p.mux.HandleFunc(storagePath+"/alert", p.requireSession(p.handleStorageAlert))
	p.mux.HandleFunc(storagePath+"/job", p.requireSession(p.handleStorageJob))
	p.mux.HandleFunc("GET "+storagePath+"/move", p.requireSession(p.handleStorageMove))
	p.mux.HandleFunc("POST "+storagePath+"/move", p.requireSession(p.csrfProtected(p.handleStorageMove)))
	p.mux.HandleFunc(storagePath+"/test", p.requireSession(p.csrfProtected(p.handleStorageTest)))
	p.mux.HandleFunc(storagePath+"/accept", p.requireSession(p.csrfProtected(p.handleStorageAccept)))
	p.mux.HandleFunc(storagePath+"/check", p.requireSession(p.csrfProtected(p.handleStorageCheck)))
	p.mux.HandleFunc(storagePath+"/clean", p.requireSession(p.csrfProtected(p.handleStorageClean)))
	p.mux.HandleFunc(storagePath+"/state", p.requireSession(p.csrfProtected(p.handleStorageState)))
	p.mux.HandleFunc("/raw/", p.requireSession(p.handleRawChunk))
	p.mux.HandleFunc("/devices", p.requireSession(p.handleDevices))
	p.mux.HandleFunc("/devices/", p.requireSession(p.csrfProtected(p.handleDevicesAction)))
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
		next(w, r)
	}
}

// render executes the named template into w. Each view has its own
// template tree so block redefinitions ("content", "search", "side")
// in sibling views don't shadow each other.
func (p *Panel) render(w http.ResponseWriter, r *http.Request, name string, data any) {
	t, ok := p.views[name]
	if !ok {
		slog.Error("template not found", "name", name)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Layered views render via "base"; standalone helpers render their
	// own top-level define directly.
	root := "base"
	switch name {
	case "login", "cli_authorize", "side_panel", "raw_chunk", "transcript_page", "storage_progress", "storage_test", "storage_alert":
		root = name
	}
	// Full-page (base layout) renders resolve the owner's look so
	// <html data-theme data-shape> is correct on first paint. Partial swaps
	// and pre-auth pages skip the lookup.
	if root == "base" {
		if m, ok := data.(map[string]any); ok {
			l := p.currentLook(r)
			m["Theme"], m["Shape"] = l.Theme, l.Shape
			if l.Shape == shapeRound {
				t = p.round[name]
			}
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	p.render(w, r, "trouble", map[string]any{"Title": t.Title, "Nav": "", "CSRF": p.csrfFromRequest(r), "Trouble": t})
}

func (p *Panel) missing(w http.ResponseWriter, r *http.Request) {
	p.answer(w, r, http.StatusNotFound, trouble{
		Title: "There is nothing at this address", Text: "The address may be mistyped, or what it named is gone.",
		URL: "/", Action: "Go to Home",
	})
}

// unavailable answers for the prosa server when it failed to.
func (p *Panel) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	if connect.CodeOf(err) == connect.CodeNotFound {
		p.missing(w, r)
		return
	}
	t := trouble{
		Title: "The prosa server did not answer", Text: "Check that it is running and that this panel can reach it.",
		Reason: err.Error(), URL: "/", Action: "Go to Home",
	}
	if r.Method == http.MethodGet {
		t.URL, t.Action = r.URL.RequestURI(), "Try again"
	}
	p.answer(w, r, http.StatusBadGateway, t)
}

// templateFuncs are the helpers exposed to every template.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"hasPrefix":    strings.HasPrefix,
		"pluralize":    func(n any, one, many string) string { return pluralize(reflect.ValueOf(n).Int(), one, many) },
		"kindBadge":    kindBadge,
		"assetPath":    assetPath,
		"projectLink":  projectLink,
		"displayModel": displayModel,
		"displayAgent": displayAgent,
		"agentMark":    agentMark,
		"windowTitle":  windowTitle,
		"grouped":      grouped,
		"fileSize":     fileSize,
		"figure":       newFigure,
		"commas":       commas,
		"clockSeconds": clockSeconds,
		"stamp":        stamp,
		"stampSeconds": stampSeconds,
		"soft":         func() bool { return false },
		"list":         func(v ...any) []any { return v },
		// A word joiner after a hyphen keeps a name on one line.
		"unbroken": func(s string) string { return strings.ReplaceAll(s, "-", "-\u2060") },
	}
}

// pluralize returns "<n> <singular>" when n == 1 and "<n> <plural>" otherwise.
// Used by templates so user-facing strings stay grammatical for both the
// 1-session day in a week and the 200-session day in a 1y view.
func pluralize(n int64, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return formatPanelInt(n) + " " + plural
}

// kindBadge renders a special-session classification as a small tag. The
// title carries the full kind; unknown kinds pass through as they are.
func kindBadge(kind string) template.HTML {
	k := template.HTMLEscapeString(strings.TrimSpace(kind))
	if k == "" {
		return ""
	}
	short := template.HTMLEscapeString(kindShortLabel(kind))
	return template.HTML(fmt.Sprintf(
		`<span class="tag" data-kind="%s" title="%s session">%s</span>`,
		k, k, short,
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
