package session

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewManagerRejectsInvalidKeys(t *testing.T) {
	for _, key := range []string{"0", strings.Repeat("a", 62), strings.Repeat("a", 65), strings.Repeat("z", 64), "plain-text-secret"} {
		t.Run(key, func(t *testing.T) {
			manager, err := NewManager(key, false)
			require.Error(t, err)
			require.Nil(t, manager)
		})
	}
}

func TestNewManagerAcceptsHexKeysAndSignsSession(t *testing.T) {
	for _, key := range []string{strings.Repeat("ab", 32), strings.Repeat("AB", 33), strings.Repeat("ab", 32) + "\r\n"} {
		t.Run(key, func(t *testing.T) {
			manager, err := NewManager(key, true)
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			require.NoError(t, manager.Issue(rec, "owner@example.com"))
			cookie := rec.Result().Cookies()[0]
			require.True(t, cookie.Secure)
			req := httptest.NewRequest("GET", "/", nil)
			req.AddCookie(cookie)
			s, ok := manager.FromRequest(req)
			require.True(t, ok)
			require.Equal(t, "owner@example.com", s.Email)
		})
	}
}
