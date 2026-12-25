package panel

import (
	"net/http"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// memberRow is a person of the organization, or an invitation that waits.
type memberRow struct {
	Row                 thing
	Role, Teams, Joined string
	Sessions            string // of someone who left
	Link                string // of an invitation, for those who manage
	Menu                rowMenu
}

// invitationsShown is how many invitations there are before the people. The rest is
// one press away.
const invitationsShown = 3

func (p *Panel) handleMembers(w http.ResponseWriter, r *http.Request) {
	drawMembers(p, w, r, trouble{})
}

func drawMembers(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble) {
	withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		csrf := p.csrfFromRequest(r)
		invited, more := p.invitationRows(o, csrf), 0
		if len(invited) > invitationsShown+1 && !r.URL.Query().Has("invitations") {
			invited, more = invited[:invitationsShown], len(invited)-invitationsShown
		}
		var rows []memberRow
		for _, person := range o.here() {
			rows = append(rows, o.memberRow(person, csrf))
		}
		p.drawSettings(w, r, "members", "members", map[string]any{
			"Manages": o.manages(), "Invited": invited, "MoreInvited": more, "People": rows, "Find": len(rows) > 9, "Former": len(o.People) - len(rows),
			"HasTeams": len(o.Teams) > 0, "Notice": doneText(o.lang, r.URL.Query()), "Wrong": wrong,
		})
	})(p, w, r)
}

// invitationRows has the latest first.
func (p *Panel) invitationRows(o *roster, csrf string) []memberRow {
	l := o.lang
	var out []memberRow
	for i := len(o.Invitations) - 1; i >= 0; i-- {
		one := o.Invitations[i]
		row := memberRow{
			Row:  thing{Face: avatar("icon", "mail"), Name: one.Email, Note: l.T("Invited by {name}, {day}", "name", one.InvitedBy, "day", day(l, one.CreatedAt))},
			Role: roleTitle(l, one.Role), Teams: strings.Join(one.TeamNames, ", "),
		}
		if o.manages() {
			row.Link = p.invitationURL(one)
		}
		if o.manages() && (o.owns() || one.Role != roleOwner) {
			row.Menu = rowMenu{Name: one.Email, CSRF: csrf, Items: []menuItem{{
				Label: l.T("Cancel invitation"), Post: "/settings/members/cancel", Fields: map[string]string{"id": one.Id}, Danger: true,
				Confirm: l.T("Cancel the invitation to {email}? Its link stops working.", "email", one.Email),
			}}}
		}
		out = append(out, row)
	}
	return out
}

func (o *roster) memberRow(person *prosav1.Person, csrf string) memberRow {
	l := o.lang
	row := memberRow{
		Row:  thing{Face: avatar("person", person.Name), Name: person.Name, Note: person.Email},
		Role: roleTitle(l, person.Role), Teams: teamNames(person, o.Teams), Joined: day(l, person.JoinedAt),
		Menu: rowMenu{Name: person.Name, CSRF: csrf},
	}
	about := func(path string) string { return withQuery("/settings/members/"+path, nil, "id", person.Id) }
	items := &row.Menu.Items
	mine := person.Id == o.viewer.Person.Id
	if mine {
		row.Row.Tag = l.T("You // whose sessions")
	} else {
		*items = append(*items, seeItems(o, person)...)
	}
	if !o.mayChange(person) {
		return row
	}
	if !o.viewer.alone() {
		*items = append(*items, menuItem{Label: l.T("Change role"), URL: about("role"), Dialog: true})
	}
	if len(o.Teams) > 0 {
		*items = append(*items, menuItem{Label: l.T("Change teams"), URL: about("teams"), Dialog: true})
	}
	if !mine {
		*items = append(*items, menuItem{
			Label: l.T("Remove from {organization}", "organization", o.Name), Post: "/settings/members/remove",
			Fields: map[string]string{"id": person.Id, "version": person.Version}, Danger: true,
			Confirm: l.T("Remove {name} from {organization}? They lose access and their devices are logged out. Their sessions stay.", "name", person.Name, "organization", o.Name),
		})
	}
	return row
}

// seeItems lead to what the viewer sees of someone.
func seeItems(o *roster, person *prosav1.Person) []menuItem {
	switch person.Level {
	case seeSessions:
		return []menuItem{{Label: o.lang.T("See their sessions"), URL: withQuery("/sessions", nil, "who", person.Id)}}
	case seeFigures:
		return []menuItem{{Label: o.lang.T("See their usage"), URL: withQuery("/", nil, "who", person.Id)}}
	}
	return nil
}

func (p *Panel) handleFormer(w http.ResponseWriter, r *http.Request) { drawFormer(p, w, r, trouble{}) }

// drawFormer lists those who left. Their sessions stay until an owner deletes them.
func drawFormer(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble) {
	withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		l, csrf := o.lang, p.csrfFromRequest(r)
		var rows []memberRow
		for _, person := range o.People {
			if person.LeftAt == nil {
				continue
			}
			row := memberRow{
				Row:   thing{Face: avatar("person", person.Name), Name: person.Name, Note: person.Email},
				Teams: teamNames(person, o.Teams), Joined: day(l, person.LeftAt), Menu: rowMenu{Name: person.Name, CSRF: csrf, Items: seeItems(o, person)},
			}
			if o.manages() {
				row.Sessions = l.Int(int64(person.Sessions))
			}
			if o.owns() && person.Sessions > 0 {
				row.Menu.Items = append(row.Menu.Items, menuItem{
					Label: l.T("Delete their sessions"), Post: "/settings/members/delete-sessions", Fields: map[string]string{"id": person.Id, "version": person.Version}, Danger: true,
					Confirm: l.N(int(person.Sessions), "Delete {n} session of {name}? Nobody can bring it back.|Delete all {n} sessions of {name}? Nobody can bring them back.", "name", person.Name),
				})
			}
			rows = append(rows, row)
		}
		p.drawSettings(w, r, "members", "former", map[string]any{"Title": l.T("Former members"), "People": rows, "Manages": o.manages(), "Notice": doneText(l, r.URL.Query()), "Wrong": wrong})
	})(p, w, r)
}

func inviteForm(_ *Panel, _ *http.Request, o *roster, sent url.Values) *smallForm {
	l := o.lang
	f := &smallForm{
		Title: l.T("Invite people"), Post: "/settings/members/invite", Action: l.T("Invite"), Back: "/settings/members",
		Fields: []formField{emailsField(l, sent.Get("emails"))},
		Ticks:  []ticks{o.roles(typed(sent, "role", roleMember))},
	}
	if o.Organization.GetName() == "" {
		f.Fields = append(f.Fields, formField{Name: "organization", Label: l.T("Name of the organization"), Value: sent.Get("organization")})
	}
	if len(o.Teams) > 0 {
		f.Ticks = append(f.Ticks, o.teamTicks(sent["team"]))
	} else {
		f.Text = l.T("They do not see your sessions, nor you theirs, until you make a team. Owners and admins see the usage of everyone.")
	}
	return f
}

// invite answers with the links to hand over. Sending the form again gives the same
// ones, because the server keeps an invitation that waits.
func invite(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) (string, error) {
	teams, versions := teamsIn(r.PostForm["team"]...)
	resp, err := p.clients.Organizations.Invite(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceInviteRequest{
		Emails: addresses(r.PostFormValue("emails")), Role: r.PostFormValue("role"), TeamIds: teams, TeamVersions: versions,
		OrganizationName: r.PostFormValue("organization"),
	}))
	if err == nil {
		p.drawSettings(w, r, "members", "links", map[string]any{"Title": o.lang.T("Send them their link"), "Links": p.inviteLinks(o.lang, resp.Msg.Addresses)})
	}
	return "", err
}

func (p *Panel) cancelInvitation(r *http.Request) (string, error) {
	_, err := p.clients.Organizations.WithdrawInvitation(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceWithdrawInvitationRequest{Id: r.PostFormValue("id")}))
	return "/settings/members?done=cancelled", err
}

func (p *Panel) removePerson(r *http.Request) (string, error) {
	_, err := p.clients.Organizations.RemovePerson(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceRemovePersonRequest{PersonId: r.PostFormValue("id"), Version: r.PostFormValue("version")}))
	return "/settings/members?done=removed", err
}

func (p *Panel) deleteSessions(r *http.Request) (string, error) {
	resp, err := p.clients.Organizations.DeleteSessions(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceDeleteSessionsRequest{PersonId: r.PostFormValue("id"), Version: r.PostFormValue("version")}))
	if err == nil && resp.Msg.FilesLeft > 0 {
		return "/settings/members/former?done=deleted-later", nil
	}
	return "/settings/members/former?done=deleted", err
}

// personIn is the person that a form is about, when the viewer may change them.
func personIn(r *http.Request, o *roster) *prosav1.Person {
	if person := o.person(r.FormValue("id")); o.mayChange(person) {
		return person
	}
	return nil
}

func roleForm(_ *Panel, r *http.Request, o *roster, sent url.Values) *smallForm {
	person := personIn(r, o)
	if person == nil {
		return nil
	}
	l := o.lang
	return &smallForm{
		Title: l.T("Role of {name}", "name", person.Name), Post: "/settings/members/role", Action: l.T("Save"), Back: "/settings/members",
		Hidden: map[string]string{"id": person.Id, "version": typed(sent, "version", person.Version)},
		Ticks:  []ticks{o.roles(typed(sent, "role", person.Role))},
	}
}

func teamsForm(_ *Panel, r *http.Request, o *roster, sent url.Values) *smallForm {
	person := personIn(r, o)
	if person == nil {
		return nil
	}
	l, chosen := o.lang, person.TeamIds
	if sent != nil {
		chosen = sent["team"]
	}
	return &smallForm{
		Title: l.T("Teams of {name}", "name", person.Name), Post: "/settings/members/teams", Action: l.T("Save"), Back: "/settings/members",
		Hidden: map[string]string{"id": person.Id, "version": typed(sent, "version", person.Version)},
		Ticks:  []ticks{o.teamTicks(chosen)},
	}
}

// Each of these two forms changes one half and keeps the other as it is. The version
// says if either half is another one than on the page.
func changeRole(p *Panel, _ http.ResponseWriter, r *http.Request, o *roster) (string, error) {
	var values []string
	for _, id := range o.person(r.PostFormValue("id")).GetTeamIds() {
		values = append(values, o.teamValue(id))
	}
	return p.updatePerson(r, r.PostFormValue("role"), values)
}

func changeTeams(p *Panel, _ http.ResponseWriter, r *http.Request, o *roster) (string, error) {
	return p.updatePerson(r, o.person(r.PostFormValue("id")).GetRole(), r.PostForm["team"])
}

func (p *Panel) updatePerson(r *http.Request, role string, inTeams []string) (string, error) {
	teams, versions := teamsIn(inTeams...)
	_, err := p.clients.Organizations.UpdatePerson(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceUpdatePersonRequest{
		PersonId: r.PostFormValue("id"), Role: role, TeamIds: teams, TeamVersions: versions, Version: r.PostFormValue("version"),
	}))
	return "/settings/members?done=changed", err
}
