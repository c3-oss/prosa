package handlers

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/storage"
)

// OrganizationsHandler implements OrganizationsService.
type OrganizationsHandler struct {
	prosav1connect.UnimplementedOrganizationsServiceHandler
	Pool *pgxpool.Pool
	Obj  *storage.ObjectStore
}

func NewOrganizationsHandler(pool *pgxpool.Pool, obj *storage.ObjectStore) *OrganizationsHandler {
	return &OrganizationsHandler{Pool: pool, Obj: obj}
}

// addressIn is the address that an organization knows a person by. The others
// they have are not its business.
func addressIn(organization, person string) string {
	return `COALESCE((SELECT email FROM organization_people WHERE organization_id = ` + organization + ` AND person_id = ` + person + `), '')`
}

// nameIn is what an organization calls a person p. Two people with one name are
// told apart by their addresses, wherever they are named. So is one whose name has
// an address in it, which can be that of someone else.
func nameIn(organization string) string {
	email := addressIn(organization, "p.id")
	other := `EXISTS (SELECT 1 FROM people q JOIN organization_people oq ON oq.person_id = q.id
		WHERE oq.organization_id = ` + organization + ` AND q.id <> p.id AND lower(`
	return `CASE
		WHEN p.name = '' AND ` + other + `COALESCE(NULLIF(q.name, ''), split_part(oq.email, '@', 1))) = split_part(` + email + `, '@', 1)) THEN ` + email + `
		WHEN p.name = '' THEN split_part(` + email + `, '@', 1)
		WHEN p.name LIKE '%@%' OR ` + other + `q.name) = lower(p.name)) THEN p.name || ' (' || ` + email + ` || ')'
		ELSE p.name END`
}

// personIn is a person p as an organization knows them: their ID, name and address.
func personIn(organization string) string {
	return `p.id, ` + nameIn(organization) + ` AS name, ` + addressIn(organization, "p.id")
}

// These change when what a form about a person or a team says has changed. Those
// put in a team come under its rules, so the rules count too.
const (
	personVersion = `md5(jsonb_build_array(op.role, extract(epoch FROM op.joined_at), extract(epoch FROM op.left_at), ARRAY(SELECT team_id FROM team_people WHERE organization_id = op.organization_id AND person_id = op.person_id ORDER BY team_id))::text)`
	teamVersion   = `md5(jsonb_build_array(t.name, ARRAY(SELECT person_id FROM team_people JOIN organization_people op USING (organization_id, person_id) WHERE team_id = t.id AND op.left_at IS NULL ORDER BY person_id),
		ARRAY(SELECT jsonb_build_array(viewer_team, seen_team, level) FROM team_access WHERE t.id IN (viewer_team, seen_team) ORDER BY viewer_team, seen_team))::text)`
)

// audience changes with who sees the sessions of a person, and how much.
func audience(ctx context.Context, db querier, organization, person string) (string, error) {
	var out string
	err := db.QueryRow(ctx, `SELECT md5(COALESCE(string_agg(viewer || ' ' || sessions, ',' ORDER BY viewer), ''))
		FROM `+auth.Sight+` sight WHERE organization_id = $1 AND seen = $2`, organization, person).Scan(&out)
	return out, err
}

func scanPerson(row pgx.CollectableRow, more ...any) (*prosav1.Person, error) {
	var p prosav1.Person
	err := row.Scan(append([]any{&p.Id, &p.Name, &p.Email}, more...)...)
	p.Name = auth.NameOf(p.Name, p.Email)
	return &p, err
}

func collect[T any](ctx context.Context, db querier, scan pgx.RowToFunc[T], query string, args ...any) ([]T, error) {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

func optionalTime(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

// SignIn finds or makes the person behind verified addresses. On a server that is
// not open, someone needs an organization, an invitation or a place in
// PROSA_OWNER_EMAILS.
func (h *OrganizationsHandler) SignIn(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceSignInRequest]) (*connect.Response[prosav1.OrganizationsServiceSignInResponse], error) {
	out := &prosav1.OrganizationsServiceSignInResponse{}
	emails, owned := normalEmails(req.Msg.Emails), normalEmails(req.Msg.OwnerEmails)
	name := cleanName(req.Msg.Name)
	err := pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		// Two sign-ins at a time must not make two people of one.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(3, 0)`); err != nil {
			return err
		}
		if len(owned) > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO person_emails(email, person_id)
				SELECT email, p.id FROM unnest($1::text[]) AS email, people p WHERE p.founder ON CONFLICT DO NOTHING`, owned); err != nil {
				return err
			}
			// The organization that was there before them learns this address only.
			if _, err := tx.Exec(ctx, `UPDATE organization_people op
				SET email = (SELECT email FROM person_emails WHERE person_id = p.id AND email = ANY($1) ORDER BY array_position($1, email) LIMIT 1)
				FROM people p WHERE p.id = op.person_id AND p.founder AND op.email IS NULL`, owned); err != nil {
				return err
			}
			emails = normalEmails(append(owned, emails...))
		}
		err := tx.QueryRow(ctx, `
			SELECT e.email, p.id FROM person_emails e JOIN people p ON p.id = e.person_id
			WHERE e.email = ANY($1) AND (
				$2 OR p.founder
				OR EXISTS (SELECT 1 FROM organization_people op WHERE op.person_id = p.id AND op.left_at IS NULL)
				OR EXISTS (SELECT 1 FROM invitations i WHERE i.email = ANY($1))
			)
			ORDER BY array_position($1, e.email) LIMIT 1`, emails, req.Msg.Open).Scan(&out.Email, &out.PersonId)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT email FROM invitations WHERE email = ANY($1) ORDER BY array_position($1, email) LIMIT 1`, emails).Scan(&out.Email)
			if errors.Is(err, pgx.ErrNoRows) {
				if !req.Msg.Open || len(emails) == 0 {
					return nil
				}
				out.Email, err = emails[0], nil
			}
			if err != nil {
				return err
			}
			err = tx.QueryRow(ctx, `INSERT INTO people(id, name) VALUES ($1, $2) RETURNING id`, newID("person"), name).Scan(&out.PersonId)
		}
		if err != nil {
			return err
		}
		// An invitation to another address of theirs is for them too.
		if _, err := tx.Exec(ctx, `INSERT INTO person_emails(email, person_id)
			SELECT email, $2 FROM unnest($1::text[]) AS email WHERE email = $3 OR email IN (SELECT email FROM invitations) ON CONFLICT DO NOTHING`,
			emails, out.PersonId, out.Email); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE people SET name = $2 WHERE id = $1 AND name = '' AND $2 <> ''`, out.PersonId, name)
		return err
	})
	if err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(out), nil
}

// ListAccounts is for the development login.
func (h *OrganizationsHandler) ListAccounts(ctx context.Context, _ *connect.Request[prosav1.OrganizationsServiceListAccountsRequest]) (*connect.Response[prosav1.OrganizationsServiceListAccountsResponse], error) {
	people := map[string]*prosav1.Account{}
	out := &prosav1.OrganizationsServiceListAccountsResponse{}
	_, err := collect(ctx, h.Pool, func(row pgx.CollectableRow) (struct{}, error) {
		var id, name, email string
		var place prosav1.AccountPlace
		if err := row.Scan(&id, &name, &email, &place.OrganizationId, &place.Organization, &place.Role, &place.Teams, &place.People, &place.Invited); err != nil {
			return struct{}{}, err
		}
		if people[id] == nil {
			people[id] = &prosav1.Account{Email: email, Name: auth.NameOf(name, email)}
			out.Accounts = append(out.Accounts, people[id])
		}
		people[id].Places = append(people[id].Places, &place)
		return struct{}{}, nil
	}, `
		SELECT * FROM (
			SELECT `+personIn("o.id")+` AS email, o.id AS organization_id, o.name AS organization, op.role,
			       ARRAY(SELECT t.name FROM team_people tp JOIN teams t ON t.id = tp.team_id WHERE tp.organization_id = o.id AND tp.person_id = p.id ORDER BY lower(t.name)) AS teams,
			       (SELECT COUNT(*) FROM organization_people c WHERE c.organization_id = o.id AND c.left_at IS NULL) AS people, FALSE AS invited
			FROM organization_people op JOIN people p ON p.id = op.person_id JOIN organizations o ON o.id = op.organization_id
			WHERE op.left_at IS NULL
			UNION ALL
			SELECT i.email, '', i.email, o.id, o.name, i.role,
			       ARRAY(SELECT name FROM teams WHERE id = ANY(i.team_ids) ORDER BY lower(name)), 0, TRUE
			FROM invitations i JOIN organizations o ON o.id = i.organization_id
			WHERE NOT EXISTS (SELECT 1 FROM person_emails e JOIN organization_people op ON op.person_id = e.person_id AND op.left_at IS NULL WHERE e.email = i.email)
			UNION ALL
			SELECT p.id, p.name, (SELECT MIN(email) FROM person_emails WHERE person_id = p.id), '', '', '', '{}', 0, FALSE
			FROM people p
			WHERE NOT EXISTS (SELECT 1 FROM organization_people WHERE person_id = p.id AND left_at IS NULL)
			  AND NOT EXISTS (SELECT 1 FROM invitations i JOIN person_emails e USING (email) WHERE e.person_id = p.id)
		) accounts
		WHERE email <> ''
		ORDER BY lower(organization), array_position(ARRAY['owner', 'admin', 'member'], role), lower(name), email`)
	if err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(out), nil
}

// LookAtInvitation answers the same for a link that was used, withdrawn or never
// made.
func (h *OrganizationsHandler) LookAtInvitation(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceLookAtInvitationRequest]) (*connect.Response[prosav1.OrganizationsServiceLookAtInvitationResponse], error) {
	out := &prosav1.OrganizationsServiceLookAtInvitationResponse{}
	list, err := invitations(ctx, h.Pool, `i.secret = $1`, req.Msg.Secret)
	if err != nil {
		return nil, asConnect(err)
	}
	if len(list) == 1 {
		out.OrganizationName, out.InvitedBy, out.Email = list[0].OrganizationName, list[0].InvitedBy, list[0].Email
	}
	return connect.NewResponse(out), nil
}

// Me is who the caller is, where they are and whom they see there.
func (h *OrganizationsHandler) Me(ctx context.Context, _ *connect.Request[prosav1.OrganizationsServiceMeRequest]) (*connect.Response[prosav1.OrganizationsServiceMeResponse], error) {
	out := &prosav1.OrganizationsServiceMeResponse{}
	if err := look(ctx, h.Pool, func(tx pgx.Tx, caller auth.Caller, scope auth.Scope) error {
		return me(ctx, tx, caller, scope, out)
	}); err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(out), nil
}

func me(ctx context.Context, db querier, caller auth.Caller, scope auth.Scope, out *prosav1.OrganizationsServiceMeResponse) error {
	out.Person = &prosav1.Person{Id: caller.Person, Role: caller.Role, Email: caller.Email}
	err := db.QueryRow(ctx, `SELECT name, founder, NOT EXISTS (SELECT 1 FROM people WHERE id <> $1), EXISTS (SELECT 1 FROM devices WHERE person_id = $1)
		FROM people WHERE id = $1`, caller.Person).Scan(&out.Person.Name, &out.Founder, &out.OnlyPerson, &out.Connected)
	if err != nil {
		return err
	}
	out.Person.Name = auth.NameOf(out.Person.Name, caller.Email)
	var version int64
	if out.Organizations, err = collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Organization, error) {
		o, seen, err := scanOrganization(row)
		if err == nil && o.Id == caller.Organization {
			out.Organization, version = o, seen
		}
		return o, err
	}, organizationsQuery+` WHERE op.person_id = $1 AND op.left_at IS NULL ORDER BY op.joined_at, o.id`, caller.Person); err != nil {
		return err
	}
	if out.Invitations, err = invitations(ctx, db, `i.email IN (SELECT email FROM person_emails WHERE person_id = $1)`, caller.Person); err != nil {
		return err
	}
	if err := describeInvitations(ctx, db, out.Invitations); err != nil {
		return err
	}
	if out.Organization == nil {
		return nil
	}
	out.Stamp = fmt.Sprintf("%s-%d", scope.Stamp(), version)
	if err := newViewers(ctx, db, caller, out); err != nil {
		return err
	}
	if len(scope.Read)+len(scope.Figures) == 0 {
		return nil
	}
	if out.People, err = people(ctx, db, caller, scope, `p.id = ANY($2)`, slices.Concat(scope.Read, scope.Figures)); err != nil {
		return err
	}
	if out.Teams, err = teams(ctx, db, caller.Organization); err != nil {
		return err
	}
	for _, t := range out.Teams {
		t.PersonIds = slices.DeleteFunc(t.PersonIds, func(id string) bool { return id != caller.Person && levelOf(scope, id) == "" })
	}
	out.Teams = slices.DeleteFunc(out.Teams, func(t *prosav1.Team) bool {
		return !slices.ContainsFunc(t.PersonIds, func(id string) bool { return id != caller.Person })
	})
	return nil
}

// organizationsQuery lists the organizations o of a membership op.
var organizationsQuery = `
	SELECT o.id, o.name, op.role,
	       (SELECT COUNT(*) FROM organization_people c WHERE c.organization_id = o.id AND c.left_at IS NULL),
	       ` + auth.Shared("o.id", "op.person_id") + `,
	       COALESCE((SELECT c.email FROM organization_people c WHERE c.organization_id = o.id AND c.role = 'owner' AND c.left_at IS NULL ORDER BY c.joined_at, c.person_id LIMIT 1), ''),
	       o.seen_version
	FROM organization_people op JOIN organizations o ON o.id = op.organization_id`

func scanOrganization(row pgx.CollectableRow) (*prosav1.Organization, int64, error) {
	var o prosav1.Organization
	var version int64
	err := row.Scan(&o.Id, &o.Name, &o.Role, &o.People, &o.Shared, &o.Owner, &version)
	return &o, version, err
}

func levelOf(scope auth.Scope, person string) string {
	switch {
	case slices.Contains(scope.Read, person):
		return auth.SeeSessions
	case slices.Contains(scope.Figures, person):
		return auth.SeeFigures
	}
	return ""
}

// people lists those of the caller's organization that a condition on p.id picks,
// with $2 for its value.
func people(ctx context.Context, db querier, caller auth.Caller, scope auth.Scope, cond string, value any) ([]*prosav1.Person, error) {
	return collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Person, error) {
		var role string
		var teams []string
		var joined time.Time
		var left *time.Time
		var version string
		p, err := scanPerson(row, &role, &teams, &joined, &left, &version)
		if err != nil {
			return nil, err
		}
		p.Role, p.TeamIds, p.JoinedAt, p.LeftAt = role, teams, timestamppb.New(joined), optionalTime(left)
		p.Level, p.Version = levelOf(scope, p.Id), version
		return p, nil
	}, `
		SELECT `+personIn("$1")+` AS email, op.role,
		       ARRAY(SELECT team_id FROM team_people tp WHERE tp.organization_id = op.organization_id AND tp.person_id = p.id ORDER BY team_id),
		       op.joined_at, op.left_at, `+personVersion+`
		FROM organization_people op JOIN people p ON p.id = op.person_id
		WHERE op.organization_id = $1 AND `+cond+`
		ORDER BY op.left_at IS NOT NULL, lower(`+nameIn("$1")+`), p.id`,
		caller.Organization, value)
}

func teams(ctx context.Context, db querier, organization string) ([]*prosav1.Team, error) {
	return collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Team, error) {
		var t prosav1.Team
		return &t, row.Scan(&t.Id, &t.Name, &t.PersonIds, &t.Version)
	}, `
		SELECT t.id, t.name, ARRAY(SELECT person_id FROM team_people WHERE team_id = t.id ORDER BY person_id), `+teamVersion+`
		FROM teams t WHERE t.organization_id = $1 ORDER BY lower(t.name)`, organization)
}

func invitations(ctx context.Context, db querier, cond string, values ...any) ([]*prosav1.Invitation, error) {
	return collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Invitation, error) {
		var i prosav1.Invitation
		var at time.Time
		var name, email string
		err := row.Scan(&i.Id, &i.Secret, &i.Email, &i.Role, &i.TeamIds, &i.TeamNames, &at, &i.OrganizationId, &i.OrganizationName, &name, &email)
		i.InvitedBy, i.CreatedAt = auth.NameOf(name, email), timestamppb.New(at)
		return &i, err
	}, `
		SELECT i.id, i.secret, i.email, i.role, i.team_ids,
		       ARRAY(SELECT name FROM teams WHERE organization_id = i.organization_id AND id = ANY(i.team_ids) ORDER BY lower(name)),
		       i.created_at, o.id, o.name, `+nameIn("o.id")+`, `+addressIn("o.id", "p.id")+`
		FROM invitations i JOIN organizations o ON o.id = i.organization_id JOIN people p ON p.id = i.invited_by
		WHERE `+cond+` ORDER BY i.created_at, i.id`, values...)
}

// describeInvitations says who will see the sessions of someone who accepts.
func describeInvitations(ctx context.Context, db querier, list []*prosav1.Invitation) error {
	for _, i := range list {
		slices.Sort(i.TeamIds)
		terms := sha256.New()
		fmt.Fprintf(terms, "%q %q %q %q\n", i.OrganizationName, i.Role, i.TeamIds, i.TeamNames)
		if _, err := collect(ctx, db, func(row pgx.CollectableRow) (struct{}, error) {
			var sessions bool
			p, err := scanPerson(row, &sessions)
			if err != nil {
				return struct{}{}, err
			}
			fmt.Fprintf(terms, "%q %v\n", p.Id, sessions)
			if sessions {
				i.Readers = append(i.Readers, p.Name)
			} else {
				i.Counters = append(i.Counters, p.Name)
			}
			return struct{}{}, nil
		}, `
			SELECT `+personIn("$1")+`, bool_or(seen.sessions)
			FROM (
				SELECT tp.person_id, a.level = 'sessions' AS sessions
				FROM team_access a JOIN team_people tp ON tp.team_id = a.viewer_team
				WHERE a.organization_id = $1 AND a.seen_team = ANY($2)
				UNION ALL
				SELECT person_id, FALSE FROM organization_people WHERE organization_id = $1 AND role IN ('owner', 'admin')
			) seen
			JOIN organization_people op ON op.organization_id = $1 AND op.person_id = seen.person_id AND op.left_at IS NULL
			JOIN people p ON p.id = seen.person_id
			GROUP BY p.id, p.name ORDER BY lower(p.name), p.id`, i.OrganizationId, i.TeamIds); err != nil {
			return err
		}
		i.Terms = hex.EncodeToString(terms.Sum(nil)[:16])
	}
	return nil
}

func (h *OrganizationsHandler) SetName(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceSetNameRequest]) (*connect.Response[prosav1.OrganizationsServiceSetNameResponse], error) {
	name, err := givenName(req.Msg.Name, "Type your name.")
	if err != nil {
		return nil, err
	}
	if _, err := h.Pool.Exec(ctx, `UPDATE people SET name = $2 WHERE id = $1`, auth.CallerFrom(ctx).Person, name); err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(&prosav1.OrganizationsServiceSetNameResponse{}), nil
}

// Get has the people, teams and rules of the organization, which everyone in it
// may know.
func (h *OrganizationsHandler) Get(ctx context.Context, _ *connect.Request[prosav1.OrganizationsServiceGetRequest]) (*connect.Response[prosav1.OrganizationsServiceGetResponse], error) {
	var out *prosav1.OrganizationsServiceGetResponse
	// What the page shows and the versions it sends back are of one moment.
	err := look(ctx, h.Pool, func(tx pgx.Tx, caller auth.Caller, scope auth.Scope) (err error) {
		out, err = organization(ctx, tx, caller, scope)
		return err
	})
	if err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(out), nil
}

func organization(ctx context.Context, db querier, caller auth.Caller, scope auth.Scope) (*prosav1.OrganizationsServiceGetResponse, error) {
	manages := caller.Role != auth.RoleMember
	out := &prosav1.OrganizationsServiceGetResponse{}
	o, err := collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Organization, error) {
		o, _, err := scanOrganization(row)
		return o, err
	}, organizationsQuery+` WHERE o.id = $1 AND op.person_id = $2`, caller.Organization, caller.Person)
	if err != nil || len(o) != 1 {
		return nil, errors.Join(err, auth.ErrNoOrganization)
	}
	out.Organization = o[0]
	if out.People, err = people(ctx, db, caller, scope, `$2`, true); err != nil {
		return nil, err
	}
	if out.Teams, err = teams(ctx, db, caller.Organization); err != nil {
		return nil, err
	}
	if out.Access, err = collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Access, error) {
		var a prosav1.Access
		return &a, row.Scan(&a.ViewerTeam, &a.SeenTeam, &a.Level)
	}, `SELECT viewer_team, seen_team, level FROM team_access WHERE organization_id = $1 ORDER BY viewer_team, seen_team`, caller.Organization); err != nil {
		return nil, err
	}
	if out.Viewers, err = collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Person, error) {
		var sessions bool
		p, err := scanPerson(row, &sessions)
		if err != nil {
			return nil, err
		}
		p.Level = auth.SeeFigures
		if sessions {
			p.Level = auth.SeeSessions
		}
		return p, nil
	}, `SELECT `+personIn("$1")+`, sight.sessions FROM `+auth.Sight+` sight JOIN people p ON p.id = sight.viewer
		WHERE sight.organization_id = $1 AND sight.seen = $2 ORDER BY lower(p.name), p.id`, caller.Organization, caller.Person); err != nil {
		return nil, err
	}
	if out.Audience, err = audience(ctx, db, caller.Organization, caller.Person); err != nil {
		return nil, err
	}
	if manages {
		if out.Invitations, err = invitations(ctx, db, `i.organization_id = $1`, caller.Organization); err != nil {
			return nil, err
		}
	}
	return out, count(ctx, db, caller, scope, out, manages)
}

// count fills in how much the caller has, and for those who manage how much
// everyone has. What others keep to themselves is not in the scope.
func count(ctx context.Context, db querier, caller auth.Caller, scope auth.Scope, out *prosav1.OrganizationsServiceGetResponse, manages bool) error {
	sessions := map[string]int32{}
	add := func(into map[string]int32) pgx.RowToFunc[struct{}] {
		return func(row pgx.CollectableRow) (struct{}, error) {
			var id string
			var n, private int32
			err := row.Scan(&id, &n, &private)
			into[id] = n
			if id == caller.Person && private >= 0 {
				out.PrivateSessions, out.OwnSessions = private, n
			}
			return struct{}{}, err
		}
	}
	if _, err := collect(ctx, scope.Reader(db), add(sessions),
		`SELECT person_id, COUNT(*), COUNT(*) FILTER (WHERE private) FROM sessions GROUP BY person_id`); err != nil {
		return err
	}
	if !manages {
		return nil
	}
	devices := map[string]int32{}
	if _, err := collect(ctx, db, add(devices),
		`SELECT person_id, COUNT(*), -1 FROM devices WHERE organization_id = $1 AND revoked_at IS NULL GROUP BY person_id`, caller.Organization); err != nil {
		return err
	}
	for _, p := range out.People {
		p.Sessions, p.Devices = sessions[p.Id], devices[p.Id]
	}
	return nil
}

func (h *OrganizationsHandler) ListActivity(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceListActivityRequest]) (*connect.Response[prosav1.OrganizationsServiceListActivityResponse], error) {
	limit := req.Msg.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := &prosav1.OrganizationsServiceListActivityResponse{}
	err := look(ctx, h.Pool, func(tx pgx.Tx, caller auth.Caller, _ auth.Scope) (err error) {
		out.Activity, err = activity(ctx, tx, caller, req.Msg.Before, limit+1)
		return err
	})
	if err != nil {
		return nil, asConnect(err)
	}
	if len(out.Activity) > int(limit) {
		out.Activity, out.More = out.Activity[:limit], true
	}
	return connect.NewResponse(out), nil
}

func activity(ctx context.Context, db querier, caller auth.Caller, before int64, limit int32) ([]*prosav1.Activity, error) {
	return collect(ctx, db, func(row pgx.CollectableRow) (*prosav1.Activity, error) {
		var a prosav1.Activity
		var at time.Time
		var name, email string
		err := row.Scan(&a.Id, &at, &a.Action, &a.Detail, &name, &email)
		a.At, a.Person = timestamppb.New(at), cmp.Or(a.Detail["by"], auth.NameOf(name, email))
		delete(a.Detail, "by")
		// Only those who invite see the addresses of who has not come yet.
		if caller.Role == auth.RoleMember {
			delete(a.Detail, "email")
		}
		return &a, err
	}, `
		SELECT a.id, a.at, a.action, a.detail, COALESCE(p.name, ''), `+addressIn("$1", "p.id")+`
		FROM organization_activity a LEFT JOIN people p ON p.id = a.person_id
		WHERE a.organization_id = $1 AND ($2 = 0 OR a.id < $2)
		ORDER BY a.id DESC LIMIT $3`, caller.Organization, before, limit)
}

func normalEmails(in []string) []string {
	out := []string{}
	for _, e := range in {
		if e = auth.NormalEmail(e); e != "" && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

const maxName = 80

func cleanName(name string) string {
	name = strings.Join(strings.Fields(pgText(strings.ToValidUTF8(name, ""))), " ")
	if r := []rune(name); len(r) > maxName {
		name = strings.TrimSpace(string(r[:maxName]))
	}
	return name
}

// givenName is a name that somebody has to type. ask is what to say without one.
func givenName(name, ask string) (string, error) {
	if name = cleanName(name); name == "" {
		return "", refuse(connect.CodeInvalidArgument, ask)
	}
	return name, nil
}
