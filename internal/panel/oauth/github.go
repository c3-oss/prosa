// Package oauth speaks the minimal GitHub OAuth web flow needed by the
// panel: build the consent URL, exchange the code, fetch the primary
// verified email. No third-party SDK — the surface is tiny enough that
// stdlib + a couple of struct types is simpler than golang.org/x/oauth2.
package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	authEndpoint  = "https://github.com/login/oauth/authorize"
	tokenEndpoint = "https://github.com/login/oauth/access_token"
	emailsAPI     = "https://api.github.com/user/emails"
	userAPI       = "https://api.github.com/user"
)

// GitHubAuthURL builds the GitHub OAuth consent URL. With signUp, GitHub offers an
// account to whoever has none.
func GitHubAuthURL(clientID, redirectURI, state string, signUp bool) string {
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("scope", "read:user user:email")
	q.Set("allow_signup", strconv.FormatBool(signUp))
	return authEndpoint + "?" + q.Encode()
}

type ExchangeArgs struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string
	Code         string
}

// GitHubExchange swaps the OAuth `code` for an access token.
func GitHubExchange(ctx context.Context, a ExchangeArgs) (string, error) {
	form := url.Values{}
	form.Set("client_id", a.ClientID)
	form.Set("client_secret", a.ClientSecret)
	form.Set("redirect_uri", a.RedirectURI)
	form.Set("code", a.Code)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("token endpoint returned %s: %s", resp.Status, string(body))
	}

	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode token resp: %w", err)
	}
	if out.Error != "" {
		return "", fmt.Errorf("github error: %s — %s", out.Error, out.ErrorDesc)
	}
	if out.AccessToken == "" {
		return "", errors.New("github returned no access token")
	}
	return out.AccessToken, nil
}

// ErrNoVerifiedEmail means that the account has no address to know it by.
var ErrNoVerifiedEmail = errors.New("no verified email on github account")

// GitHubEmails returns the verified addresses of the authenticated user, the
// primary one first.
func GitHubEmails(ctx context.Context, accessToken string) ([]string, error) {
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := get(ctx, emailsAPI, accessToken, &emails); err != nil {
		return nil, fmt.Errorf("emails: %w", err)
	}
	var out []string
	for _, e := range emails {
		switch {
		case !e.Verified:
		case e.Primary:
			out = append([]string{e.Email}, out...)
		default:
			out = append(out, e.Email)
		}
	}
	if len(out) == 0 {
		return nil, ErrNoVerifiedEmail
	}
	return out, nil
}

// GitHubName returns the name on the profile of the authenticated user, which may
// be empty.
func GitHubName(ctx context.Context, accessToken string) (string, error) {
	var user struct {
		Name string `json:"name"`
	}
	err := get(ctx, userAPI, accessToken, &user)
	return user.Name, err
}

func get(ctx context.Context, url, accessToken string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("github returned %s: %s", resp.Status, string(body))
	}
	return json.NewDecoder(resp.Body).Decode(into)
}
