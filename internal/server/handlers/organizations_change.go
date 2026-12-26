package handlers

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/rawstore"
)

func newID(kind string) string { return kind + "-" + strings.ToLower(rand.Text()) }

// refuse says no to a person. values are the names and values of what the text
// has between braces, so that the panel can say it in another language.
func refuse(code connect.Code, text string, values ...string) error {
	pairs := slices.Clone(values)
	for i := 0; i < len(pairs); i += 2 {
		pairs[i] = "{" + pairs[i] + "}"
	}
	err := connect.NewError(code, errors.New(strings.NewReplacer(pairs...).Replace(text)))
	if detail, failed := connect.NewErrorDetail(&prosav1.Refusal{Text: text, Values: values}); failed == nil {
		err.AddDetail(detail)
	}
	return err
}

// change is one change to an organization, by someone whose role was read after
// the lock on it. Changes go one at a time, so that two owners cannot make each
// other a member.
type change struct {
	pgx.Tx
	caller auth.Caller
}

func (h *OrganizationsHandler) change(ctx context.Context, do func(change) error) error {
	c := change{caller: auth.CallerFrom(ctx)}
	before := c.caller.Role
	return asConnectOrNil(pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		c.Tx = tx
		// The pushes that are being saved go first, and later ones see the change.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(5, hashtext($1))`, c.caller.Organization); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			SELECT op.role FROM organizations o JOIN organization_people op ON op.organization_id = o.id
			WHERE o.id = $1 AND op.person_id = $2 AND op.left_at IS NULL FOR UPDATE`, c.caller.Organization, c.caller.Person).Scan(&c.caller.Role)
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.ErrNoOrganization
		}
		if err != nil {
			return err
		}
		if c.caller.Role != before {
			return refuse(connect.CodeAborted, "Your role has just changed. Load the page again.")
		}
		saw, err := sightOf(ctx, tx, c.caller.Organization)
		if err != nil {
			return err
		}
		if err := do(c); err != nil {
			return err
		}
		if err := c.tell(ctx, saw, c.caller.Person); err != nil {
			return err
		}
		// A page read during a change must not be remembered as from before it,
		// for when the change is taken back.
		return bumpSeen(ctx, tx, c.caller.Organization)
	}))
}

func asConnectOrNil(err error) error {
	if err == nil {
		return nil
	}
	return asConnect(err)
}

// log adds to the activity of the organization. detail are pairs of a key and a
// value, the names as they are now, also of who does it.
func (c change) log(ctx context.Context, action string, detail ...string) error {
	values := map[string]string{}
	for i := 0; i+1 < len(detail); i += 2 {
		if detail[i+1] != "" {
			values[detail[i]] = detail[i+1]
		}
	}
	_, err := c.Exec(ctx, `INSERT INTO organization_activity(organization_id, person_id, action, detail)
		SELECT $1, p.id, $3, $4::jsonb || jsonb_build_object('by', `+nameIn("$1")+`)
		FROM people p WHERE p.id = $2`,
		c.caller.Organization, c.caller.Person, action, values)
	return err
}

// member is another person in the organization.
type member struct {
	name, role, version string
	left                bool
}

// is refuses what was asked about the person as they were before.
func (m member) is(version string) error {
	if m.version == version {
		return nil
	}
	return refuse(connect.CodeAborted, "Something has just changed about {name}. This is how it is now.", "name", m.name)
}

func (c change) member(ctx context.Context, person string) (member, error) {
	var m member
	var id, email string
	err := c.QueryRow(ctx, `SELECT `+personIn("$1")+`, op.role, op.left_at IS NOT NULL, `+personVersion+`
		FROM organization_people op JOIN people p ON p.id = op.person_id
		WHERE op.organization_id = $1 AND op.person_id = $2`, c.caller.Organization, person).Scan(&id, &m.name, &email, &m.role, &m.left, &m.version)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, refuse(connect.CodeNotFound, "This person is not in the organization.")
	}
	m.name = auth.NameOf(m.name, email)
	return m, err
}

// teamNames returns the names of teams of the organization, all of which must be
// there.
func (c change) teamNames(ctx context.Context, ids []string) (string, error) {
	names, err := collect(ctx, c.Tx, pgx.RowTo[string], `SELECT name FROM teams WHERE organization_id = $1 AND id = ANY($2) ORDER BY lower(name)`,
		c.caller.Organization, ids)
	if err != nil {
		return "", err
	}
	if len(names) != len(ids) {
		return "", refuse(connect.CodeNotFound, "One of these teams is gone. Load the page again.")
	}
	return strings.Join(names, ", "), nil
}

func (c change) mayGive(role string) error {
	switch role {
	case auth.RoleAdmin, auth.RoleMember:
		return nil
	case auth.RoleOwner:
		if c.caller.Role == auth.RoleOwner {
			return nil
		}
		return refuse(connect.CodePermissionDenied, "Only an owner can make someone an owner.")
	}
	return refuse(connect.CodeInvalidArgument, "Choose a role.")
}

func (c change) lastOwner(ctx context.Context, person string) (bool, error) {
	var others int
	err := c.QueryRow(ctx, `SELECT COUNT(*) FROM organization_people WHERE organization_id = $1 AND person_id <> $2 AND role = 'owner' AND left_at IS NULL`,
		c.caller.Organization, person).Scan(&others)
	return others == 0, err
}

func (c change) setTeams(ctx context.Context, person string, teams []string) error {
	if _, err := c.Exec(ctx, `DELETE FROM team_people WHERE organization_id = $1 AND person_id = $2 AND team_id <> ALL($3)`, c.caller.Organization, person, teams); err != nil {
		return err
	}
	_, err := c.Exec(ctx, `INSERT INTO team_people(organization_id, team_id, person_id)
		SELECT $1, id, $2 FROM teams WHERE organization_id = $1 AND id = ANY($3) ON CONFLICT DO NOTHING`, c.caller.Organization, person, teams)
	return err
}

func unique(ids []string) []string {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return notNil(slices.Compact(ids))
}

func notNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// organizationsStarted and invitationsWaiting keep one account from filling an
// open server.
const (
	organizationsStarted = 20
	invitationsWaiting   = 100
)

// Create makes an organization with the caller as its owner. On a server that is
// not open, someone removed from the last one has no access any more, so they
// cannot make their way back with a new one.
func (h *OrganizationsHandler) Create(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceCreateRequest]) (*connect.Response[prosav1.OrganizationsServiceCreateResponse], error) {
	name, err := givenName(req.Msg.Name, "Type a name for the organization.")
	if err != nil {
		return nil, err
	}
	c := change{caller: auth.CallerFrom(ctx)}
	c.caller.Organization = newID("org")
	err = pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		c.Tx = tx
		// This also takes the lock that makes the count below hold.
		if err := c.nameIsNew(ctx, name); err != nil {
			return err
		}
		var may bool
		var started int
		if err := tx.QueryRow(ctx, `SELECT $2 OR founder
				OR EXISTS (SELECT 1 FROM organization_people WHERE person_id = p.id AND left_at IS NULL)
				OR EXISTS (SELECT 1 FROM invitations JOIN person_emails e USING (email) WHERE e.person_id = p.id),
				(SELECT COUNT(*) FROM organizations WHERE started_by = p.id)
			FROM people p WHERE id = $1`, c.caller.Person, req.Msg.Open).Scan(&may, &started); err != nil {
			return err
		}
		if !may {
			return refuse(connect.CodePermissionDenied, "This server is by invitation. Ask someone in an organization to invite you.")
		}
		if started >= organizationsStarted {
			return refuse(connect.CodeResourceExhausted, "You have made {count} organizations, and that is the limit. Delete one first.", "count", strconv.Itoa(started))
		}
		if _, err := tx.Exec(ctx, `INSERT INTO organizations(id, name, started_by) VALUES ($1, $2, $3)`, c.caller.Organization, name, c.caller.Person); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO organization_people(organization_id, person_id, email, role) VALUES ($1, $2, $3, 'owner')`, c.caller.Organization, c.caller.Person, c.caller.Email); err != nil {
			return err
		}
		return c.log(ctx, "organization.created", "organization", name)
	})
	if err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(&prosav1.OrganizationsServiceCreateResponse{Id: c.caller.Organization}), nil
}

func (h *OrganizationsHandler) AnswerInvitation(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceAnswerInvitationRequest]) (*connect.Response[prosav1.OrganizationsServiceAnswerInvitationResponse], error) {
	c := change{caller: auth.CallerFrom(ctx)}
	err := pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		c.Tx = tx
		gone := refuse(connect.CodeNotFound, "This invitation is gone, or has changed. Load the page again.")
		// The lock on the organization comes first, as in every change.
		err := tx.QueryRow(ctx, `SELECT o.id FROM invitations i JOIN organizations o ON o.id = i.organization_id
			WHERE i.id = $1 AND i.email IN (SELECT email FROM person_emails WHERE person_id = $2) FOR UPDATE OF o`, req.Msg.Id, c.caller.Person).Scan(&c.caller.Organization)
		if errors.Is(err, pgx.ErrNoRows) {
			return gone
		}
		if err != nil {
			return err
		}
		if req.Msg.Accept {
			list, err := invitations(ctx, tx, `i.id = $1`, req.Msg.Id)
			if err != nil {
				return err
			}
			if err := describeInvitations(ctx, tx, list); err != nil {
				return err
			}
			if len(list) == 1 && list[0].Terms != req.Msg.Terms {
				return refuse(connect.CodeAborted, "What you would join has just changed. Read it again.")
			}
		}
		saw, err := sightOf(ctx, tx, c.caller.Organization)
		if err != nil {
			return err
		}
		var email, role, by string
		var teams []string
		err = tx.QueryRow(ctx, `DELETE FROM invitations WHERE id = $1 RETURNING email, role, team_ids, invited_by`, req.Msg.Id).Scan(&email, &role, &teams, &by)
		if errors.Is(err, pgx.ErrNoRows) {
			return gone
		}
		if err != nil {
			return err
		}
		if !req.Msg.Accept {
			// The organization knows the address it invited, and nothing of who has it.
			_, err := tx.Exec(ctx, `INSERT INTO organization_activity(organization_id, action, detail) VALUES ($1, 'invitation.declined', $2)`,
				c.caller.Organization, map[string]string{"email": email})
			return err
		}
		// Someone who is here already, under another address, keeps their role: an
		// invitation must not be a way to make an owner a member.
		tag, err := tx.Exec(ctx, `INSERT INTO organization_people(organization_id, person_id, role, email) VALUES ($1, $2, $3, $4)
			ON CONFLICT (organization_id, person_id) DO UPDATE SET role = EXCLUDED.role, email = EXCLUDED.email, joined_at = NOW(), left_at = NULL
			WHERE organization_people.left_at IS NOT NULL`,
			c.caller.Organization, c.caller.Person, role, email)
		if err != nil {
			return err
		}
		if err := c.dropInvitations(ctx, c.caller.Person); err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err := c.setTeams(ctx, c.caller.Person, teams); err != nil {
			return err
		}
		if err := c.tell(ctx, saw, by); err != nil {
			return err
		}
		// They have just read who sees them.
		if _, err := tx.Exec(ctx, `DELETE FROM new_viewers WHERE organization_id = $1 AND person_id = $2`, c.caller.Organization, c.caller.Person); err != nil {
			return err
		}
		if err := bumpSeen(ctx, tx, c.caller.Organization); err != nil {
			return err
		}
		return c.log(ctx, "person.joined", "role", role)
	})
	if err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(&prosav1.OrganizationsServiceAnswerInvitationResponse{OrganizationId: c.caller.Organization}), nil
}

func (h *OrganizationsHandler) Rename(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceRenameRequest]) (*connect.Response[prosav1.OrganizationsServiceRenameResponse], error) {
	err := h.change(ctx, func(c change) error { return c.rename(ctx, req.Msg.Name) })
	return connect.NewResponse(&prosav1.OrganizationsServiceRenameResponse{}), err
}

func (c change) rename(ctx context.Context, name string) error {
	name, err := givenName(name, "Type a name for the organization.")
	if err != nil {
		return err
	}
	if err := c.nameIsNew(ctx, name); err != nil {
		return err
	}
	tag, err := c.Exec(ctx, `UPDATE organizations SET name = $2 WHERE id = $1 AND name <> $2`, c.caller.Organization, name)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return c.log(ctx, "organization.renamed", "organization", name)
}

// firstName names an organization that has no name. When someone was faster, the
// name on the page is not the one to invite to.
func (c change) firstName(ctx context.Context, name string) error {
	var now string
	if err := c.QueryRow(ctx, `SELECT name FROM organizations WHERE id = $1`, c.caller.Organization).Scan(&now); err != nil {
		return err
	}
	switch now {
	case "":
		return c.rename(ctx, name)
	case cleanName(name):
		return nil
	}
	return refuse(connect.CodeFailedPrecondition, "The organization is called {name} by now. Invite them again if that is right.", "name", now)
}

// nameIsNew keeps people from giving two of their organizations one name. Of two
// at a time, the second waits for the first.
func (c change) nameIsNew(ctx context.Context, name string) error {
	if _, err := c.Exec(ctx, `SELECT pg_advisory_xact_lock(6, hashtext($1))`, c.caller.Person); err != nil {
		return err
	}
	var taken bool
	err := c.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organization_people op JOIN organizations o ON o.id = op.organization_id
		WHERE op.person_id = $1 AND op.left_at IS NULL AND o.id <> $2 AND lower(o.name) = lower($3))`, c.caller.Person, c.caller.Organization, name).Scan(&taken)
	if err == nil && taken {
		return refuse(connect.CodeAlreadyExists, "You are in another organization called {name}. Choose another name.", "name", name)
	}
	return err
}

func (h *OrganizationsHandler) Invite(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceInviteRequest]) (*connect.Response[prosav1.OrganizationsServiceInviteResponse], error) {
	emails := normalEmails(req.Msg.Emails)
	if len(emails) == 0 {
		return nil, refuse(connect.CodeInvalidArgument, "Type an email address, like ana@example.com.")
	}
	if len(emails) > invitationsWaiting {
		return nil, tooManyInvitations()
	}
	for _, email := range emails {
		if parsed, err := mail.ParseAddress(email); err != nil || parsed.Address != email || len(email) > 254 {
			return nil, refuse(connect.CodeInvalidArgument, "{email} is not an email address.", "email", cleanName(email))
		}
	}
	out := &prosav1.OrganizationsServiceInviteResponse{}
	err := h.change(ctx, func(c change) error {
		if err := c.mayGive(req.Msg.Role); err != nil {
			return err
		}
		if req.Msg.OrganizationName != "" {
			if err := c.firstName(ctx, req.Msg.OrganizationName); err != nil {
				return err
			}
		}
		teams := unique(req.Msg.TeamIds)
		if err := c.teamsAre(ctx, teams, req.Msg.TeamVersions); err != nil {
			return err
		}
		names, err := c.teamNames(ctx, teams)
		if err != nil {
			return err
		}
		for _, email := range emails {
			one, err := c.invite(ctx, email, req.Msg.Role, teams)
			if err != nil {
				return err
			}
			out.Addresses = append(out.Addresses, one)
			if one.State != "invited" {
				continue
			}
			if err := c.log(ctx, "person.invited", "email", email, "role", req.Msg.Role, "teams", names); err != nil {
				return err
			}
		}
		var waiting int
		if err := c.QueryRow(ctx, `SELECT COUNT(*) FROM invitations WHERE organization_id = $1`, c.caller.Organization).Scan(&waiting); err != nil {
			return err
		}
		if waiting > invitationsWaiting {
			return tooManyInvitations()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

func tooManyInvitations() error {
	return refuse(connect.CodeResourceExhausted, "At most {count} invitations can wait for an answer. Cancel some first.", "count", strconv.Itoa(invitationsWaiting))
}

func (c change) invite(ctx context.Context, email, role string, teams []string) (*prosav1.InvitedAddress, error) {
	out := &prosav1.InvitedAddress{Email: email, State: "here"}
	// Only by the address that is known here: another one of theirs is not told.
	var here bool
	if err := c.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organization_people op
		WHERE op.organization_id = $1 AND op.left_at IS NULL AND `+addressIn("$1", "op.person_id")+` = $2)`, c.caller.Organization, email).Scan(&here); err != nil || here {
		return out, err
	}
	// An invitation never changes: nobody accepts what they did not read, and
	// nobody replaces what someone else has just decided.
	tag, err := c.Exec(ctx, `INSERT INTO invitations(id, organization_id, email, role, team_ids, invited_by) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (organization_id, email) DO NOTHING`, newID("invitation"), c.caller.Organization, email, role, teams, c.caller.Person)
	if err != nil {
		return nil, err
	}
	out.State = "waiting"
	if tag.RowsAffected() == 1 {
		out.State = "invited"
	}
	list, err := invitations(ctx, c.Tx, `i.organization_id = $2 AND i.email = $1`, email, c.caller.Organization)
	if err != nil || len(list) != 1 {
		return nil, errors.Join(err, errors.New("invitation not saved"))
	}
	out.Invitation = list[0]
	return out, nil
}

func (h *OrganizationsHandler) WithdrawInvitation(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceWithdrawInvitationRequest]) (*connect.Response[prosav1.OrganizationsServiceWithdrawInvitationResponse], error) {
	err := h.change(ctx, func(c change) error {
		var email string
		err := c.QueryRow(ctx, `DELETE FROM invitations WHERE id = $1 AND organization_id = $2 AND (role <> 'owner' OR $3) RETURNING email`,
			req.Msg.Id, c.caller.Organization, c.caller.Role == auth.RoleOwner).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(connect.CodeNotFound, "This invitation is gone, or only an owner can cancel it.")
		}
		if err != nil {
			return err
		}
		return c.log(ctx, "invitation.withdrawn", "email", email)
	})
	return connect.NewResponse(&prosav1.OrganizationsServiceWithdrawInvitationResponse{}), err
}

func (h *OrganizationsHandler) UpdatePerson(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceUpdatePersonRequest]) (*connect.Response[prosav1.OrganizationsServiceUpdatePersonResponse], error) {
	err := h.change(ctx, func(c change) error {
		person := req.Msg.PersonId
		m, err := c.member(ctx, person)
		if err != nil {
			return err
		}
		if m.left {
			return refuse(connect.CodeFailedPrecondition, "{name} has left. Invite them again.", "name", m.name)
		}
		if err := m.is(req.Msg.Version); err != nil {
			return err
		}
		if m.role != req.Msg.Role {
			if m.role == auth.RoleOwner && c.caller.Role != auth.RoleOwner {
				return refuse(connect.CodePermissionDenied, "Only an owner can change the role of an owner.")
			}
			if err := c.mayGive(req.Msg.Role); err != nil {
				return err
			}
			if m.role == auth.RoleOwner {
				last, err := c.lastOwner(ctx, person)
				if err != nil {
					return err
				}
				if last {
					return refuse(connect.CodeFailedPrecondition, "An organization needs an owner. Make someone else one first.")
				}
			}
			if _, err := c.Exec(ctx, `UPDATE organization_people SET role = $3 WHERE organization_id = $1 AND person_id = $2`, c.caller.Organization, person, req.Msg.Role); err != nil {
				return err
			}
			if err := c.dropInvitationsBy(ctx, person, req.Msg.Role); err != nil {
				return err
			}
			if err := c.log(ctx, "role.changed", "person", m.name, "role", req.Msg.Role, "before", m.role); err != nil {
				return err
			}
		}
		teams := unique(req.Msg.TeamIds)
		names, err := c.teamNames(ctx, teams)
		if err != nil {
			return err
		}
		had, err := collect(ctx, c.Tx, pgx.RowTo[string], `SELECT team_id FROM team_people WHERE organization_id = $1 AND person_id = $2`, c.caller.Organization, person)
		if err != nil || slices.Equal(unique(had), teams) {
			return err
		}
		fresh := slices.DeleteFunc(slices.Clone(teams), func(id string) bool { return slices.Contains(had, id) })
		if err := c.teamsAre(ctx, fresh, req.Msg.TeamVersions); err != nil {
			return err
		}
		before, err := c.teamNames(ctx, unique(had))
		if err != nil {
			return err
		}
		if err := c.setTeams(ctx, person, teams); err != nil {
			return err
		}
		return c.log(ctx, "teams.changed", "person", m.name, "teams", cmp.Or(names, "none"), "before", cmp.Or(before, "none"))
	})
	return connect.NewResponse(&prosav1.OrganizationsServiceUpdatePersonResponse{}), err
}

// dropInvitations takes back those to any address of a person, so that none is
// left to come back with.
func (c change) dropInvitations(ctx context.Context, person string) error {
	_, err := c.Exec(ctx, `DELETE FROM invitations WHERE organization_id = $1 AND email IN (SELECT email FROM person_emails WHERE person_id = $2)`,
		c.caller.Organization, person)
	return err
}

// dropInvitationsBy takes back those a person made and could not make any more, as
// what they are now: nothing, after they left.
func (c change) dropInvitationsBy(ctx context.Context, person, role string) error {
	emails, err := collect(ctx, c.Tx, pgx.RowTo[string], `DELETE FROM invitations WHERE organization_id = $1 AND invited_by = $2
		AND ($3 NOT IN ('owner', 'admin') OR ($3 = 'admin' AND role = 'owner')) RETURNING email`, c.caller.Organization, person, role)
	if err != nil {
		return err
	}
	for _, email := range emails {
		if err := c.log(ctx, "invitation.withdrawn", "email", email); err != nil {
			return err
		}
	}
	return nil
}

// leave ends the access of a person. Their sessions and teams stay, so that the
// sessions stay visible to those who saw them.
func (c change) leave(ctx context.Context, person string) error {
	for _, q := range []string{
		`UPDATE organization_people SET left_at = NOW() WHERE organization_id = $1 AND person_id = $2`,
		`UPDATE device_tokens SET revoked_at = NOW() WHERE revoked_at IS NULL AND device_id IN (SELECT id FROM devices WHERE organization_id = $1 AND person_id = $2)`,
		`UPDATE devices SET revoked_at = NOW() WHERE revoked_at IS NULL AND organization_id = $1 AND person_id = $2`,
		`UPDATE app_tokens SET revoked_at = NOW() WHERE revoked_at IS NULL AND organization_id = $1 AND person_id = $2`,
		`UPDATE auth_codes SET state = 'EXPIRED' WHERE state = 'APPROVED' AND organization_id = $1 AND person_id = $2`,
	} {
		if _, err := c.Exec(ctx, q, c.caller.Organization, person); err != nil {
			return err
		}
	}
	if err := c.dropInvitationsBy(ctx, person, ""); err != nil {
		return err
	}
	return c.dropInvitations(ctx, person)
}

func (h *OrganizationsHandler) RemovePerson(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceRemovePersonRequest]) (*connect.Response[prosav1.OrganizationsServiceRemovePersonResponse], error) {
	err := h.change(ctx, func(c change) error {
		if req.Msg.PersonId == c.caller.Person {
			return refuse(connect.CodeFailedPrecondition, "To go yourself, leave the organization.")
		}
		m, err := c.member(ctx, req.Msg.PersonId)
		if err != nil || m.left {
			return err
		}
		if m.role == auth.RoleOwner && c.caller.Role != auth.RoleOwner {
			return refuse(connect.CodePermissionDenied, "Only an owner can remove an owner.")
		}
		if err := m.is(req.Msg.Version); err != nil {
			return err
		}
		if err := c.leave(ctx, req.Msg.PersonId); err != nil {
			return err
		}
		return c.log(ctx, "person.removed", "person", m.name)
	})
	return connect.NewResponse(&prosav1.OrganizationsServiceRemovePersonResponse{}), err
}

func (h *OrganizationsHandler) Leave(ctx context.Context, _ *connect.Request[prosav1.OrganizationsServiceLeaveRequest]) (*connect.Response[prosav1.OrganizationsServiceLeaveResponse], error) {
	err := h.change(ctx, func(c change) error {
		if c.caller.Role == auth.RoleOwner {
			last, err := c.lastOwner(ctx, c.caller.Person)
			if err != nil {
				return err
			}
			if last {
				return refuse(connect.CodeFailedPrecondition, "An organization needs an owner. Make someone else one first.")
			}
		}
		if err := c.leave(ctx, c.caller.Person); err != nil {
			return err
		}
		return c.log(ctx, "person.left")
	})
	return connect.NewResponse(&prosav1.OrganizationsServiceLeaveResponse{}), err
}

func (h *OrganizationsHandler) SaveTeam(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceSaveTeamRequest]) (*connect.Response[prosav1.OrganizationsServiceSaveTeamResponse], error) {
	name := cleanName(req.Msg.Name)
	if name == "" && req.Msg.Id == "" {
		return nil, refuse(connect.CodeInvalidArgument, "Type a name for the team.")
	}
	out := &prosav1.OrganizationsServiceSaveTeamResponse{Id: req.Msg.Id}
	err := h.change(ctx, func(c change) error {
		if out.Id == "" {
			out.Id = newID("team")
			if err := c.nameTeam(ctx, name, `INSERT INTO teams(organization_id, id, name) VALUES ($1, $2, $3)`, c.caller.Organization, out.Id, name); err != nil {
				return err
			}
			if err := c.log(ctx, "team.created", "team", name); err != nil {
				return err
			}
			if err := c.setAccess(ctx, out.Id, out.Id, req.Msg.Level, ""); err != nil {
				return err
			}
		} else {
			before, err := c.team(ctx, out.Id, req.Msg.Version)
			if err != nil {
				return err
			}
			if name = cmp.Or(name, before); name != before {
				if err := c.nameTeam(ctx, name, `UPDATE teams SET name = $3 WHERE organization_id = $1 AND id = $2`, c.caller.Organization, out.Id, name); err != nil {
					return err
				}
				if err := c.log(ctx, "team.renamed", "team", name, "before", before); err != nil {
					return err
				}
			}
		}
		return c.movePeople(ctx, out.Id, name, unique(req.Msg.PersonIds), unique(req.Msg.LeavingIds))
	})
	return connect.NewResponse(out), err
}

// team returns the name of a team, and refuses what was asked about it as it was
// before.
func (c change) team(ctx context.Context, id, read string) (string, error) {
	var name, version string
	err := c.QueryRow(ctx, `SELECT t.name, `+teamVersion+` FROM teams t WHERE t.organization_id = $1 AND t.id = $2`, c.caller.Organization, id).Scan(&name, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", refuse(connect.CodeNotFound, "This team is gone.")
	}
	if err == nil && version != read {
		err = refuse(connect.CodeAborted, "Someone else has just changed the team {team}, or what it sees. This is how it is now.", "team", name)
	}
	return name, err
}

// teamsAre refuses to put someone in teams, or to let them see and be seen, when
// one of these is not what the page showed any more.
func (c change) teamsAre(ctx context.Context, ids []string, read map[string]string) error {
	for _, id := range ids {
		if _, err := c.team(ctx, id, read[id]); err != nil {
			return err
		}
	}
	return nil
}

func (c change) nameTeam(ctx context.Context, name, query string, args ...any) error {
	_, err := c.Exec(ctx, query, args...)
	var taken *pgconn.PgError
	if errors.As(err, &taken) && taken.ConstraintName == "teams_name_idx" {
		return refuse(connect.CodeAlreadyExists, "There is already a team called {team}.", "team", name)
	}
	return err
}

// movePeople puts people in a team and takes others out, of those who have not
// left the organization.
func (c change) movePeople(ctx context.Context, team, name string, joining, leaving []string) error {
	for _, id := range slices.Concat(joining, leaving) {
		m, err := c.member(ctx, id)
		if err != nil {
			return err
		}
		if m.left {
			return refuse(connect.CodeFailedPrecondition, "{name} has left. Invite them again.", "name", m.name)
		}
	}
	changed := func(action string, ids []string, query string) error {
		names, err := collect(ctx, c.Tx, func(row pgx.CollectableRow) (string, error) {
			p, err := scanPerson(row)
			return p.Name, err
		}, `WITH changed AS (`+query+` RETURNING person_id)
			SELECT `+personIn("$1")+` FROM changed JOIN people p ON p.id = changed.person_id ORDER BY lower(p.name)`, c.caller.Organization, team, ids)
		if err != nil || len(names) == 0 {
			return err
		}
		return c.log(ctx, action, "team", name, "people", strings.Join(names, ", "))
	}
	if err := changed("team.joined", joining, `INSERT INTO team_people(organization_id, team_id, person_id)
		SELECT organization_id, $2, person_id FROM organization_people WHERE organization_id = $1 AND person_id = ANY($3) AND left_at IS NULL
		ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	return changed("team.left", leaving, `DELETE FROM team_people WHERE organization_id = $1 AND team_id = $2 AND person_id = ANY($3)`)
}

func (h *OrganizationsHandler) DeleteTeam(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceDeleteTeamRequest]) (*connect.Response[prosav1.OrganizationsServiceDeleteTeamResponse], error) {
	err := h.change(ctx, func(c change) error {
		name, err := c.team(ctx, req.Msg.Id, req.Msg.Version)
		if err != nil {
			return err
		}
		if _, err := c.Exec(ctx, `DELETE FROM teams WHERE id = $1`, req.Msg.Id); err != nil {
			return err
		}
		if _, err := c.Exec(ctx, `UPDATE invitations SET team_ids = array_remove(team_ids, $2) WHERE organization_id = $1`, c.caller.Organization, req.Msg.Id); err != nil {
			return err
		}
		return c.log(ctx, "team.deleted", "team", name)
	})
	return connect.NewResponse(&prosav1.OrganizationsServiceDeleteTeamResponse{}), err
}

func (h *OrganizationsHandler) SetAccess(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceSetAccessRequest]) (*connect.Response[prosav1.OrganizationsServiceSetAccessResponse], error) {
	err := h.change(ctx, func(c change) error {
		if err := c.teamsAre(ctx, unique([]string{req.Msg.ViewerTeam, req.Msg.SeenTeam}), req.Msg.TeamVersions); err != nil {
			return err
		}
		return c.setAccess(ctx, req.Msg.ViewerTeam, req.Msg.SeenTeam, req.Msg.Level, req.Msg.Before)
	})
	return connect.NewResponse(&prosav1.OrganizationsServiceSetAccessResponse{}), err
}

// setAccess makes, changes or takes away a rule. read is what the rule said to
// whoever changes it, "" for a new one.
func (c change) setAccess(ctx context.Context, viewer, seen, level, read string) error {
	if level != "" && level != auth.SeeFigures && level != auth.SeeSessions {
		return refuse(connect.CodeInvalidArgument, "Choose what they can see.")
	}
	viewerName, err := c.teamNames(ctx, []string{viewer})
	if err != nil {
		return err
	}
	seenName, err := c.teamNames(ctx, []string{seen})
	if err != nil {
		return err
	}
	var before string
	err = c.QueryRow(ctx, `SELECT level FROM team_access WHERE viewer_team = $1 AND seen_team = $2`, viewer, seen).Scan(&before)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if before == level {
		return nil
	}
	if read != before {
		return refuse(connect.CodeAborted, "Someone else has just changed what {viewer} sees of {seen}. This is how it is now.", "viewer", viewerName, "seen", seenName)
	}
	if level == "" {
		_, err = c.Exec(ctx, `DELETE FROM team_access WHERE viewer_team = $1 AND seen_team = $2`, viewer, seen)
	} else {
		_, err = c.Exec(ctx, `INSERT INTO team_access(organization_id, viewer_team, seen_team, level) VALUES ($1, $2, $3, $4)
			ON CONFLICT (viewer_team, seen_team) DO UPDATE SET level = EXCLUDED.level`, c.caller.Organization, viewer, seen, level)
	}
	if err != nil {
		return err
	}
	return c.log(ctx, "access.changed", "viewer", viewerName, "seen", seenName, "level", cmp.Or(level, "nothing"), "before", cmp.Or(before, "nothing"))
}

// DeleteSessions deletes for good what someone who left had sent. The number is
// of those that others could see.
func (h *OrganizationsHandler) DeleteSessions(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceDeleteSessionsRequest]) (*connect.Response[prosav1.OrganizationsServiceDeleteSessionsResponse], error) {
	out := &prosav1.OrganizationsServiceDeleteSessionsResponse{}
	var uris []string
	err := h.change(ctx, func(c change) error {
		m, err := c.member(ctx, req.Msg.PersonId)
		if err != nil {
			return err
		}
		if !m.left {
			return refuse(connect.CodeFailedPrecondition, "{name} is still here. Remove them first.", "name", m.name)
		}
		if err := m.is(req.Msg.Version); err != nil {
			return err
		}
		if uris, out.Deleted, err = c.deleteSessions(ctx, req.Msg.PersonId); err != nil {
			return err
		}
		return c.log(ctx, "sessions.deleted", "person", m.name, "sessions", fmt.Sprint(out.Deleted))
	})
	if err != nil {
		return nil, err
	}
	out.FilesLeft = int32(rawstore.Removals{Pool: h.Pool, Files: h.Raw}.Now(ctx, uris))
	return connect.NewResponse(out), nil
}

// deleteSessions deletes the sessions of a person, or of all of them, and returns
// the raw files to remove once that is certain. The computer still has them, and
// may send them to another organization, so what comes again is Only you.
func (c change) deleteSessions(ctx context.Context, person string) (uris []string, seen int32, err error) {
	// A move or a repair that is giving one of them another file ends first, and the
	// next query sees what it left.
	if _, err := c.Exec(ctx, `SELECT id FROM sessions WHERE organization_id = $1 AND ($2 = '' OR person_id = $2) ORDER BY id FOR UPDATE`, c.caller.Organization, person); err != nil {
		return nil, 0, err
	}
	copies, err := collect(ctx, c.Tx, pgx.RowTo[string], `WITH copies AS (DELETE FROM storage_copies WHERE session_id IN (
			SELECT id FROM sessions WHERE organization_id = $1 AND ($2 = '' OR person_id = $2)) RETURNING uri),
		files AS (INSERT INTO raw_removals(uri) SELECT uri FROM copies ON CONFLICT DO NOTHING)
		SELECT uri FROM copies`, c.caller.Organization, person)
	if err != nil {
		return nil, 0, err
	}
	uris = copies
	_, err = collect(ctx, c.Tx, func(row pgx.CollectableRow) (struct{}, error) {
		var uri string
		var private bool
		err := row.Scan(&uri, &private)
		if uri != "" {
			uris = append(uris, uri)
		}
		if !private {
			seen++
		}
		return struct{}{}, err
	}, `WITH gone AS (DELETE FROM sessions WHERE organization_id = $1 AND ($2 = '' OR person_id = $2) RETURNING id, raw_uri, private),
		noted AS (INSERT INTO deleted_sessions(id) SELECT id FROM gone ON CONFLICT DO NOTHING),
		files AS (INSERT INTO raw_removals(uri) SELECT raw_uri FROM gone WHERE raw_uri <> '' ON CONFLICT DO NOTHING)
		SELECT raw_uri, private FROM gone`, c.caller.Organization, person)
	return uris, seen, err
}

// Delete ends an organization that has nobody else in it.
func (h *OrganizationsHandler) Delete(ctx context.Context, req *connect.Request[prosav1.OrganizationsServiceDeleteRequest]) (*connect.Response[prosav1.OrganizationsServiceDeleteResponse], error) {
	var uris []string
	err := h.change(ctx, func(c change) error {
		// Deleting two at a time must not leave them without any.
		if _, err := c.Exec(ctx, `SELECT pg_advisory_xact_lock(4, hashtext($1))`, c.caller.Person); err != nil {
			return err
		}
		var name string
		var others, elsewhere int
		if err := c.QueryRow(ctx, `SELECT name,
			(SELECT COUNT(*) FROM organization_people WHERE organization_id = o.id AND person_id <> $2 AND left_at IS NULL),
			(SELECT COUNT(*) FROM organization_people WHERE organization_id <> o.id AND person_id = $2 AND left_at IS NULL)
			FROM organizations o WHERE id = $1`, c.caller.Organization, c.caller.Person).Scan(&name, &others, &elsewhere); err != nil {
			return err
		}
		switch {
		case others > 0:
			return refuse(connect.CodeFailedPrecondition, "There are still people here. Remove them first.")
		case elsewhere == 0:
			return refuse(connect.CodeFailedPrecondition, "This is your only organization.")
		case cleanName(req.Msg.Name) != name:
			return refuse(connect.CodeInvalidArgument, "Type the name of the organization as it is written.")
		}
		var err error
		if uris, _, err = c.deleteSessions(ctx, ""); err != nil {
			return err
		}
		if _, err := c.Exec(ctx, `DELETE FROM devices WHERE organization_id = $1`, c.caller.Organization); err != nil {
			return err
		}
		_, err = c.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, c.caller.Organization)
		return err
	})
	if err != nil {
		return nil, err
	}
	left := rawstore.Removals{Pool: h.Pool, Files: h.Raw}.Now(ctx, uris)
	return connect.NewResponse(&prosav1.OrganizationsServiceDeleteResponse{FilesLeft: int32(left)}), nil
}
