package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	serverMigrations "github.com/c3-oss/prosa/migrations/server"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestValidateLoopbackRedirect(t *testing.T) {
	t.Parallel()
	require.NoError(t, validateLoopbackRedirect("http://127.0.0.1:54321/callback"))
	require.NoError(t, validateLoopbackRedirect("http://localhost:8080/callback"))
	require.Error(t, validateLoopbackRedirect("https://127.0.0.1:1/callback"))
	require.Error(t, validateLoopbackRedirect("http://evil.example/callback"))
	require.Error(t, validateLoopbackRedirect("http://127.0.0.1:1/other"))
}

func TestVerifyPKCE(t *testing.T) {
	t.Parallel()
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	h := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(h[:])
	require.True(t, verifyPKCE(verifier, challenge))
	require.False(t, verifyPKCE(verifier, "wrong"))
}

func TestHashBearerDeterministic(t *testing.T) {
	t.Parallel()
	a := HashBearer("abc")
	b := HashBearer("abc")
	require.Equal(t, a, b)
	require.NotEqual(t, a, HashBearer("def"))
}

func TestBeginRejectsNonLoopback(t *testing.T) {
	t.Parallel()
	svc := &Service{PanelBaseURL: "http://panel.test", ExpiresIn: defaultExpiresIn}
	_, err := svc.Begin(context.Background(), "host", "fp", "ch", "http://example.com/callback", "state")
	require.Error(t, err)
}

func TestBeginRefusesLongFields(t *testing.T) {
	t.Parallel()
	svc := &Service{PanelBaseURL: "http://panel.test", ExpiresIn: defaultExpiresIn}
	names := []string{"hostname", "device_fingerprint", "code_challenge", "redirect_uri", "client_state"}
	for i, name := range names {
		f := []string{"host", "fp", "ch", "http://127.0.0.1:1/callback", "state"}
		if name == "redirect_uri" {
			f[i] += "?q="
		}
		f[i] += strings.Repeat("x", 256)
		_, err := svc.Begin(context.Background(), f[0], f[1], f[2], f[3], f[4])
		require.ErrorContains(t, err, name+" is longer than 255 bytes")
	}
}

func TestBeginBoundsWhatItStores(t *testing.T) {
	svc, ctx := newPostgresService(t)
	begin := func() string {
		t.Helper()
		res, err := svc.Begin(ctx, strings.Repeat("h", 255), "fp", "ch", "http://127.0.0.1:1/callback", "state")
		require.NoError(t, err)
		return res.RequestID
	}
	// fill adds n requests, one millisecond older each.
	fill := func(prefix, state string, n int, expires time.Duration) {
		t.Helper()
		_, err := svc.Pool.Exec(ctx, `
			INSERT INTO auth_codes(request_id, code_challenge, redirect_uri, client_state, hostname, fingerprint, state, expires_at)
			SELECT $1 || i, 'ch', 'http://127.0.0.1:1/callback', 'state', 'host', 'fp', $2, $3::timestamptz - i * INTERVAL '1 millisecond'
			FROM generate_series(1, $4::int) i
		`, prefix, state, time.Now().UTC().Add(expires), n)
		require.NoError(t, err)
	}
	count := func(where string) (n int) {
		t.Helper()
		require.NoError(t, svc.Pool.QueryRow(ctx, `SELECT count(*) FROM auth_codes WHERE `+where).Scan(&n))
		return n
	}

	fill("used", StateUsed, 3, -2*time.Hour)
	fill("late", StatePending, 3, -2*time.Hour)
	fill("recent", StateUsed, 3, -time.Minute)
	begin()
	require.Equal(t, 4, count("true"), "only what expired more than an hour ago goes")

	fill("approved", StateApproved, 3, -time.Minute)
	fill("many", StatePending, maxWaiting, 0)
	last := begin()
	require.Equal(t, maxWaiting, count("state = 'PENDING'"))
	require.Zero(t, count("request_id IN ('many9999', 'many10000')"), "the oldest go first")
	require.Equal(t, 1, count("request_id = 'many9998'"))
	require.Equal(t, 1, count("request_id = '"+last+"'"))
	require.Equal(t, 6, count("state <> 'PENDING'"), "an approved login is not waiting any more")
}

func TestLoginLifecycleWithPostgres(t *testing.T) {
	svc, ctx := newPostgresService(t)
	verifier, challenge := testPKCEPair()
	redirect := "http://127.0.0.1:48123/callback"
	clientState := "client-state"
	fingerprint := "fp-" + randomHex(t, 6)

	begin, err := svc.Begin(ctx, "host-a", fingerprint, challenge, redirect, clientState)
	require.NoError(t, err)
	require.Contains(t, begin.AuthorizeURL, "request_id="+begin.RequestID)

	req, err := svc.GetRequest(ctx, begin.RequestID)
	require.NoError(t, err)
	require.Equal(t, "host-a", req.Hostname)
	require.Equal(t, fingerprint, req.Fingerprint)
	require.Equal(t, StatePending, req.State)

	approved, err := svc.Approve(ctx, begin.RequestID, "owner@example.com")
	require.NoError(t, err)
	require.Equal(t, redirect, approved.RedirectURI)
	require.Equal(t, clientState, approved.ClientState)
	require.NotEmpty(t, approved.Code)

	exchanged, err := svc.Exchange(ctx, approved.Code, verifier, redirect)
	require.NoError(t, err)
	require.NotEmpty(t, exchanged.Token)
	require.Equal(t, fingerprint, exchanged.DeviceID)

	deviceID, err := svc.DeviceFromBearer(ctx, exchanged.Token)
	require.NoError(t, err)
	require.Equal(t, fingerprint, deviceID)

	_, err = svc.Exchange(ctx, approved.Code, verifier, redirect)
	require.Error(t, err)
	require.ErrorContains(t, err, "state USED")
}

func TestDevicesOfARemovedOwnerAreRefused(t *testing.T) {
	svc, ctx := newPostgresService(t)
	login := func(fingerprint, approvedBy string) string {
		t.Helper()
		verifier, challenge := testPKCEPair()
		redirect := "http://127.0.0.1:48128/callback"
		begin, err := svc.Begin(ctx, "host", fingerprint, challenge, redirect, "state")
		require.NoError(t, err)
		approved, err := svc.Approve(ctx, begin.RequestID, approvedBy)
		require.NoError(t, err)
		exchanged, err := svc.Exchange(ctx, approved.Code, verifier, redirect)
		require.NoError(t, err)
		return exchanged.Token
	}
	mine, theirs, before := login("fp-mine", "Owner@Example.com"), login("fp-theirs", "second@example.com"), login("fp-before", "")
	refused := func(token string) bool {
		t.Helper()
		_, err := svc.DeviceFromBearer(ctx, token)
		if err != nil {
			require.ErrorIs(t, err, ErrUnknownToken)
		}
		return err != nil
	}

	for _, tc := range []struct {
		owners []string
		theirs bool
	}{
		{nil, false},
		{[]string{"owner@example.com", "SECOND@example.com"}, false},
		{[]string{"owner@example.com"}, true},
		{[]string{"owner@example.com", "second@example.com"}, false},
	} {
		svc.OwnerEmails = tc.owners
		require.False(t, refused(mine), "%v", tc.owners)
		require.False(t, refused(before), "%v", tc.owners)
		require.Equal(t, tc.theirs, refused(theirs), "%v", tc.owners)
	}

	svc.OwnerEmails = []string{"owner@example.com"}
	require.False(t, refused(login("fp-theirs", "owner@example.com")), "a new approval counts")
	require.True(t, refused(theirs), "and only for its own token")
}

func TestExchangeRejectsInvalidInputsWithoutConsumingCode(t *testing.T) {
	svc, ctx := newPostgresService(t)
	verifier, challenge := testPKCEPair()
	redirect := "http://127.0.0.1:48124/callback"
	begin, err := svc.Begin(ctx, "host-b", "fp-"+randomHex(t, 6), challenge, redirect, "state-b")
	require.NoError(t, err)
	approved, err := svc.Approve(ctx, begin.RequestID, "owner@example.com")
	require.NoError(t, err)

	_, err = svc.Exchange(ctx, approved.Code, "wrong-verifier", redirect)
	require.Error(t, err)
	require.ErrorContains(t, err, "pkce verification failed")

	_, err = svc.Exchange(ctx, approved.Code, verifier, "http://127.0.0.1:48125/callback")
	require.Error(t, err)
	require.ErrorContains(t, err, "redirect_uri mismatch")

	exchanged, err := svc.Exchange(ctx, approved.Code, verifier, redirect)
	require.NoError(t, err)
	require.NotEmpty(t, exchanged.Token)
}

func TestExchangeExpiresApprovedCode(t *testing.T) {
	svc, ctx := newPostgresService(t)
	verifier, challenge := testPKCEPair()
	redirect := "http://127.0.0.1:48126/callback"
	code := "code-" + randomHex(t, 8)
	_, err := svc.Pool.Exec(ctx, `
		INSERT INTO auth_codes(
			request_id, code, code_challenge, code_challenge_method,
			redirect_uri, client_state, hostname, fingerprint, state,
			expires_at, approved_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, "req-"+randomHex(t, 8), code, challenge, challengeMethod,
		redirect, "state-c", "host-c", "fp-"+randomHex(t, 6),
		StateApproved, time.Now().UTC().Add(-time.Minute), time.Now().UTC().Add(-2*time.Minute))
	require.NoError(t, err)

	_, err = svc.Exchange(ctx, code, verifier, redirect)
	require.Error(t, err)
	require.ErrorContains(t, err, "code expired")

	var state string
	err = svc.Pool.QueryRow(ctx, `SELECT state FROM auth_codes WHERE code = $1`, code).Scan(&state)
	require.NoError(t, err)
	require.Equal(t, StateExpired, state)
}

func TestExchangeCodeSingleUseUnderConcurrency(t *testing.T) {
	svc, ctx := newPostgresService(t)
	verifier, challenge := testPKCEPair()
	redirect := "http://127.0.0.1:48127/callback"
	fingerprint := "fp-" + randomHex(t, 6)
	begin, err := svc.Begin(ctx, "host-d", fingerprint, challenge, redirect, "state-d")
	require.NoError(t, err)
	approved, err := svc.Approve(ctx, begin.RequestID, "owner@example.com")
	require.NoError(t, err)

	const attempts = 8
	start := make(chan struct{})
	results := make(chan ExchangeResult, attempts)
	errs := make(chan error, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := svc.Exchange(ctx, approved.Code, verifier, redirect)
			if err != nil {
				errs <- err
				return
			}
			results <- res
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	require.Len(t, results, 1)
	require.Len(t, errs, attempts-1)
	for err := range errs {
		require.ErrorContains(t, err, "state USED")
	}

	var tokenRows int
	err = svc.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM device_tokens WHERE device_id = $1`, fingerprint).Scan(&tokenRows)
	require.NoError(t, err)
	require.Equal(t, 1, tokenRows)
}

func newPostgresService(t *testing.T) (*Service, context.Context) {
	t.Helper()
	dbURL := os.Getenv("PROSA_TEST_PG_URL")
	if dbURL == "" {
		t.Skip("set PROSA_TEST_PG_URL to run Postgres auth integration tests")
	}
	ctx := context.Background()
	adminPool, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err)

	schema := "auth_test_" + randomHex(t, 8)
	_, err = adminPool.Exec(ctx, `CREATE SCHEMA `+schema)
	require.NoError(t, err)

	cfg, err := pgxpool.ParseConfig(dbURL)
	require.NoError(t, err)
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)

	t.Cleanup(func() {
		pool.Close()
		_, _ = adminPool.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
		adminPool.Close()
	})

	applyServerMigrations(t, ctx, pool)

	return &Service{
		Pool:         pool,
		PanelBaseURL: "http://panel.test",
		ExpiresIn:    time.Minute,
	}, ctx
}

func applyServerMigrations(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	entries, err := fs.ReadDir(serverMigrations.FS, ".")
	require.NoError(t, err)

	var ups []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".up.sql") {
			ups = append(ups, name)
		}
	}
	sort.Strings(ups)

	for _, name := range ups {
		body, err := fs.ReadFile(serverMigrations.FS, name)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, string(body))
		require.NoErrorf(t, err, "apply %s", name)

		version, err := serverMigrationVersion(name)
		require.NoError(t, err)
		_, err = pool.Exec(
			ctx,
			`INSERT INTO schema_migrations(version) VALUES ($1) ON CONFLICT DO NOTHING`,
			version,
		)
		require.NoErrorf(t, err, "record %s", name)
	}
}

func serverMigrationVersion(name string) (int, error) {
	underscore := strings.Index(name, "_")
	if underscore <= 0 {
		return 0, strconv.ErrSyntax
	}
	return strconv.Atoi(name[:underscore])
}

func testPKCEPair() (verifier, challenge string) {
	verifier = "test-verifier"
	h := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(h[:])
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return hex.EncodeToString(b)
}

func TestBeginPreservesLivePendingRequestsAtCapacity(t *testing.T) {
	svc, ctx := newPostgresService(t)
	_, err := svc.Pool.Exec(ctx, `
        INSERT INTO auth_codes(request_id, code_challenge, redirect_uri, client_state, hostname, fingerprint, state, expires_at)
        SELECT 'waiting' || i, 'ch', 'http://127.0.0.1:1/callback', 'state', 'host', 'fp', 'PENDING', now() + interval '30 seconds'
        FROM generate_series(1, $1::int) i`, maxWaiting)
	require.NoError(t, err)
	_, err = svc.Begin(ctx, "other", "fp", "ch", "http://127.0.0.1:1/callback", "state")
	require.ErrorIs(t, err, ErrTooManyLogins)
	var n int
	require.NoError(t, svc.Pool.QueryRow(ctx, `SELECT count(*) FROM auth_codes WHERE request_id LIKE 'waiting%'`).Scan(&n))
	require.Equal(t, maxWaiting, n)
}
