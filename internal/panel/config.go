// Package panel hosts the web UI for prosa. The panel is a thin
// templ + HTMX client of the Connect API exposed by prosa-server; it
// owns OAuth, cookies, and the HTML rendering — nothing else.
package panel

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// Config carries every knob the panel binary reads from the
// environment. All values are loaded once at startup; runtime mutation
// is not supported.
type Config struct {
	// ListenAddr is where the panel's HTTP server binds.
	// Env: PROSA_PANEL_LISTEN_ADDR (default ":8080").
	ListenAddr string

	// ServerURL is the prosa-server Connect base URL.
	// Env: PROSA_PANEL_SERVER_URL (default "http://localhost:7070").
	ServerURL string

	// SyncURL is the address of the same server for the computers that sync,
	// which the panel shows to people who connect one.
	// Env: PROSA_PANEL_SYNC_URL (default PROSA_PANEL_SERVER_URL when all of it is
	// on one machine).
	SyncURL string

	// AdminToken is shared with prosa-server; the panel attaches it as
	// `Authorization: Admin <token>` on every Connect call so the
	// server scopes the request as "owner" (not device).
	// Env: PROSA_ADMIN_TOKEN (required).
	AdminToken string

	// OAuth GitHub client credentials. Required unless DevLoginEmail
	// is set.
	// Env: PROSA_PANEL_OAUTH_GH_CLIENT_ID / PROSA_PANEL_OAUTH_GH_SECRET.
	OAuthGHClientID string
	OAuthGHSecret   string

	// PublicBaseURL is the absolute URL the panel is reachable at; used
	// to build the OAuth callback. Default derived from ListenAddr +
	// "http://localhost".
	// Env: PROSA_PANEL_PUBLIC_URL (optional).
	PublicBaseURL string

	// CookieKey is the HMAC key for session cookies. Hex-encoded; 32+
	// bytes recommended. Required.
	// Env: PROSA_PANEL_COOKIE_KEY.
	CookieKey string

	// CookieSecure flags the `Secure` cookie attribute. An https://
	// PublicBaseURL always turns it on.
	// Env: PROSA_PANEL_COOKIE_SECURE ("true"/"1").
	CookieSecure bool

	// OwnerEmails are the addresses of the person who runs the server. They
	// always get in. CSV of lowercase emails.
	// Env: PROSA_OWNER_EMAILS (required).
	OwnerEmails []string

	// SignUpOpen lets anyone with a GitHub account make an account and
	// organizations here. Otherwise a new person needs an invitation.
	// Env: PROSA_SIGN_UP ("invited", the default, or "open").
	SignUpOpen bool

	// DevLoginEmail, when set, enables a local-only POST /dev-login
	// route that skips GitHub OAuth entirely and sets the session
	// cookie directly. Email must be in OwnerEmails. Boot logs a loud
	// warning when this is non-empty.
	// Env: PROSA_PANEL_DEV_LOGIN (optional; do NOT use in production).
	DevLoginEmail string
}

// Load reads the environment and returns a validated Config.
func Load() (Config, error) {
	cfg := Config{
		ListenAddr:      envOr("PROSA_PANEL_LISTEN_ADDR", ":8080"),
		ServerURL:       envOr("PROSA_PANEL_SERVER_URL", "http://localhost:7070"),
		SyncURL:         os.Getenv("PROSA_PANEL_SYNC_URL"),
		AdminToken:      os.Getenv("PROSA_ADMIN_TOKEN"),
		OAuthGHClientID: os.Getenv("PROSA_PANEL_OAUTH_GH_CLIENT_ID"),
		OAuthGHSecret:   os.Getenv("PROSA_PANEL_OAUTH_GH_SECRET"),
		PublicBaseURL:   strings.TrimSpace(os.Getenv("PROSA_PANEL_PUBLIC_URL")),
		CookieKey:       os.Getenv("PROSA_PANEL_COOKIE_KEY"),
		CookieSecure:    parseBool(os.Getenv("PROSA_PANEL_COOKIE_SECURE")),
		OwnerEmails:     parseEmails(os.Getenv("PROSA_OWNER_EMAILS")),
		DevLoginEmail:   strings.ToLower(strings.TrimSpace(os.Getenv("PROSA_PANEL_DEV_LOGIN"))),
	}

	if strings.HasPrefix(strings.ToLower(cfg.PublicBaseURL), "https://") {
		cfg.CookieSecure = true
	}

	if cfg.AdminToken == "" {
		return Config{}, errors.New("PROSA_ADMIN_TOKEN is required")
	}
	switch who := strings.ToLower(strings.TrimSpace(envOr("PROSA_SIGN_UP", "invited"))); who {
	case "invited":
	case "open":
		cfg.SignUpOpen = true
	default:
		return Config{}, fmt.Errorf("PROSA_SIGN_UP=%q: use \"invited\" or \"open\"", who)
	}
	if cfg.CookieKey == "" {
		return Config{}, errors.New("PROSA_PANEL_COOKIE_KEY is required (use `openssl rand -hex 32`)")
	}
	if len(cfg.OwnerEmails) == 0 {
		return Config{}, errors.New("PROSA_OWNER_EMAILS is required: the email addresses of whoever runs the server, separated by commas")
	}
	if cfg.DevLoginEmail == "" {
		// Only enforce the OAuth creds when no dev-login is configured.
		if cfg.OAuthGHClientID == "" || cfg.OAuthGHSecret == "" {
			return Config{}, errors.New("PROSA_PANEL_OAUTH_GH_CLIENT_ID and PROSA_PANEL_OAUTH_GH_SECRET are required (or set PROSA_PANEL_DEV_LOGIN for local bypass)")
		}
	} else {
		// dev-login mounts an unauthenticated POST /dev-login that hands out
		// an owner session. Refuse to start if it's combined with secure
		// cookies, which strongly correlate with a production (TLS) deploy —
		// turning an env-var copy-paste slip into a hard boot failure rather
		// than an internet-exposed auth bypass.
		if cfg.CookieSecure {
			return Config{}, errors.New("PROSA_PANEL_DEV_LOGIN must not be set when PROSA_PANEL_PUBLIC_URL is an https:// address or PROSA_PANEL_COOKIE_SECURE=true (dev-login bypasses authentication; unset it for production)")
		}
		if !cfg.IsOwnerEmail(cfg.DevLoginEmail) {
			return Config{}, fmt.Errorf("PROSA_PANEL_DEV_LOGIN=%q is not in PROSA_OWNER_EMAILS", cfg.DevLoginEmail)
		}
	}
	if cfg.PublicBaseURL == "" {
		cfg.PublicBaseURL = "http://localhost" + cfg.ListenAddr
	}
	// Elsewhere the panel may know the server by a name that only it can reach.
	if cfg.SyncURL == "" && isLocal(cfg.ServerURL) && isLocal(cfg.PublicBaseURL) {
		cfg.SyncURL = cfg.ServerURL
	}
	return cfg, nil
}

func isLocal(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host == "localhost" || host == "127.0.0.1" || strings.HasSuffix(host, ".localhost")
}

// IsOwnerEmail returns true when email (case-insensitive) is in the
// whitelist.
func (c Config) IsOwnerEmail(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, e := range c.OwnerEmails {
		if e == email {
			return true
		}
	}
	return false
}

func envOr(key, fallback string) string {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	return v
}

func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func parseEmails(csv string) []string {
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
