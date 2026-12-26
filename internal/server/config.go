// Package server hosts the prosa server runtime: config, HTTP wiring,
// Connect handlers, and storage (Postgres and the raw files).
// The CLI talks to it via the generated Connect clients in
// gen/go/prosa/v1/prosav1connect.
package server

import (
	"fmt"
	"os"
	"strings"

	"github.com/c3-oss/prosa/internal/server/rawstore"
)

// Config is the env-driven runtime configuration for prosa-server.
type Config struct {
	// HTTP listen address. PROSA_LISTEN_ADDR (default ":7070").
	ListenAddr string

	// Postgres connection string. PROSA_DB_URL. Required.
	DBURL string

	// Where the raw files are kept: PROSA_STORAGE, PROSA_STORAGE_<NAME> and
	// the older PROSA_S3_* variables. The first one is the main place.
	Storage []rawstore.Setting

	// PROSA_ADMIN_TOKEN — shared with prosa-panel; panel presents it as
	// Authorization: Admin <token> on Connect calls.
	AdminToken string

	// PROSA_PANEL_BASE_URL — public panel URL; BeginLogin appends
	// /cli/authorize?request_id=... for the CLI to open. Required.
	PanelBaseURL string

	// PROSA_OWNER_EMAILS — the same list as the panel. When set, a device
	// approved by somebody who is not on it is refused. Optional.
	OwnerEmails []string
}

// Load reads the configuration from environment variables and validates
// that the required fields are populated. Defaults match the dev
// docker-compose.yml so a fresh checkout boots without extra exports.
func Load() (Config, error) {
	cfg := Config{
		ListenAddr:   envDefault("PROSA_LISTEN_ADDR", ":7070"),
		DBURL:        os.Getenv("PROSA_DB_URL"),
		AdminToken:   os.Getenv("PROSA_ADMIN_TOKEN"),
		PanelBaseURL: os.Getenv("PROSA_PANEL_BASE_URL"),
	}
	for email := range strings.SplitSeq(os.Getenv("PROSA_OWNER_EMAILS"), ",") {
		if email = strings.TrimSpace(email); email != "" {
			cfg.OwnerEmails = append(cfg.OwnerEmails, email)
		}
	}
	var missing []string
	if cfg.DBURL == "" {
		missing = append(missing, "PROSA_DB_URL")
	}
	if cfg.AdminToken == "" {
		missing = append(missing, "PROSA_ADMIN_TOKEN")
	}
	if cfg.PanelBaseURL == "" {
		missing = append(missing, "PROSA_PANEL_BASE_URL")
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("these variables are not set: %s", strings.Join(missing, ", "))
	}
	var err error
	if cfg.Storage, err = rawstore.SettingsFromEnv(os.Environ()); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func envDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
