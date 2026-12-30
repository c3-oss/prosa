// Package session implements the panel's HMAC-signed cookie.
//
// Cookie value is base64(json(payload)) + "." + base64(hmac-sha256).
// We sign payload bytes (not the encoded form) so encoding tweaks
// don't void existing cookies.
package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	CookieName = "prosa_panel"
	// DefaultTTL mirrors INTENT §6: 30 days.
	DefaultTTL = 30 * 24 * time.Hour
)

// Session is the payload we sign into the cookie. Email is the
// verified owner email; everything else is derived.
type Session struct {
	Email     string    `json:"email"`
	IssuedAt  time.Time `json:"iat"`
	ExpiresAt time.Time `json:"exp"`
	CSRF      string    `json:"csrf"`
}

// Manager produces and validates cookies. Construct once with the
// HMAC key + secure flag and reuse across handlers.
type Manager struct {
	key    []byte
	secure bool
}

// ParseKey decodes a session signing key. The documented setting is at least
// 32 random bytes encoded as hex. A secret read from a file may end with a newline.
func ParseKey(hexKey string) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(hexKey))
	if err != nil {
		return nil, fmt.Errorf("decode hex key: %w", err)
	}
	if len(key) < 32 {
		return nil, errors.New("key must contain at least 32 bytes")
	}
	return key, nil
}

// NewManager builds a Manager from a validated hex-encoded HMAC secret.
func NewManager(hexKey string, secure bool) (*Manager, error) {
	key, err := ParseKey(hexKey)
	if err != nil {
		return nil, err
	}
	return &Manager{key: key, secure: secure}, nil
}

// Issue mints a fresh signed cookie for email and writes it to w.
func (m *Manager) Issue(w http.ResponseWriter, email string) error {
	now := time.Now().UTC()
	csrf, err := newCSRFToken()
	if err != nil {
		return err
	}
	s := Session{
		Email:     email,
		IssuedAt:  now,
		ExpiresAt: now.Add(DefaultTTL),
		CSRF:      csrf,
	}
	val, err := m.encode(s)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    val,
		Path:     "/",
		Expires:  s.ExpiresAt,
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func newCSRFToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("entropy unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (m *Manager) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// FromRequest returns the verified Session attached to r, or false
// when the cookie is missing / tampered / expired.
func (m *Manager) FromRequest(r *http.Request) (Session, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return Session{}, false
	}
	s, err := m.decode(c.Value)
	if err != nil {
		return Session{}, false
	}
	if time.Now().UTC().After(s.ExpiresAt) {
		return Session{}, false
	}
	return s, true
}

func (m *Manager) encode(s Session) (string, error) {
	body, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, m.key)
	mac.Write(body)
	sig := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(body) + "." +
		base64.RawURLEncoding.EncodeToString(sig), nil
}

func (m *Manager) decode(value string) (Session, error) {
	dot := -1
	for i := len(value) - 1; i >= 0; i-- {
		if value[i] == '.' {
			dot = i
			break
		}
	}
	if dot <= 0 || dot == len(value)-1 {
		return Session{}, errors.New("malformed cookie")
	}
	body, err := base64.RawURLEncoding.DecodeString(value[:dot])
	if err != nil {
		return Session{}, fmt.Errorf("decode body: %w", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(value[dot+1:])
	if err != nil {
		return Session{}, fmt.Errorf("decode sig: %w", err)
	}
	mac := hmac.New(sha256.New, m.key)
	mac.Write(body)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return Session{}, errors.New("signature mismatch")
	}
	var s Session
	if err := json.Unmarshal(body, &s); err != nil {
		return Session{}, fmt.Errorf("unmarshal: %w", err)
	}
	return s, nil
}
