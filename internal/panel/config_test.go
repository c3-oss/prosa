package panel

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// dev-login hands out an owner session with no authentication, so Load
// must refuse to start when it's combined with secure cookies — the signal
// of a production (TLS) deploy where an env-var slip would expose an auth
// bypass to the internet. See issue #126.
func TestLoadRefusesDevLoginWithSecureCookies(t *testing.T) {
	t.Setenv("PROSA_ADMIN_TOKEN", "admin")
	t.Setenv("PROSA_PANEL_COOKIE_KEY", "placeholder-not-a-real-key")
	t.Setenv("PROSA_OWNER_EMAILS", "owner@example.com")
	t.Setenv("PROSA_PANEL_DEV_LOGIN", "owner@example.com")

	t.Setenv("PROSA_PANEL_COOKIE_SECURE", "true")
	_, err := Load()
	require.Error(t, err)
	require.Contains(t, err.Error(), "PROSA_PANEL_DEV_LOGIN")

	t.Setenv("PROSA_PANEL_COOKIE_SECURE", "false")
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, "owner@example.com", cfg.DevLoginEmail)
}

func TestLoadNeedsAnOwner(t *testing.T) {
	t.Setenv("PROSA_ADMIN_TOKEN", "admin")
	t.Setenv("PROSA_PANEL_COOKIE_KEY", "placeholder-not-a-real-key")
	t.Setenv("PROSA_PANEL_OAUTH_GH_CLIENT_ID", "id")
	t.Setenv("PROSA_PANEL_OAUTH_GH_SECRET", "secret")
	t.Setenv("PROSA_PANEL_DEV_LOGIN", "")

	for _, blank := range []string{"", "  ", " , "} {
		t.Setenv("PROSA_OWNER_EMAILS", blank)
		_, err := Load()
		require.ErrorContains(t, err, "PROSA_OWNER_EMAILS", "%q", blank)
	}
	require.NoError(t, os.Unsetenv("PROSA_OWNER_EMAILS"))
	_, err := Load()
	require.ErrorContains(t, err, "PROSA_OWNER_EMAILS")

	t.Setenv("PROSA_OWNER_EMAILS", " Owner@Example.com ,second@example.com")
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, []string{"owner@example.com", "second@example.com"}, cfg.OwnerEmails)
}
