package auth

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
)

// The panel names the person it speaks for, and the organization they are in.
const (
	EmailHeader        = "Prosa-Email"
	OrganizationHeader = "Prosa-Organization"
)

// Roles in an organization. They say what someone may change, never what they
// may read, but for the figures.
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Levels of what one person sees of another.
const (
	SeeFigures  = "figures"
	SeeSessions = "sessions"
)

var (
	// ErrUnknownPerson is for an address that has no access.
	ErrUnknownPerson = connect.NewError(connect.CodeUnauthenticated, errors.New("this address has no access"))
	// ErrNoOrganization is for someone who is not in the organization they name.
	ErrNoOrganization = connect.NewError(connect.CodeFailedPrecondition, errors.New("you are not in this organization"))

	errCredentials = connect.NewError(connect.CodeUnauthenticated, errors.New("missing or malformed Authorization header"))
	errRefused     = connect.NewError(connect.CodePermissionDenied, errors.New("you cannot do this"))
)

// Caller is who makes a call.
type Caller struct {
	Email        string // set when it is the panel
	Person       string
	Organization string
	Role         string
	Founder      bool // they run the server
	Device       string
	App          string
	Token        string // the hash of the one a device or app called with
}

type callerKey struct{}

// CallerFrom returns who makes the call. The zero value may read nothing.
func CallerFrom(ctx context.Context) Caller {
	c, _ := ctx.Value(callerKey{}).(Caller)
	return c
}

// WithCaller is for the interceptor and tests.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// Interceptor finds out who calls and refuses what Rules does not allow them.
func Interceptor(svc *Service) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			c, err := svc.Caller(ctx, req.Spec().Procedure, req.Header())
			if err != nil {
				return nil, err
			}
			return next(WithCaller(ctx, c), req)
		}
	}
}

// Caller resolves the credentials of a call to a procedure or route.
func (s *Service) Caller(ctx context.Context, procedure string, h http.Header) (Caller, error) {
	rule, known := Rules[procedure]
	if !known {
		slog.Error("procedure without a rule", "procedure", procedure)
		return Caller{}, errRefused
	}
	if rule.Public {
		return Caller{}, nil
	}
	c, err := s.resolve(ctx, rule, h)
	var refused *connect.Error
	switch {
	case err == nil, errors.As(err, &refused):
		return c, err
	case errors.Is(err, ErrUnknownToken):
		return Caller{}, connect.NewError(connect.CodeUnauthenticated, ErrUnknownToken)
	case ctx.Err() != nil:
		return Caller{}, connect.NewError(connect.CodeCanceled, ctx.Err())
	default:
		slog.Error("caller not resolved", "err", err)
		return Caller{}, connect.NewError(connect.CodeInternal, errors.New("could not check who you are"))
	}
}

func (s *Service) resolve(ctx context.Context, rule Rule, h http.Header) (Caller, error) {
	header := h.Get("Authorization")
	if tok, ok := schemeToken(header, "admin "); ok {
		switch {
		case !s.IsAdminToken(tok):
			return Caller{}, connect.NewError(connect.CodeUnauthenticated, errors.New("admin token mismatch"))
		case rule.Panel == NoPanel:
			return Caller{}, errRefused
		case rule.Panel == PanelItself:
			return Caller{}, nil
		}
		c, err := s.personFromEmail(ctx, h.Get(EmailHeader), h.Get(OrganizationHeader), rule.Panel == AnyPerson || rule.Panel == Founder)
		switch {
		case err != nil:
			return Caller{}, err
		case rule.Panel == Founder && !c.Founder,
			rule.Panel == Owner && c.Role != RoleOwner,
			rule.Panel == Admin && c.Role != RoleOwner && c.Role != RoleAdmin:
			return Caller{}, errRefused
		}
		return c, nil
	}
	if tok, ok := schemeToken(header, "app "); ok {
		if !rule.App {
			return Caller{}, connect.NewError(connect.CodePermissionDenied, errors.New("app token cannot access this procedure"))
		}
		return s.appFromBearer(ctx, tok)
	}
	tok, ok := schemeToken(header, "bearer ")
	if !ok {
		return Caller{}, errCredentials
	}
	c, err := s.deviceFromBearer(ctx, tok)
	if err == nil && !rule.Device {
		return Caller{}, errRefused
	}
	return c, err
}

// personFromEmail finds the person and their place in an organization. Without an
// ID it is the first organization they joined.
// anywhere accepts someone who is not in the one they name.
func (s *Service) personFromEmail(ctx context.Context, email, organization string, anywhere bool) (Caller, error) {
	email = NormalEmail(email)
	if email == "" {
		return Caller{}, ErrUnknownPerson
	}
	c := Caller{Email: email}
	err := s.Pool.QueryRow(ctx, `
		SELECT e.person_id, p.founder, COALESCE(op.organization_id, ''), COALESCE(op.role, '')
		FROM person_emails e
		JOIN people p ON p.id = e.person_id
		LEFT JOIN organization_people op ON op.person_id = e.person_id AND op.left_at IS NULL AND ($2 = '' OR op.organization_id = $2 OR $3)
		WHERE e.email = $1
		ORDER BY op.organization_id = $2 DESC, op.joined_at, op.organization_id
		LIMIT 1`, email, organization, anywhere).Scan(&c.Person, &c.Founder, &c.Organization, &c.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Caller{}, ErrUnknownPerson
	}
	if err != nil {
		return Caller{}, err
	}
	if c.Organization == "" {
		if anywhere {
			return c, nil
		}
		return Caller{}, ErrNoOrganization
	}
	return c, nil
}

// Look returns the caller with the role they have in db, and what they see there.
// In a transaction that then reads, both are of the moment of what is read. A
// token has its own person's sessions and nothing of others, since it stays in
// files and programs.
func (c Caller) Look(ctx context.Context, db Querier) (Caller, Scope, error) {
	if c.Organization == "" {
		return c, Scope{}, nil
	}
	err := db.QueryRow(ctx, `SELECT role FROM organization_people WHERE organization_id = $1 AND person_id = $2 AND left_at IS NULL`,
		c.Organization, c.Person).Scan(&c.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Caller{}, Scope{}, ErrNoOrganization
	}
	scope := Scope{Organization: c.Organization, Person: c.Person, Own: true}
	if err != nil || c.Token != "" {
		return c, scope, err
	}
	rows, err := db.Query(ctx, `SELECT seen, sessions FROM `+Sight+` sight
		WHERE organization_id = $1 AND viewer = $2 ORDER BY seen`, c.Organization, c.Person)
	if err != nil {
		return Caller{}, Scope{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var sessions bool
		if err := rows.Scan(&id, &sessions); err != nil {
			return Caller{}, Scope{}, err
		}
		if sessions {
			scope.Read = append(scope.Read, id)
		} else {
			scope.Figures = append(scope.Figures, id)
		}
	}
	return c, scope, rows.Err()
}

// Sight has a row for each person who sees something of another one, and whether
// that includes what their sessions say. It is the only place that knows the
// rules. Someone who left sees nothing, and is still seen.
const Sight = `(
	SELECT organization_id, viewer, seen, bool_or(sessions) AS sessions
	FROM (
		SELECT a.organization_id, mine.person_id AS viewer, theirs.person_id AS seen, a.level = 'sessions' AS sessions
		FROM team_access a
		JOIN team_people mine ON mine.team_id = a.viewer_team
		JOIN organization_people me ON me.organization_id = a.organization_id AND me.person_id = mine.person_id AND me.left_at IS NULL
		JOIN team_people theirs ON theirs.team_id = a.seen_team
		UNION ALL
		SELECT me.organization_id, me.person_id, theirs.person_id, FALSE
		FROM organization_people me
		JOIN organization_people theirs ON theirs.organization_id = me.organization_id
		WHERE me.left_at IS NULL AND me.role IN ('owner', 'admin')
	) pairs
	WHERE viewer <> seen
	GROUP BY organization_id, viewer, seen
)`

// Stamp changes with what the scope shows.
func (s Scope) Stamp() string {
	read, figures := slices.Clone(s.Read), slices.Clone(s.Figures)
	slices.Sort(read)
	slices.Sort(figures)
	return HashBearer(strings.Join([]string{s.Organization, s.Person, strings.Join(read, ","), strings.Join(figures, ",")}, "|"))[:16]
}

// NormalEmail is how an address is stored.
func NormalEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// deviceFromBearer refuses a device of the owner of the server when the address that
// approved it is no longer one of theirs. Anyone else is in or out by their place in
// the organization.
func (s *Service) deviceFromBearer(ctx context.Context, bearer string) (Caller, error) {
	return s.fromToken(ctx, `
		SELECT d.id, '', d.person_id, p.founder, d.organization_id, op.role
		FROM device_tokens t
		JOIN devices d ON d.id = t.device_id
		JOIN people p ON p.id = d.person_id
		JOIN organization_people op ON op.organization_id = d.organization_id AND op.person_id = d.person_id AND op.left_at IS NULL
		WHERE t.token_hash = $1 AND t.revoked_at IS NULL
		  AND (NOT p.founder OR t.approved_by = '' OR cardinality($2::text[]) = 0 OR lower(t.approved_by) = ANY($2))`, bearer, s.owners())
}

func (s *Service) owners() []string {
	out := []string{}
	for _, email := range s.OwnerEmails {
		out = append(out, NormalEmail(email))
	}
	return out
}

func (s *Service) appFromBearer(ctx context.Context, bearer string) (Caller, error) {
	c, err := s.fromToken(ctx, `
		SELECT '', a.id, a.person_id, p.founder, a.organization_id, op.role
		FROM app_tokens a
		JOIN people p ON p.id = a.person_id
		JOIN organization_people op ON op.organization_id = a.organization_id AND op.person_id = a.person_id AND op.left_at IS NULL
		WHERE a.token_hash = $1 AND a.revoked_at IS NULL`, bearer)
	if err != nil {
		return Caller{}, err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE app_tokens SET last_used_at = NOW() WHERE id = $1`, c.App)
	return c, err
}

func (s *Service) fromToken(ctx context.Context, query, bearer string, more ...any) (Caller, error) {
	var c Caller
	err := s.Pool.QueryRow(ctx, query, append([]any{HashBearer(bearer)}, more...)...).Scan(&c.Device, &c.App, &c.Person, &c.Founder, &c.Organization, &c.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Caller{}, ErrUnknownToken
	}
	c.Token = HashBearer(bearer)
	return c, err
}

// Hold makes changes to an organization wait for this transaction, and looks again
// if the person is in it. Whatever lets somebody in or writes sessions does this
// before any other lock, so that a removal is over for all of them and none wait
// for each other.
func Hold(ctx context.Context, tx pgx.Tx, organization, person string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(5, hashtext($1))`, organization); err != nil {
		return err
	}
	var in bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM organization_people WHERE organization_id = $1 AND person_id = $2 AND left_at IS NULL
		)`, organization, person).Scan(&in); err != nil {
		return err
	}
	if !in {
		return ErrNoOrganization
	}
	return nil
}

// IsAdminToken compares in constant time.
func (s *Service) IsAdminToken(tok string) bool {
	if s.AdminToken == "" {
		slog.Error("admin auth attempted but PROSA_ADMIN_TOKEN is not configured")
		return false
	}
	return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.AdminToken)) == 1
}

// schemeToken takes the token out of "<Scheme> <token>".
func schemeToken(h, scheme string) (string, bool) {
	if len(h) <= len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return "", false
	}
	tok := strings.TrimSpace(h[len(scheme):])
	return tok, tok != ""
}

// NameOf is what to call someone: their name, or their address without one.
func NameOf(name, email string) string {
	before, _, _ := strings.Cut(email, "@")
	return cmp.Or(name, before, "Someone")
}
