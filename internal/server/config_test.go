package server

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadReadsTheOwners(t *testing.T) {
	t.Setenv("PROSA_DB_URL", "postgres://db.example.com/prosa")
	t.Setenv("PROSA_ADMIN_TOKEN", "admin")
	t.Setenv("PROSA_PANEL_BASE_URL", "http://panel.test")
	t.Setenv("PROSA_STORAGE", "file://"+t.TempDir())
	for list, want := range map[string][]string{
		"":                                       nil,
		" , ":                                    nil,
		"owner@example.com, second@example.com,": {"owner@example.com", "second@example.com"},
	} {
		t.Setenv("PROSA_OWNER_EMAILS", list)
		cfg, err := Load()
		require.NoError(t, err)
		require.Equal(t, want, cfg.OwnerEmails)
	}
}
