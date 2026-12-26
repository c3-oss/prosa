// Package rpc loads the saved auth.json and constructs Connect clients
// that automatically attach the Bearer token. Every CLI command that
// talks to prosa-server goes through here.
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/paths"
)

// AuthFile is the on-disk shape stored at paths.AuthPath().
type AuthFile struct {
	Server   string `json:"server"`
	DeviceID string `json:"device_id"`
	Token    string `json:"token"`
}

// LoadAuth reads the saved auth file. Returns os.ErrNotExist when the
// file is missing — callers can treat that as "not logged in".
func LoadAuth() (AuthFile, error) {
	path, err := paths.AuthPath()
	if err != nil {
		return AuthFile{}, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return AuthFile{}, err
	}
	var f AuthFile
	if err := json.Unmarshal(body, &f); err != nil {
		return AuthFile{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if f.Server == "" || f.Token == "" {
		return AuthFile{}, errors.New("auth file present but incomplete")
	}
	return f, nil
}

// SaveAuth atomically writes the file with 0600 permissions.
func SaveAuth(f AuthFile) error {
	final, err := paths.AuthPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(final)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// DeleteAuth removes auth.json. No-op when the file doesn't exist.
func DeleteAuth() error {
	path, err := paths.AuthPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// bearerTransport wraps the round-tripper so every request grows an
// Authorization header. nil token is allowed for the public RPCs
// (Auth.BeginLogin/ExchangeCode) — no bearer required.
type bearerTransport struct {
	base  http.RoundTripper
	token string
}

func (t *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if err := refuseOtherServer(req.URL, resp); err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// refuseOtherServer keeps the token and the sessions from following a redirect to
// another scheme, host or port.
func refuseOtherServer(from *url.URL, resp *http.Response) error {
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return nil
	}
	to, err := resp.Location()
	if err != nil || origin(to) == origin(from) {
		return nil
	}
	moved := (&url.URL{Scheme: to.Scheme, Host: to.Host}).String()
	// The code and the wire form make `prosa sync` show this text once and stop sending.
	return connect.NewWireError(connect.CodeUnavailable, fmt.Errorf(
		"the server at %s://%s redirects to %s, and prosa sends nothing there; if the server moved, run `prosa login --server %s`",
		from.Scheme, from.Host, moved, moved,
	))
}

func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return strings.ToLower(u.Scheme+"://"+u.Hostname()) + ":" + port
}

func httpClient(token string) *http.Client { return waitingClient(token, 60*time.Second) }

func waitingClient(token string, answer time.Duration) *http.Client {
	t := baseTransport()
	t.ResponseHeaderTimeout = answer
	return &http.Client{Transport: &bearerTransport{base: t, token: token}}
}

// baseTransport bounds the connection phases so an unreachable server
// fails in seconds instead of hanging a sync for the kernel's full TCP
// retry cycle. Body transfer time stays unbounded on purpose — large
// raw pushes on slow links must not be cut off mid-stream.
func baseTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = 5 * time.Second
	return t
}

// NormalizeServerURL turns ":7070" into "http://localhost:7070" and
// strips trailing slashes.
func NormalizeServerURL(in string) string {
	if !strings.HasPrefix(in, "http://") && !strings.HasPrefix(in, "https://") {
		host := strings.TrimPrefix(in, ":")
		in = "http://localhost:" + host
	}
	return strings.TrimRight(in, "/")
}

// Auth returns an AuthServiceClient (no auth file required; the auth
// RPCs are public).
func Auth(server string) prosav1connect.AuthServiceClient {
	return prosav1connect.NewAuthServiceClient(httpClient(""), NormalizeServerURL(server))
}

// Sessions / Devices clients pull token from the loaded auth file. If
// the file is missing the caller gets an error so the command can
// suggest `prosa login`.
func Sessions(server, token string) prosav1connect.SessionsServiceClient {
	return prosav1connect.NewSessionsServiceClient(httpClient(token), NormalizeServerURL(server))
}

// PatientSessions is for a call that the server only answers after it has read a whole
// raw file, which can be large and far away.
func PatientSessions(server, token string) prosav1connect.SessionsServiceClient {
	return prosav1connect.NewSessionsServiceClient(waitingClient(token, 30*time.Minute), NormalizeServerURL(server))
}

func Analytics(server, token string) prosav1connect.AnalyticsServiceClient {
	return prosav1connect.NewAnalyticsServiceClient(httpClient(token), NormalizeServerURL(server))
}

func Devices(server, token string) prosav1connect.DevicesServiceClient {
	return prosav1connect.NewDevicesServiceClient(httpClient(token), NormalizeServerURL(server))
}

// ConnectError unwraps connect.Error for display.
func ConnectError(err error) string {
	if err == nil {
		return ""
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Message()
	}
	return err.Error()
}

func ContextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// Runs starts and controls agents.
func Runs(server, token string) prosav1connect.RunsServiceClient {
	return prosav1connect.NewRunsServiceClient(httpClient(token), NormalizeServerURL(server))
}

// Runner is the side of the machine that they run on.
func Runner(server, token string) prosav1connect.RunnerServiceClient {
	return prosav1connect.NewRunnerServiceClient(httpClient(token), NormalizeServerURL(server))
}
