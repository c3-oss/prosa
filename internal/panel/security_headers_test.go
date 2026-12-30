package panel

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type countedBody struct {
	io.ReadCloser
	reads int
	bytes int
}

func (b *countedBody) Read(p []byte) (int, error) {
	b.reads++
	n, err := b.ReadCloser.Read(p)
	b.bytes += n
	return n, err
}

func TestSecurityHeaders(t *testing.T) {
	for _, secure := range []bool{false, true} {
		p, err := New(Config{
			ServerURL:     "http://server.test",
			AdminToken:    "secret",
			CookieKey:     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			OwnerEmails:   []string{"owner@example.com"},
			ListenAddr:    ":0",
			PublicBaseURL: "http://panel.test",
			CookieSecure:  secure,
		})
		require.NoError(t, err)

		h := p.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))

		require.Equal(t, "frame-ancestors 'none'; img-src 'self'", rr.Header().Get("Content-Security-Policy"))
		require.Equal(t, "DENY", rr.Header().Get("X-Frame-Options"))
		require.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"))
		require.Equal(t, "same-origin", rr.Header().Get("Referrer-Policy"))
		if secure {
			require.NotEmpty(t, rr.Header().Get("Strict-Transport-Security"),
				"HSTS must be set when cookies are Secure")
		} else {
			require.Empty(t, rr.Header().Get("Strict-Transport-Security"),
				"HSTS must be omitted over plain HTTP")
		}
	}
}

func TestOversizedAnonymousMultipartPosts(t *testing.T) {
	p, err := New(Config{
		ServerURL:     "http://server.test",
		AdminToken:    "secret",
		CookieKey:     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OwnerEmails:   []string{"owner@example.com"},
		ListenAddr:    ":0",
		PublicBaseURL: "http://panel.test",
		DevLoginEmail: "owner@example.com",
	})
	require.NoError(t, err)

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "large.bin")
	require.NoError(t, err)
	_, err = file.Write(bytes.Repeat([]byte("x"), maxFormBodyBytes+4096))
	require.NoError(t, err)
	require.NoError(t, form.Close())

	for _, path := range []string{"/logout", "/dev-login"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body.Bytes()))
			req.Header.Set("Content-Type", form.FormDataContentType())
			req.ContentLength = -1 // unknown length must also be bounded
			counted := &countedBody{ReadCloser: req.Body}
			req.Body = counted
			rec := httptest.NewRecorder()
			p.securityHeaders(p.mux).ServeHTTP(rec, req)
			if path == "/logout" {
				require.Equal(t, http.StatusForbidden, rec.Code)
				require.Zero(t, counted.reads, "logout must check the session before parsing the form")
			} else {
				require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
				require.LessOrEqual(t, counted.bytes, maxFormBodyBytes+1)
			}
		})
	}

	t.Run("known length", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/dev-login", bytes.NewReader(body.Bytes()))
		req.Header.Set("Accept-Language", "pt-BR")
		counted := &countedBody{ReadCloser: req.Body}
		req.Body = counted
		rec := httptest.NewRecorder()
		p.securityHeaders(p.mux).ServeHTTP(rec, req)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Zero(t, counted.reads)
		require.Contains(t, rec.Body.String(), "Este formulário é grande demais")
	})
}
