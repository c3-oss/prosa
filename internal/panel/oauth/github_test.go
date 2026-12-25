package oauth

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type answer struct {
	status int
	body   string
}

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: a.status, Body: io.NopCloser(strings.NewReader(a.body)), Request: r}, nil
}

func TestGitHubEmails(t *testing.T) {
	before := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = before })

	http.DefaultClient.Transport = answer{200, `[{"email":"b@example.com","verified":true},{"email":"a@example.com","primary":true,"verified":true}]`}
	emails, err := GitHubEmails(t.Context(), "token")
	require.NoError(t, err)
	require.Equal(t, []string{"a@example.com", "b@example.com"}, emails, "the primary one first")

	http.DefaultClient.Transport = answer{200, `[{"email":"a@example.com","primary":true}]`}
	_, err = GitHubEmails(t.Context(), "token")
	require.ErrorIs(t, err, ErrNoVerifiedEmail)

	http.DefaultClient.Transport = answer{502, "away"}
	_, err = GitHubEmails(t.Context(), "token")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNoVerifiedEmail, "a failure of GitHub says nothing about the account")
}
