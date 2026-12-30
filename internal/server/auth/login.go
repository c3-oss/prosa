// Package auth implements PKCE + localhost-callback login for the CLI
// and bearer middleware for all other RPCs.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultExpiresIn = 15 * time.Minute
	challengeMethod  = "S256"

	// BeginLogin is open to anybody, so what it stores is bounded.
	maxFieldBytes = 255
	maxWaiting    = 10_000
	keepExpired   = time.Hour
)

// State constants written to auth_codes.state.
const (
	StatePending  = "PENDING"
	StateApproved = "APPROVED"
	StateExpired  = "EXPIRED"
	StateUsed     = "USED"
)

// Service is the login state machine and bearer lookup.
type Service struct {
	Pool         *pgxpool.Pool
	AdminToken   string
	PanelBaseURL string
	ExpiresIn    time.Duration

	// OwnerEmails are the addresses of whoever runs the server. A device of theirs that another
	// address approved is refused. Empty allows every device.
	OwnerEmails []string
}

// New wires the service with sensible defaults.
func New(pool *pgxpool.Pool, adminToken, panelBaseURL string) *Service {
	return &Service{
		Pool:         pool,
		AdminToken:   adminToken,
		PanelBaseURL: strings.TrimRight(panelBaseURL, "/"),
		ExpiresIn:    defaultExpiresIn,
	}
}

// BeginResult is the projection of BeginLoginResponse.
type BeginResult struct {
	RequestID    string
	AuthorizeURL string
	ExpiresIn    int32
}

// Begin inserts a fresh PENDING auth_codes row and deletes the ones that are too
// old or too many.
func (s *Service) Begin(ctx context.Context, hostname, fingerprint, challenge, redirectURI, clientState string) (BeginResult, error) {
	if err := validateLoopbackRedirect(redirectURI); err != nil {
		return BeginResult{}, err
	}
	if challenge == "" || clientState == "" {
		return BeginResult{}, errors.New("code_challenge and client_state required")
	}
	for _, field := range [][2]string{
		{"hostname", hostname},
		{"device_fingerprint", fingerprint},
		{"code_challenge", challenge},
		{"redirect_uri", redirectURI},
		{"client_state", clientState},
	} {
		if len(field[1]) > maxFieldBytes {
			return BeginResult{}, fmt.Errorf("%s is longer than %d bytes", field[0], maxFieldBytes)
		}
	}
	requestID, err := newRequestID()
	if err != nil {
		return BeginResult{}, err
	}
	expiresAt := time.Now().UTC().Add(s.ExpiresIn)
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO auth_codes(
			request_id, code_challenge, code_challenge_method,
			redirect_uri, client_state, hostname, fingerprint, state, expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, requestID, challenge, challengeMethod, redirectURI, clientState,
		hostname, fingerprint, StatePending, expiresAt); err != nil {
		return BeginResult{}, fmt.Errorf("insert auth_code: %w", err)
	}
	if _, err := s.Pool.Exec(ctx, `
		DELETE FROM auth_codes WHERE expires_at < $1 OR request_id IN (
			SELECT request_id FROM auth_codes WHERE state = $2 ORDER BY expires_at DESC OFFSET $3
		)
	`, time.Now().UTC().Add(-keepExpired), StatePending, maxWaiting); err != nil {
		return BeginResult{}, fmt.Errorf("delete old auth_codes: %w", err)
	}
	authURL := s.PanelBaseURL + "/cli/authorize?request_id=" + url.QueryEscape(requestID)
	return BeginResult{
		RequestID:    requestID,
		AuthorizeURL: authURL,
		ExpiresIn:    int32(s.ExpiresIn / time.Second),
	}, nil
}

// LoginRequest is the projection of GetLoginRequestResponse.
type LoginRequest struct {
	Hostname    string
	Fingerprint string
	ExpiresAt   time.Time
	State       string
}

// ErrUnknownRequest means that no login has this request_id.
var ErrUnknownRequest = errors.New("unknown request_id")

// GetRequest returns metadata for the panel confirmation page.
func (s *Service) GetRequest(ctx context.Context, requestID string) (LoginRequest, error) {
	var (
		hostname, fingerprint, state string
		expiresAt                    time.Time
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT hostname, fingerprint, state, expires_at
		FROM auth_codes WHERE request_id = $1
	`, requestID).Scan(&hostname, &fingerprint, &state, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return LoginRequest{}, ErrUnknownRequest
	}
	if err != nil {
		return LoginRequest{}, err
	}
	now := time.Now().UTC()
	if state == StatePending && now.After(expiresAt) {
		_, _ = s.Pool.Exec(ctx,
			`UPDATE auth_codes SET state = $1 WHERE request_id = $2`, StateExpired, requestID)
		state = StateExpired
	}
	return LoginRequest{
		Hostname:    hostname,
		Fingerprint: fingerprint,
		ExpiresAt:   expiresAt,
		State:       state,
	}, nil
}

const (
	KeepEarlier  = "keep"
	ShareEarlier = "share"
)

// Shared is whether there is or was anyone else in an organization, or somebody is
// invited.
func Shared(organization, person string) string {
	return `(EXISTS (SELECT 1 FROM organization_people c WHERE c.organization_id = ` + organization + ` AND c.person_id <> ` + person + `)
		OR EXISTS (SELECT 1 FROM invitations i WHERE i.organization_id = ` + organization + `))`
}

// ApproveResult is returned after the panel approves a login attempt.
type ApproveResult struct {
	Code        string
	RedirectURI string
	ClientState string
}

// Approve flips PENDING → APPROVED and mints a one-time auth code. The device
// will belong to the caller, in the organization they are in. earlier is for what
// it sends from before now: KeepEarlier, ShareEarlier, or "" when nobody asked.
func (s *Service) Approve(ctx context.Context, caller Caller, requestID, earlier string) (ApproveResult, error) {
	var (
		state, redirectURI, clientState string
		expiresAt                       time.Time
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT state, redirect_uri, client_state, expires_at
		FROM auth_codes WHERE request_id = $1
	`, requestID).Scan(&state, &redirectURI, &clientState, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApproveResult{}, ErrUnknownRequest
	}
	if err != nil {
		return ApproveResult{}, err
	}
	now := time.Now().UTC()
	if state != StatePending {
		return ApproveResult{}, fmt.Errorf("cannot approve request in state %s", state)
	}
	if now.After(expiresAt) {
		_, _ = s.Pool.Exec(ctx,
			`UPDATE auth_codes SET state = $1 WHERE request_id = $2`, StateExpired, requestID)
		return ApproveResult{}, errors.New("request already expired")
	}
	code, err := newAuthCode()
	if err != nil {
		return ApproveResult{}, err
	}
	if err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := Hold(ctx, tx, caller.Organization, caller.Person); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE auth_codes
			SET state = $1, code = $2, approved_at = $3, organization_id = $6, person_id = $7, approved_by = $9,
			    private_before = CASE WHEN $8 = 'keep' OR ($8 = '' AND `+Shared("$6", "$7")+`) THEN $3::timestamptz END
			WHERE request_id = $4 AND state = $5
		`, StateApproved, code, now, requestID, StatePending, caller.Organization, caller.Person, earlier, caller.Email)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New("request no longer pending")
		}
		return err
	}); err != nil {
		return ApproveResult{}, fmt.Errorf("approve request: %w", err)
	}
	return ApproveResult{
		Code:        code,
		RedirectURI: redirectURI,
		ClientState: clientState,
	}, nil
}

// ExchangeResult is the projection of ExchangeCodeResponse.
type ExchangeResult struct {
	Token    string
	DeviceID string
}

// Exchange verifies PKCE and issues the device bearer.
func (s *Service) Exchange(ctx context.Context, code, verifier, redirectURI string) (ExchangeResult, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ExchangeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		state, challenge, storedRedirect, hostname, fingerprint string
		organization, person, approvedBy                        string
		expiresAt                                               time.Time
		privateBefore                                           *time.Time
	)
	// The organization is locked before the code, as in a removal.
	var approvedIn, approver *string
	err = tx.QueryRow(ctx, `SELECT organization_id, person_id FROM auth_codes WHERE code = $1`, code).Scan(&approvedIn, &approver)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ExchangeResult{}, err
	}
	if approvedIn != nil && approver != nil {
		err := Hold(ctx, tx, *approvedIn, *approver)
		if errors.Is(err, ErrNoOrganization) {
			return ExchangeResult{}, errors.New("the person who approved this is no longer in the organization")
		}
		if err != nil {
			return ExchangeResult{}, err
		}
	}
	err = tx.QueryRow(ctx, `
		SELECT state, code_challenge, redirect_uri, hostname, fingerprint, approved_by, expires_at,
		       COALESCE(organization_id, ''), COALESCE(person_id, ''), private_before
		FROM auth_codes WHERE code = $1
		FOR UPDATE
	`, code).Scan(&state, &challenge, &storedRedirect, &hostname, &fingerprint, &approvedBy, &expiresAt, &organization, &person, &privateBefore)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExchangeResult{}, fmt.Errorf("unknown code")
	}
	if err != nil {
		return ExchangeResult{}, err
	}
	now := time.Now().UTC()
	if now.After(expiresAt) {
		if state != StateExpired && state != StateUsed {
			if _, err := tx.Exec(ctx, `UPDATE auth_codes SET state = $1 WHERE code = $2`, StateExpired, code); err != nil {
				return ExchangeResult{}, fmt.Errorf("mark code expired: %w", err)
			}
			if err := tx.Commit(ctx); err != nil {
				return ExchangeResult{}, err
			}
		}
		return ExchangeResult{}, errors.New("code expired")
	}
	if state != StateApproved {
		return ExchangeResult{}, fmt.Errorf("code not approved (state %s)", state)
	}
	if redirectURI != storedRedirect {
		return ExchangeResult{}, errors.New("redirect_uri mismatch")
	}
	if !verifyPKCE(verifier, challenge) {
		return ExchangeResult{}, errors.New("pkce verification failed")
	}

	raw, hash, err := newBearer()
	if err != nil {
		return ExchangeResult{}, err
	}
	deviceID, err := saveDevice(ctx, tx, organization, person, hostname, fingerprint, now, privateBefore)
	if err != nil {
		return ExchangeResult{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO device_tokens(token_hash, device_id, approved_by) VALUES ($1, $2, $3)
	`, hash, deviceID, approvedBy); err != nil {
		return ExchangeResult{}, fmt.Errorf("insert device_token: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE auth_codes SET state = $1, used_at = $2 WHERE code = $3 AND state = $4
	`, StateUsed, now, code, StateApproved)
	if err != nil {
		return ExchangeResult{}, fmt.Errorf("mark code used: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ExchangeResult{}, errors.New("code no longer approved")
	}
	if err := tx.Commit(ctx); err != nil {
		return ExchangeResult{}, err
	}
	return ExchangeResult{Token: raw, DeviceID: deviceID}, nil
}

// saveDevice gives the machine a row of its own for each person and organization
// on it, so that nobody takes over the device of someone else by naming it. The
// first one has the fingerprint for an ID.
func saveDevice(ctx context.Context, tx pgx.Tx, organization, person, hostname, fingerprint string, now time.Time, privateBefore *time.Time) (string, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(2, hashtext($1))`, fingerprint); err != nil {
		return "", fmt.Errorf("lock device: %w", err)
	}
	var id string
	err := tx.QueryRow(ctx, `
		UPDATE devices SET
			hostname         = $4,
			friendly_name    = CASE WHEN $4 = '' THEN friendly_name ELSE $4 END,
			fingerprinted_at = $5,
			private_before   = $6,
			revoked_at       = NULL
		WHERE id = (
			SELECT id FROM devices WHERE organization_id = $1 AND person_id = $2 AND machine_id = $3
			ORDER BY id = $3 DESC, id LIMIT 1
		)
		RETURNING id`, organization, person, fingerprint, hostname, now, privateBefore).Scan(&id)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	other, err := newRequestID()
	if err != nil {
		return "", err
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO devices(id, hostname, machine_id, friendly_name, fingerprinted_at, organization_id, person_id, private_before)
		SELECT CASE WHEN EXISTS (SELECT 1 FROM devices WHERE id = $1) THEN $2 ELSE $1 END, $3, $1, $3, $4, $5, $6, $7
		RETURNING id`, fingerprint, other, hostname, now, organization, person, privateBefore).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("save device: %w", err)
	}
	return id, nil
}

func validateLoopbackRedirect(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid redirect_uri: %w", err)
	}
	if u.Scheme != "http" {
		return errors.New("redirect_uri must use http")
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return errors.New("redirect_uri must target loopback")
	}
	if u.Path != "/callback" {
		return errors.New("redirect_uri path must be /callback")
	}
	return nil
}

func verifyPKCE(verifier, challenge string) bool {
	h := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(h[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

func newRequestID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newAuthCode() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newBearer() (raw, hash string, err error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	raw = hex.EncodeToString(b)
	hash = HashBearer(raw)
	return raw, hash, nil
}

// HashBearer returns the canonical sha256 hash we store.
func HashBearer(bearer string) string {
	h := sha256.Sum256([]byte(bearer))
	return hex.EncodeToString(h[:])
}

// ErrUnknownToken is returned when a bearer doesn't map to a live row.
var ErrUnknownToken = errors.New("this device or app no longer has access")
