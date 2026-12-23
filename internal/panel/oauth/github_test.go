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

func TestGitHubPrimaryEmail(t *testing.T) {
	before := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = before })

	http.DefaultClient.Transport = answer{200, `[{"email":"b@example.com","verified":true},{"email":"a@example.com","primary":true,"verified":true}]`}
	email, err := GitHubPrimaryEmail(t.Context(), "token")
	require.NoError(t, err)
	require.Equal(t, "a@example.com", email)

	http.DefaultClient.Transport = answer{200, `[{"email":"a@example.com","primary":true}]`}
	_, err = GitHubPrimaryEmail(t.Context(), "token")
	require.ErrorIs(t, err, ErrNoVerifiedEmail)

	http.DefaultClient.Transport = answer{502, "away"}
	_, err = GitHubPrimaryEmail(t.Context(), "token")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNoVerifiedEmail, "a failure of GitHub says nothing about the account")
}
