package panel

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRelativeTime(t *testing.T) {
	now := time.Date(2026, 6, 6, 12, 0, 0, 0, time.UTC)
	prev := nowFn
	nowFn = func() time.Time { return now }
	t.Cleanup(func() { nowFn = prev })

	if relativeTime(en, now.Add(-30*time.Second)) != "just now" {
		t.Fatal("expected just now")
	}
	if relativeTime(en, now.Add(-2*time.Hour)) != "2h ago" {
		t.Fatal("expected 2h ago")
	}
}

func TestWindowShort(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{"12h": "12h", "30d": "30d", "365d": "1y", "all": "all"} {
		require.Equal(t, want, windowShort(en, value))
	}
}
