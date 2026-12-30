package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/cli/browser"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/cli/spinner"
	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/paths"
)

// pkceLogin runs the PKCE + localhost-callback flow against server.
// onPending is called with the authorize URL; onApproved after exchange and save.
func pkceLogin(ctx context.Context, server string, onPending func(url string), onApproved func()) error {
	verifier, challenge, clientState, err := newPKCEPair()
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("bind callback listener: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", port)

	type callbackResult struct {
		code  string
		state string
	}
	resultCh := make(chan callbackResult, 1)
	errCh := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			errCh <- fmt.Errorf("authorization denied: %s", e)
			return
		}
		code := q.Get("code")
		state := q.Get("state")
		if code == "" || state == "" {
			http.Error(w, "missing code or state", http.StatusBadRequest)
			errCh <- errors.New("callback missing code or state")
			return
		}
		if state != clientState {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			errCh <- errors.New("callback state mismatch")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(loginDone(r.Header.Get("Accept-Language"))))
		resultCh <- callbackResult{code: code, state: state}
	})

	srv := &http.Server{Handler: mux}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("callback server: %w", err)
		}
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	authClient := rpc.Auth(server)
	begin, err := authClient.BeginLogin(ctx, connect.NewRequest(&prosav1.BeginLoginRequest{
		Hostname:          device.Hostname(),
		DeviceFingerprint: device.IDOnce(),
		CodeChallenge:     challenge,
		RedirectUri:       redirectURI,
		ClientState:       clientState,
	}))
	if err != nil {
		return fmt.Errorf("begin login rpc: %s", rpc.ConnectError(err))
	}
	msg := begin.Msg
	if onPending != nil {
		onPending(msg.AuthorizeUrl)
	}
	if err := browser.Open(ctx, msg.AuthorizeUrl); err != nil {
		slog.Debug("browser open failed", "err", err)
	}

	expires := time.Duration(msg.ExpiresIn) * time.Second
	if expires <= 0 {
		expires = 15 * time.Minute
	}
	timer := time.NewTimer(expires)
	defer timer.Stop()

	var cb callbackResult
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errCh:
		return err
	case cb = <-resultCh:
	case <-timer.C:
		return errors.New("login expired before approval")
	}

	exchange, err := authClient.ExchangeCode(ctx, connect.NewRequest(&prosav1.ExchangeCodeRequest{
		Code:         cb.code,
		CodeVerifier: verifier,
		RedirectUri:  redirectURI,
	}))
	if err != nil {
		return fmt.Errorf("exchange code rpc: %s", rpc.ConnectError(err))
	}
	if err := saveAuth(server, exchange.Msg.Token, exchange.Msg.DeviceId); err != nil {
		return err
	}
	if onApproved != nil {
		onApproved()
	}
	return nil
}

func newPKCEPair() (verifier, challenge, clientState string, err error) {
	vb := make([]byte, 32)
	if _, err = rand.Read(vb); err != nil {
		return "", "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(vb)
	h := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(h[:])

	sb := make([]byte, 16)
	if _, err = rand.Read(sb); err != nil {
		return "", "", "", err
	}
	clientState = hex.EncodeToString(sb)
	return verifier, challenge, clientState, nil
}

var loginServerFlag string

func newLoginCmd() *cobra.Command {
	authPath := authPathLabel()
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Authenticate this device with a prosa server",
		Long: "Opens the panel in your browser to authorize this device, then saves the " +
			"auth token to " + authPath + " for sync and --remote queries.",
		RunE: runLogin,
	}
	cmd.Flags().StringVar(&loginServerFlag, "server", "", "prosa server URL (e.g. http://localhost:7070)")
	return cmd
}

func newLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget the saved server token",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rpc.DeleteAuth(); err != nil {
				return err
			}
			if IsInteractive() {
				fmt.Fprintln(os.Stdout, stepLine(markDone, "logged out", render.StyleMuted.Render("the token of this device is gone")))
				return nil
			}
			fmt.Fprintln(os.Stdout, "logged out")
			return nil
		},
	}
}

func runLogin(cmd *cobra.Command, _ []string) error {
	ctx := rpc.ContextOrBackground(cmd.Context())
	server := loginServerFlag
	if server == "" {
		return errors.New("--server is required (e.g. --server http://localhost:7070)")
	}
	if IsInteractive() {
		fmt.Fprintln(os.Stdout, render.StyleHeader.Render("prosa login"))
		fmt.Fprintln(os.Stdout)
		fmt.Fprintln(os.Stdout, stepLine(markDone, "device", device.Hostname()))
		fmt.Fprintln(os.Stdout, stepLine(markDone, "server", render.StyleAccent.Render(server)))
		sayWhatIsSent(server, true)
		if err := loginInteractive(ctx, server); err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, stepLine(markDone, "token", render.StyleMuted.Render(render.AbbreviateHome(authPathLabel()))))
		fmt.Fprintln(os.Stdout)
		fmt.Fprintln(os.Stdout, render.Hint("`prosa sync` sends the sessions of this computer"))
		return nil
	}
	return pkceLogin(ctx, server, func(url string) {
		fmt.Fprintf(os.Stdout, "device\t%s\n", device.Hostname())
		fmt.Fprintf(os.Stdout, "server\t%s\n", server)
		sayWhatIsSent(server, false)
		fmt.Fprintf(os.Stdout, "auth_url\t%s\n", url)
		fmt.Fprintln(os.Stdout, "status\twaiting_for_approval")
	}, func() {
		fmt.Fprintln(os.Stdout, "status\tapproved")
	})
}

// loginInteractive prints the address once, whole, so that it can be copied, and animates
// only the line below it.
func loginInteractive(ctx context.Context, server string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var waiting *spinner.Waiting
	err := pkceLogin(ctx, server, func(url string) {
		fmt.Fprintf(os.Stdout, "\n%s\n%s\n\n",
			render.StyleMuted.Render("Open this URL if the browser did not start:"),
			render.StyleAccent.Render(url))
		waiting = spinner.Wait(fmt.Sprintf("%-*s", stepLabel, "auth"), "waiting for browser approval", cancel)
	}, nil)
	waiting.Stop()
	if errors.Is(err, context.Canceled) {
		return errors.New("login canceled")
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, stepLine(markDone, "auth", "approved"))
	return nil
}

func authPathLabel() string {
	path, err := paths.AuthPath()
	if err != nil {
		return "auth.json"
	}
	return path
}

func saveAuth(server, token, deviceID string) error {
	return rpc.SaveAuth(rpc.AuthFile{
		Server:   rpc.NormalizeServerURL(server),
		DeviceID: deviceID,
		Token:    token,
	})
}
