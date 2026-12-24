package panel

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	peoplePath   = "/people"
	accessPath   = "/people/access"
	aboutMePath  = "/people/you"
	activityPath = "/people/activity"
	joinPath     = "/join"
)

const activityRows = 50

// personRow is someone in the organization, as the list of people shows them.
type personRow struct {
	ID, Name, Email, Role string
	Teams                 string
	Level                 string // what the viewer sees of them
	URL                   string // their sessions
	Joined, Left          string
	Devices, Sessions     string
	You                   bool
	CanChange             bool // the viewer may change their role or remove them
	Roles, TeamChoices    []choice
	Version               string // of the person, as the page shows them
	Typed                 string // the one that goes with a form that is drawn again
	Open                  bool   // the form was just refused
}

// ruleRow is one sentence about who sees whom.
type ruleRow struct {
	Viewer, Seen string // values of teams
	Level        string
	Text         template.HTML
	Who          string // the people who see
	Former       string // those seen who have left
}

type teamRow struct {
	ID, Name, People string
	Former           string   // those who left it with the organization
	Typed            string   // the name in the form
	Choices          []choice // everyone, those in it are current
	Levels           []choice // what they see of each other, for a new one
	Version          string   // of the team, as the page shows it
	TypedVersion     string   // the one that goes with a form that is drawn again
	Open             bool
}

// ruleForm is a new sentence as someone began it.
type ruleForm struct {
	Viewers, Seen, Levels []choice
}

// viewerRow is someone who sees the person that looks at the page, and why.
type viewerRow struct {
	Name string
	Why  []string
}

// peoplePage is what the tabs of People share.
type peoplePage struct {
	*prosav1.OrganizationsServiceGetResponse
	viewer *viewer
	lang   *i18n.Locale
	Name   string
	form   refusedForm
}

// refusedForm is what someone sent that the server refused, to go on from. When
// the server had something newer than their page, only its place is kept, so that
// they look again before they choose.
type refusedForm struct {
	path, id string
	values   url.Values
}

// of returns the values of a form that is drawn again, nil for any other.
func (f refusedForm) of(path, id string) url.Values {
	if f.path == path && f.id == id {
		return f.values
	}
	return nil
}

func (f refusedForm) isOpen(path, id string) bool { return f.path == path && f.id == id }

func (o *peoplePage) manages() bool { return o.viewer.manages() }

func (o *peoplePage) teamName(id string) string {
	for _, t := range o.Teams {
		if t.Id == id {
			return t.Name
		}
	}
	return ""
}

func (o *peoplePage) roles(current string) []choice {
	l := o.lang
	out := []choice{
		{Value: roleMember, Label: roleTitle(l, roleMember), Title: l.T("Sees what the rules allow"), Current: current == roleMember},
		{Value: roleAdmin, Label: roleTitle(l, roleAdmin), Title: l.T("Also manages people, teams and rules, and sees everyone’s figures"), Current: current == roleAdmin},
	}
	if o.viewer.Person.Role == roleOwner {
		out = append(out, choice{Value: roleOwner, Label: roleTitle(l, roleOwner), Title: l.T("An admin who can also change owners and delete things for good"), Current: current == roleOwner})
	}
	return out
}

// teamValue is a team in a form, with the version that the page shows.
func (o *peoplePage) teamValue(id string) string {
	for _, t := range o.Teams {
		if t.Id == id {
			return t.Id + " " + t.Version
		}
	}
	return id
}

// teamsIn takes the values of teams in a form apart.
func teamsIn(values ...string) (ids []string, versions map[string]string) {
	versions = map[string]string{}
	for _, value := range values {
		id, version, _ := strings.Cut(value, " ")
		ids, versions[id] = append(ids, id), version
	}
	return ids, versions
}

// teamChoices are all teams. Those chosen, by ID or as a form sent them, are
// current, and keep the version that was sent.
func (o *peoplePage) teamChoices(chosen []string) []choice {
	out := make([]choice, 0, len(o.Teams))
	for _, t := range o.Teams {
		one := choice{Value: o.teamValue(t.Id), Label: t.Name}
		for _, value := range chosen {
			if id, version, _ := strings.Cut(value, " "); id == t.Id {
				if one.Current = true; version != "" {
					one.Value = value
				}
			}
		}
		out = append(out, one)
	}
	return out
}

func (o *peoplePage) people() (here, left []personRow) {
	l, owner := o.lang, o.viewer.Person.Role == roleOwner
	for _, person := range o.People {
		row := personRow{
			ID: person.Id, Name: person.Name, Email: person.Email, Role: roleTitle(l, person.Role), Teams: teamNames(person, o.Teams),
			You: person.Id == o.viewer.Person.Id, Joined: day(l, person.JoinedAt), Level: person.Level, Version: person.Version,
			Devices: l.N(int(person.Devices), "{n} device|{n} devices"), Sessions: l.N(int(person.Sessions), "{n} session|{n} sessions"),
		}
		row.CanChange = o.manages() && (owner || person.Role != roleOwner)
		switch {
		case row.You:
		case person.Level == seeSessions:
			row.URL = withQuery("/sessions", nil, "who", person.Id)
		case person.Level == seeFigures:
			row.URL = withQuery("/", nil, "who", person.Id)
		}
		if person.LeftAt != nil {
			row.Left = day(l, person.LeftAt)
			left = append(left, row)
			continue
		}
		if row.CanChange {
			role, teams := person.Role, person.TeamIds
			row.Typed, row.Open = person.Version, o.form.isOpen("/people/update", person.Id)
			if sent := o.form.of("/people/update", person.Id); sent != nil {
				role, teams, row.Typed = sent.Get("role"), sent["team"], sent.Get("version")
			}
			row.Roles, row.TeamChoices = o.roles(role), o.teamChoices(teams)
		}
		here = append(here, row)
	}
	return here, left
}

func roleTitle(l *i18n.Locale, role string) string {
	switch role {
	case roleOwner:
		return l.T("Owner // a role")
	case roleAdmin:
		return l.T("Admin // a role")
	}
	return l.T("Member // a role")
}

// asRole is a role inside a sentence: "joined as an admin".
func asRole(l *i18n.Locale, role string) string {
	switch role {
	case roleOwner:
		return l.T("an owner // after: joined as")
	case roleAdmin:
		return l.T("an admin // after: joined as")
	}
	return l.T("a member // after: joined as")
}

func day(l *i18n.Locale, t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return l.Format(localDay(t.AsTime()), l.Dates.DayYear)
}

// members are the names of a team's people who are still here.
func (o *peoplePage) members(team string) []string {
	var out []string
	for _, person := range o.People {
		if person.LeftAt == nil && slices.Contains(person.TeamIds, team) {
			out = append(out, person.Name)
		}
	}
	return out
}

// former are the names of those who left while in a team. Its rules still let
// others see their sessions. Who manages also knows when there are none.
func (o *peoplePage) former(team string) string {
	var out []string
	for _, person := range o.People {
		if person.LeftAt != nil && slices.Contains(person.TeamIds, team) && (person.Sessions > 0 || !o.manages()) {
			out = append(out, person.Name)
		}
	}
	return naming(o.lang, out, 6)
}

// ruleTexts say who sees whom, by what is seen: inside a team, and between two.
var ruleTexts = map[string][2]string{
	seeFigures:  {i18n.Msg("People in *{team}* can see each other’s *figures*"), i18n.Msg("*{viewer}* can see the *figures* of *{seen}*")},
	seeSessions: {i18n.Msg("People in *{team}* can see each other’s *sessions*"), i18n.Msg("*{viewer}* can see the *sessions* of *{seen}*")},
}

func (o *peoplePage) rules() []ruleRow {
	l := o.lang
	in := slices.Clone(o.Access)
	slices.SortFunc(in, func(a, b *prosav1.Access) int {
		inside := func(r *prosav1.Access) int { return btoi(r.ViewerTeam == r.SeenTeam) }
		return cmp.Or(l.Compare(o.teamName(a.ViewerTeam), o.teamName(b.ViewerTeam)), inside(b)-inside(a), l.Compare(o.teamName(a.SeenTeam), o.teamName(b.SeenTeam)))
	})
	out := make([]ruleRow, 0, len(in))
	for _, a := range in {
		viewer, seen, texts := o.teamName(a.ViewerTeam), o.teamName(a.SeenTeam), ruleTexts[a.Level]
		row := ruleRow{Viewer: o.teamValue(a.ViewerTeam), Seen: o.teamValue(a.SeenTeam), Level: a.Level, Text: l.Rich(texts[1], "viewer", viewer, "seen", seen), Who: naming(l, o.members(a.ViewerTeam), 4), Former: o.former(a.SeenTeam)}
		if a.ViewerTeam == a.SeenTeam {
			row.Text = l.Rich(texts[0], "team", viewer)
		}
		if row.Who == "" {
			row.Who = l.T("Nobody is in {team} yet", "team", viewer)
		}
		out = append(out, row)
	}
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (o *peoplePage) teams() []teamRow {
	out := make([]teamRow, 0, len(o.Teams))
	for _, t := range o.Teams {
		row := teamRow{ID: t.Id, Name: t.Name, Typed: t.Name, Version: t.Version, TypedVersion: t.Version, Open: o.form.isOpen("/people/team", t.Id)}
		row.People, row.Former = naming(o.lang, o.members(t.Id), 100), o.former(t.Id)
		people := t.PersonIds
		if sent := o.form.of("/people/team", t.Id); sent != nil {
			row.Typed, people, row.TypedVersion = sent.Get("name"), sent["person"], sent.Get("version")
		}
		row.Choices = o.everyone(people)
		out = append(out, row)
	}
	return out
}

func (o *peoplePage) newTeam() teamRow {
	sent := o.form.of("/people/team", "")
	l, level := o.lang, sent.Get("level")
	return teamRow{Typed: sent.Get("name"), Choices: o.everyone(sent["person"]), Levels: []choice{
		{Label: l.T("Nothing // seen of each other"), Current: level == ""},
		{Value: seeFigures, Label: l.T("Figures // seen of each other"), Current: level == seeFigures},
		{Value: seeSessions, Label: l.T("Sessions // seen of each other"), Current: level == seeSessions},
	}}
}

func (o *peoplePage) newRule() ruleForm {
	sent := o.form.of("/people/rule", "")
	sessions := sent.Get("level") == seeSessions
	return ruleForm{Viewers: o.teamChoices(sent["viewer"]), Seen: o.teamChoices(sent["seen"]), Levels: []choice{
		{Value: seeFigures, Label: o.lang.T("figures // seen of a team"), Current: !sessions},
		{Value: seeSessions, Label: o.lang.T("sessions // seen of a team"), Current: sessions},
	}}
}

// everyone lists the people to choose for a team, those chosen already current.
func (o *peoplePage) everyone(chosen []string) []choice {
	var out []choice
	for _, person := range o.People {
		if person.LeftAt == nil {
			out = append(out, choice{Value: person.Id, Label: person.Name, Current: slices.Contains(chosen, person.Id)})
		}
	}
	return out
}

// managers see the figures of everyone by their role.
func (o *peoplePage) managers() string {
	var names []string
	for _, person := range o.People {
		if person.LeftAt == nil && person.Role != roleMember {
			names = append(names, person.Name)
		}
	}
	return naming(o.lang, names, 6)
}

// watchers are those who see something of the viewer: first who reads the
// sessions, then who sees the figures.
func (o *peoplePage) watchers(l *i18n.Locale) (readers, counters []viewerRow) {
	mine := map[string]bool{}
	for _, t := range o.Teams {
		mine[t.Id] = slices.Contains(t.PersonIds, o.viewer.Person.Id)
	}
	for _, v := range o.Viewers {
		row := viewerRow{Name: v.Name}
		i := slices.IndexFunc(o.People, func(p *prosav1.Person) bool { return p.Id == v.Id })
		if i < 0 {
			continue
		}
		person := o.People[i]
		for _, a := range o.Access {
			if a.Level != v.Level || !mine[a.SeenTeam] || !slices.Contains(person.TeamIds, a.ViewerTeam) {
				continue
			}
			if a.ViewerTeam == a.SeenTeam {
				row.Why = append(row.Why, l.T("you are both in {team}", "team", o.teamName(a.SeenTeam)))
			} else {
				row.Why = append(row.Why, l.T("{viewer} can see {seen} // teams", "viewer", o.teamName(a.ViewerTeam), "seen", o.teamName(a.SeenTeam)))
			}
		}
		if v.Level == seeSessions {
			readers = append(readers, row)
			continue
		}
		if person.Role != roleMember {
			row.Why = append(row.Why, strings.ToLower(roleTitle(l, person.Role)))
		}
		counters = append(counters, row)
	}
	return readers, counters
}

// naming lists names, and counts those after the first few.
func naming(l *i18n.Locale, names []string, most int) string {
	if len(names) > most+1 {
		return l.N(len(names)-most, "{list} and {n} more|{list} and {n} more", "list", strings.Join(names[:most], ", "))
	}
	return l.List(names)
}

func (p *Panel) loadPeople(ctx context.Context, l *i18n.Locale) (*peoplePage, error) {
	resp, err := p.clients.Organizations.Get(ctx, connect.NewRequest(&prosav1.OrganizationsServiceGetRequest{}))
	if err != nil {
		return nil, err
	}
	resp.Msg.People = byName(l, resp.Msg.People)
	resp.Msg.Teams = slices.SortedStableFunc(slices.Values(resp.Msg.Teams), func(a, b *prosav1.Team) int { return l.Compare(a.Name, b.Name) })
	return &peoplePage{OrganizationsServiceGetResponse: resp.Msg, viewer: viewerFrom(ctx), lang: l, Name: organizationName(l, resp.Msg.Organization)}, nil
}

// said are the notices after a change, by the word in the address.
var said = map[string]string{
	"invited":     i18n.Msg("Invited. prosa sends no mail, so tell them to sign in here with that address."),
	"withdrawn":   i18n.Msg("The invitation is withdrawn."),
	"changed":     i18n.Msg("Saved."),
	"removed":     i18n.Msg("Removed. They have no access any more, and their devices are logged out."),
	"team":        i18n.Msg("Saved. The rules below say what the people of a team see."),
	"team-gone":   i18n.Msg("The team is gone. Its people are still here."),
	"rule":        i18n.Msg("Saved. It applies at once."),
	"rule-gone":   i18n.Msg("The rule is gone. It applies at once."),
	"mine":        i18n.Msg("Done. Only you see your earlier sessions now."),
	"shared":      i18n.Msg("Done. Your earlier sessions follow the rules again."),
	"named":       i18n.Msg("Saved."),
	"deleted":     i18n.Msg("Their sessions are deleted."),
	"joined":      i18n.Msg("You are in. This is who sees you. To send your sessions, open Devices."),
	"started":     i18n.Msg("Your new organization is ready. Invite someone when you like."),
	"left":        i18n.Msg("You left the organization."),
	"org-deleted": i18n.Msg("The organization is deleted."),

	"deleted-later":     i18n.Msg("Their sessions are deleted, and nobody can open them. prosa is still removing some of the files, and goes on by itself."),
	"org-deleted-later": i18n.Msg("The organization is deleted, and nobody can open its sessions. prosa is still removing some of the files, and goes on by itself."),
}

func doneText(l *i18n.Locale, q url.Values) string {
	done := q.Get("done")
	if said[done] == "" {
		return ""
	}
	if kept, _ := strconv.Atoi(q.Get("kept")); done == "shared" && kept > 0 {
		return l.N(kept, "Done, except for {n} session. What started it is still Only you: it is in another organization of yours, or has a date that is yet to come.|Done, except for {n} sessions. What started them is still Only you: it is in another organization of yours, or has a date that is yet to come.")
	}
	return l.T(said[done])
}

// handlePeople draws the tabs of the organization.
func (p *Panel) handlePeople(w http.ResponseWriter, r *http.Request) {
	p.drawPeople(w, r, nil)
}

func (p *Panel) drawPeople(w http.ResponseWriter, r *http.Request, refused error) {
	tab := r.URL.Path
	if r.Method == http.MethodPost { // a refused form draws the page it was on
		tab = r.FormValue("from")
	}
	if !slices.Contains([]string{peoplePath, accessPath, aboutMePath, activityPath}, tab) {
		p.missing(w, r)
		return
	}
	v := viewerFrom(r.Context())
	if v.Organization.Id == "" { // a server without organizations
		p.missing(w, r)
		return
	}
	if v.alone() && tab != peoplePath {
		http.Redirect(w, r, peoplePath, http.StatusFound)
		return
	}
	l := langOf(r)
	o, err := p.loadPeople(r.Context(), l)
	if err != nil {
		slog.Error("organization failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	text, _ := refusal(l, refused)
	if refused != nil {
		o.form = refusedForm{path: r.URL.Path, id: r.FormValue("id")}
		if connect.CodeOf(refused) != connect.CodeAborted {
			o.form.values = r.Form
		}
	}
	data := map[string]any{
		"Title": l.T("People"), "Nav": "people", "CSRF": p.csrfFromRequest(r), "Notice": doneText(l, r.URL.Query()), "Error": text,
		"Name": o.Name, "Named": o.Organization.Name != "", "Manages": o.manages(), "Owner": v.Person.Role == roleOwner, "Tab": tab, "From": tab,
		"PublicURL": p.cfg.PublicBaseURL, "Alone": v.alone(),
		"CanRename": o.manages() && (!v.alone() || len(v.All) > 1), // someone with one prosa of their own needs no name for it
	}
	for _, t := range []choice{{Label: l.T("People"), URL: peoplePath}, {Label: l.T("Teams and access"), URL: accessPath}, {Label: l.T("Who sees you"), URL: aboutMePath}, {Label: l.T("Activity"), URL: activityPath}} {
		t.Current = t.URL == tab
		tabs, _ := data["Tabs"].([]choice)
		data["Tabs"] = append(tabs, t)
	}
	switch tab {
	case peoplePath:
		here, left := o.people()
		data["People"], data["Left"], data["Invitations"] = here, left, invitationRows(l, o.Invitations, v.Person.Role == roleOwner)
		sent := o.form.of("/people/invite", "")
		data["Roles"], data["TeamChoices"] = o.roles(cmp.Or(sent.Get("role"), roleMember)), o.teamChoices(sent["team"])
		data["Email"], data["OrganizationName"] = sent.Get("email"), sent.Get("organization")
		if v.alone() {
			data["OwnSessions"], data["PrivateSessions"], data["Audience"] = int64(o.OwnSessions), int64(o.PrivateSessions), o.Audience
		}
		data["NewOrganization"] = o.form.of("/organization/start", "").Get("name")
	case accessPath:
		data["Rules"], data["Teams"], data["Managers"] = o.rules(), o.teams(), o.managers()
		data["NewTeam"], data["NewRule"] = o.newTeam(), o.newRule()
	case aboutMePath:
		data["Readers"], data["Counters"] = o.watchers(l)
		data["OwnSessions"], data["PrivateSessions"] = int64(o.OwnSessions), int64(o.PrivateSessions)
		data["Person"], data["Audience"] = v.Person, o.Audience
	case activityPath:
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		resp, err := p.clients.Organizations.ListActivity(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceListActivityRequest{Before: before, Limit: activityRows}))
		if err != nil {
			slog.Error("activity failed", "err", err)
			p.unavailable(w, r, err)
			return
		}
		data["Activity"] = activityDays(l, resp.Msg.Activity)
		if n := len(resp.Msg.Activity); resp.Msg.More && n > 0 {
			data["EarlierURL"] = withQuery(activityPath, nil, "before", strconv.FormatInt(resp.Msg.Activity[n-1].Id, 10))
		}
	}
	if refused != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	p.render(w, r, "people", data)
}

type invitationRow struct {
	ID, Email, Role, Teams, By, At string
	CanWithdraw                    bool // only an owner takes back that of an owner
}

func invitationRows(l *i18n.Locale, in []*prosav1.Invitation, owner bool) []invitationRow {
	out := make([]invitationRow, 0, len(in))
	for _, i := range in {
		out = append(out, invitationRow{ID: i.Id, Email: i.Email, Role: roleTitle(l, i.Role), Teams: strings.Join(i.TeamNames, ", "), By: i.InvitedBy, At: day(l, i.CreatedAt), CanWithdraw: owner || i.Role != roleOwner})
	}
	return out
}

// refusal is what the server says to someone who may not do a thing, or did it
// wrong. Those sentences are written for them. Anything else is a failure.
func refusal(l *i18n.Locale, err error) (string, bool) {
	var one *connect.Error
	if !errors.As(err, &one) {
		return "", false
	}
	switch one.Code() {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodePermissionDenied, connect.CodeFailedPrecondition, connect.CodeAborted:
		for _, detail := range one.Details() {
			if value, err := detail.Value(); err == nil {
				if said, ok := value.(*prosav1.Refusal); ok {
					return l.T(said.Text, anyOf(said.Values)...), true
				}
			}
		}
		return one.Message(), true // a server that does not say it apart
	}
	return "", false
}

func anyOf(in []string) []any {
	out := make([]any, len(in))
	for i, one := range in {
		out[i] = one
	}
	return out
}

// change is a form of the organization: it does one thing and goes back to the
// page the form was on.
func (p *Panel) change(do func(ctx context.Context, r *http.Request) (done string, err error)) http.HandlerFunc {
	return p.requireSession(p.csrfProtected(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Redirect(w, r, peoplePath, http.StatusFound)
			return
		}
		done, err := do(r.Context(), r)
		if _, refused := refusal(langOf(r), err); refused {
			p.drawPeople(w, r, err)
			return
		}
		if err != nil {
			slog.Error("organization change failed", "path", r.URL.Path, "err", err)
			p.unavailable(w, r, err)
			return
		}
		back := r.FormValue("from")
		if back != accessPath && back != aboutMePath && back != "/settings" {
			back = peoplePath
		}
		done, kept, _ := strings.Cut(done, " ")
		http.Redirect(w, r, withQuery(back, nil, "done", done, "kept", kept), http.StatusSeeOther)
	}))
}

func (p *Panel) invite(ctx context.Context, r *http.Request) (string, error) {
	teams, versions := teamsIn(r.Form["team"]...)
	_, err := p.clients.Organizations.Invite(ctx, connect.NewRequest(&prosav1.OrganizationsServiceInviteRequest{
		Emails: addresses(r.FormValue("email")), Role: cmp.Or(r.FormValue("role"), roleMember), TeamIds: teams, TeamVersions: versions,
		OrganizationName: r.FormValue("organization"),
	}))
	return "invited", err
}

// addresses takes apart what somebody typed or pasted as a list.
func addresses(typed string) []string {
	return strings.FieldsFunc(typed, func(c rune) bool { return unicode.IsSpace(c) || c == ',' || c == ';' })
}

func (p *Panel) withdraw(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.WithdrawInvitation(ctx, connect.NewRequest(&prosav1.OrganizationsServiceWithdrawInvitationRequest{Id: r.FormValue("id")}))
	return "withdrawn", err
}

func (p *Panel) updatePerson(ctx context.Context, r *http.Request) (string, error) {
	teams, versions := teamsIn(r.Form["team"]...)
	_, err := p.clients.Organizations.UpdatePerson(ctx, connect.NewRequest(&prosav1.OrganizationsServiceUpdatePersonRequest{
		PersonId: r.FormValue("id"), Role: r.FormValue("role"), TeamIds: teams, TeamVersions: versions, Version: r.FormValue("version"),
	}))
	return "changed", err
}

func (p *Panel) removePerson(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.RemovePerson(ctx, connect.NewRequest(&prosav1.OrganizationsServiceRemovePersonRequest{PersonId: r.FormValue("id"), Version: r.FormValue("version")}))
	return "removed", err
}

func (p *Panel) deleteSessions(ctx context.Context, r *http.Request) (string, error) {
	resp, err := p.clients.Organizations.DeleteSessions(ctx, connect.NewRequest(&prosav1.OrganizationsServiceDeleteSessionsRequest{PersonId: r.FormValue("id"), Version: r.FormValue("version")}))
	if err == nil && resp.Msg.FilesLeft > 0 {
		return "deleted-later", nil
	}
	return "deleted", err
}

func (p *Panel) renameOrganization(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.Rename(ctx, connect.NewRequest(&prosav1.OrganizationsServiceRenameRequest{Name: r.FormValue("name")}))
	return "named", err
}

func (p *Panel) saveTeam(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.SaveTeam(ctx, connect.NewRequest(&prosav1.OrganizationsServiceSaveTeamRequest{
		Id: r.FormValue("id"), Name: r.FormValue("name"), Level: r.FormValue("level"), PersonIds: r.Form["person"], Version: r.FormValue("version"),
	}))
	return "team", err
}

func (p *Panel) deleteTeam(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.DeleteTeam(ctx, connect.NewRequest(&prosav1.OrganizationsServiceDeleteTeamRequest{Id: r.FormValue("id"), Version: r.FormValue("version")}))
	return "team-gone", err
}

func (p *Panel) setAccess(ctx context.Context, r *http.Request) (string, error) {
	level := r.FormValue("level")
	teams, versions := teamsIn(r.FormValue("viewer"), r.FormValue("seen"))
	_, err := p.clients.Organizations.SetAccess(ctx, connect.NewRequest(&prosav1.OrganizationsServiceSetAccessRequest{
		ViewerTeam: teams[0], SeenTeam: teams[1], Level: level, Before: r.FormValue("before"), TeamVersions: versions,
	}))
	if level == "" {
		return "rule-gone", err
	}
	return "rule", err
}

func (p *Panel) setName(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.SetName(ctx, connect.NewRequest(&prosav1.OrganizationsServiceSetNameRequest{Name: r.FormValue("name")}))
	return "named", err
}

// keepEarlier marks everything until now as only for the viewer, or undoes it.
func (p *Panel) keepEarlier(ctx context.Context, r *http.Request) (string, error) {
	private := r.FormValue("private") == "yes"
	resp, err := p.clients.Sessions.SetPrivate(ctx, connect.NewRequest(&prosav1.SetPrivateRequest{
		StartedBefore: timestamppb.New(time.Now()), Private: private, Audience: r.FormValue("audience"),
	}))
	switch {
	case err != nil:
		return "", err
	case private:
		return "mine", nil
	case resp.Msg.Kept > 0:
		return fmt.Sprint("shared ", resp.Msg.Kept), nil
	}
	return "shared", nil
}

// notSharedKey holds why a session could not be shared, for the page that says so.
type notSharedKey struct{}

// handleSetPrivate changes one session, from the page that shows it.
func (p *Panel) handleSetPrivate(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if r.Method != http.MethodPost || id == "" {
		p.missing(w, r)
		return
	}
	back := safeNextPath(r.FormValue("back"))
	if back == "" {
		back = withQuery("/sessions", nil, "session", id)
	}
	_, err := p.clients.Sessions.SetPrivate(r.Context(), connect.NewRequest(&prosav1.SetPrivateRequest{Id: id, Private: r.FormValue("private") == "yes", Audience: r.FormValue("audience")}))
	if code := connect.CodeOf(err); code == connect.CodeFailedPrecondition || code == connect.CodeAborted {
		again := r.Clone(context.WithValue(r.Context(), notSharedKey{}, err))
		again.Method, again.URL = http.MethodGet, &url.URL{Path: "/sessions", RawQuery: url.Values{"session": {id}}.Encode()}
		p.handleSessions(w, again)
		return
	}
	if err != nil {
		slog.Warn("set private failed", "id", id, "err", err)
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// activityDay is what changed on one day, the latest first.
type activityDay struct {
	Day  string
	Rows []activityRow
}

type activityRow struct {
	Time string
	Text template.HTML
}

func activityDays(l *i18n.Locale, in []*prosav1.Activity) []activityDay {
	var out []activityDay
	for _, a := range in {
		at := localDay(a.At.AsTime())
		label := cmp.Or(nearDay(l, at), i18n.Upper(l.Format(at, l.Dates.FullDayYear)))
		if len(out) == 0 || out[len(out)-1].Day != label {
			out = append(out, activityDay{Day: label})
		}
		last := &out[len(out)-1]
		last.Rows = append(last.Rows, activityRow{Time: clock(l, a.At.AsTime()), Text: activityText(l, a)})
	}
	return out
}

func activityText(l *i18n.Locale, a *prosav1.Activity) template.HTML {
	d := a.Detail
	say := func(text string, more ...any) template.HTML {
		args := []any{"person", cmp.Or(a.Person, l.T("Someone // who changed something"))}
		for _, name := range []string{"organization", "team", "people", "email"} {
			args = append(args, name, d[name])
		}
		return l.Rich(text, append(more, args...)...)
	}
	teams := func(key string) string {
		if d[key] == "none" {
			return l.T("no teams")
		}
		return d[key]
	}
	switch a.Action {
	case "organization.created":
		return say(i18n.Msg("*{person}* started {organization}"))
	case "organization.renamed":
		return say(i18n.Msg("*{person}* named the organization {organization}"))
	case "person.invited":
		switch {
		case d["email"] == "":
			return say(i18n.Msg("*{person}* invited someone as {role}"), "role", asRole(l, d["role"]))
		case d["teams"] != "":
			return say(i18n.Msg("*{person}* invited {email} as {role}, in {teams}"), "role", asRole(l, d["role"]), "teams", d["teams"])
		}
		return say(i18n.Msg("*{person}* invited {email} as {role}"), "role", asRole(l, d["role"]))
	case "invitation.withdrawn":
		if d["email"] == "" {
			return say(i18n.Msg("*{person}* withdrew an invitation"))
		}
		return say(i18n.Msg("*{person}* withdrew the invitation of {email}"))
	case "invitation.declined":
		if d["email"] == "" {
			return say(i18n.Msg("An invitation was declined"))
		}
		return say(i18n.Msg("The invitation to {email} was declined"))
	case "person.joined":
		return say(i18n.Msg("*{person}* joined as {role}"), "role", asRole(l, d["role"]))
	case "person.left":
		return say(i18n.Msg("*{person}* left"))
	case "person.removed":
		return say(i18n.Msg("*{person}* removed {other}"), "other", d["person"])
	case "role.changed":
		return say(i18n.Msg("*{person}* changed the role of {other} from {before} to {role}"), "other", d["person"],
			"before", strings.ToLower(roleTitle(l, d["before"])), "role", strings.ToLower(roleTitle(l, d["role"])))
	case "teams.changed":
		return say(i18n.Msg("*{person}* changed the teams of {other} from {before} to {teams}"), "other", d["person"], "before", teams("before"), "teams", teams("teams"))
	case "team.created":
		return say(i18n.Msg("*{person}* made the team {team}"))
	case "team.renamed":
		return say(i18n.Msg("*{person}* renamed the team {before} to {team}"), "before", d["before"])
	case "team.deleted":
		return say(i18n.Msg("*{person}* deleted the team {team}"))
	case "team.joined":
		return say(i18n.Msg("*{person}* put {people} in {team}"))
	case "team.left":
		return say(i18n.Msg("*{person}* took {people} out of {team}"))
	case "access.changed":
		return say(accessText(d["viewer"] == d["seen"], d["level"], d["before"]), "viewer", d["viewer"], "seen", d["seen"])
	case "sessions.deleted":
		return say(i18n.Msg("*{person}* deleted the sessions of {other}"), "other", d["person"])
	}
	return say(i18n.Msg("*{person}* changed something: {action}"), "action", a.Action)
}

// accessText is what changed in who sees whom: inside one team, or between two.
func accessText(inside bool, level, before string) string {
	texts := [2]string{i18n.Msg("*{person}* let {viewer} see the sessions of {seen}"), i18n.Msg("*{person}* let the people of {viewer} see each other’s sessions")}
	switch {
	case level == "nothing" && before == seeSessions:
		texts = [2]string{i18n.Msg("*{person}* took away that {viewer} can see the sessions of {seen}"), i18n.Msg("*{person}* took away that the people of {viewer} can see each other’s sessions")}
	case level == "nothing":
		texts = [2]string{i18n.Msg("*{person}* took away that {viewer} can see the figures of {seen}"), i18n.Msg("*{person}* took away that the people of {viewer} can see each other’s figures")}
	case level == seeFigures && before == seeSessions:
		texts = [2]string{i18n.Msg("*{person}* let {viewer} see only the figures of {seen}, no longer the sessions"), i18n.Msg("*{person}* let the people of {viewer} see only each other’s figures, no longer the sessions")}
	case level == seeFigures:
		texts = [2]string{i18n.Msg("*{person}* let {viewer} see the figures of {seen}"), i18n.Msg("*{person}* let the people of {viewer} see each other’s figures")}
	}
	return texts[btoi(inside)]
}
