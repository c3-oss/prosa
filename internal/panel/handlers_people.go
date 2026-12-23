package panel

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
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
	Sees                  string // what the viewer sees of them
	URL                   string // their sessions
	Joined, Left          string
	Devices, Sessions     string
	You                   bool
	CanChange             bool // the viewer may change their role or remove them
	Roles, TeamChoices    []choice
	Version               string // what the form was drawn with
	Open                  bool   // the form was just refused
}

// ruleRow is one sentence about who sees whom.
type ruleRow struct {
	Viewer, Seen         string // team IDs
	ViewerName, SeenName string
	Level                string
	Whose                string // SeenName, as an owner
	Inside               bool   // both are one team
	Who                  string
	Text                 string // the sentence, to tell its buttons from others
}

type teamRow struct {
	ID, Name, People string
	Count            int
	Typed            string   // the name in the form
	Choices          []choice // everyone, those in it are current
	Levels           []choice // what they see of each other, for a new one
	Version          string
	Open             bool
}

// ruleForm is a new sentence as someone began it.
type ruleForm struct {
	Viewers, Seen []choice
	Level         string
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
	out := []choice{
		{Value: roleMember, Label: "Member", Title: "Sees what the rules allow", Current: current == roleMember},
		{Value: roleAdmin, Label: "Admin", Title: "Also manages people, teams and rules, and sees everyone’s figures", Current: current == roleAdmin},
	}
	if o.viewer.Person.Role == roleOwner {
		out = append(out, choice{Value: roleOwner, Label: "Owner", Title: "An admin who can also change owners and delete things for good", Current: current == roleOwner})
	}
	return out
}

func (o *peoplePage) teamChoices(chosen []string) []choice {
	out := make([]choice, 0, len(o.Teams))
	for _, t := range o.Teams {
		out = append(out, choice{Value: t.Id, Label: t.Name, Current: slices.Contains(chosen, t.Id)})
	}
	return out
}

func (o *peoplePage) people() (here, left []personRow) {
	owner := o.viewer.Person.Role == roleOwner
	for _, person := range o.People {
		row := personRow{
			ID: person.Id, Name: person.Name, Email: person.Email, Role: roleTitle(person.Role), Teams: teamNames(person, o.Teams),
			You: person.Id == o.viewer.Person.Id, Joined: day(person.JoinedAt),
			Devices: pluralizeInt(int(person.Devices), "device", "devices"), Sessions: pluralizeInt(int(person.Sessions), "session", "sessions"),
		}
		row.CanChange = o.manages() && (owner || person.Role != roleOwner)
		switch {
		case row.You:
		case person.Level == seeSessions:
			row.Sees, row.URL = "Sessions", withQuery("/sessions", nil, "who", person.Id)
		case person.Level == seeFigures:
			row.Sees, row.URL = "Figures", withQuery("/", nil, "who", person.Id)
		default:
			row.Sees = "Nothing"
		}
		if person.LeftAt != nil {
			row.Left = localDay(person.LeftAt.AsTime()).Format("2 Jan 2006")
			left = append(left, row)
			continue
		}
		if row.CanChange {
			role, teams := person.Role, person.TeamIds
			row.Version, row.Open = person.Version, o.form.isOpen("/people/update", person.Id)
			if sent := o.form.of("/people/update", person.Id); sent != nil {
				role, teams, row.Version = sent.Get("role"), sent["team"], sent.Get("version")
			}
			row.Roles, row.TeamChoices = o.roles(role), o.teamChoices(teams)
		}
		here = append(here, row)
	}
	return here, left
}

func roleTitle(role string) string {
	switch role {
	case roleOwner:
		return "Owner"
	case roleAdmin:
		return "Admin"
	}
	return "Member"
}

func day(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return localDay(t.AsTime()).Format("2 January 2006")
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

func (o *peoplePage) rules() []ruleRow {
	out := make([]ruleRow, 0, len(o.Access))
	for _, a := range o.Access {
		row := ruleRow{
			Viewer: a.ViewerTeam, Seen: a.SeenTeam, ViewerName: o.teamName(a.ViewerTeam), SeenName: o.teamName(a.SeenTeam),
			Whose: possessive(o.teamName(a.SeenTeam)), Level: a.Level, Inside: a.ViewerTeam == a.SeenTeam, Who: naming(o.members(a.ViewerTeam), 4),
		}
		row.Text = row.ViewerName + " can see " + row.Whose + " " + row.Level
		if row.Inside {
			row.Text = "People in " + row.ViewerName + " can see each other’s " + row.Level
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b ruleRow) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.ViewerName), strings.ToLower(b.ViewerName)), cmp.Compare(btoi(b.Inside), btoi(a.Inside)), strings.Compare(a.SeenName, b.SeenName))
	})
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
		row := teamRow{ID: t.Id, Name: t.Name, Typed: t.Name, Version: t.Version, Open: o.form.isOpen("/people/team", t.Id)}
		names := o.members(t.Id)
		row.Count, row.People = len(names), naming(names, 100)
		people := t.PersonIds
		if sent := o.form.of("/people/team", t.Id); sent != nil {
			row.Typed, people, row.Version = sent.Get("name"), sent["person"], sent.Get("version")
		}
		row.Choices = o.everyone(people)
		out = append(out, row)
	}
	return out
}

func (o *peoplePage) newTeam() teamRow {
	sent := o.form.of("/people/team", "")
	level := sent.Get("level")
	return teamRow{Typed: sent.Get("name"), Choices: o.everyone(sent["person"]), Levels: []choice{
		{Label: "Nothing", Current: level == ""},
		{Value: seeFigures, Label: "Figures", Current: level == seeFigures},
		{Value: seeSessions, Label: "Sessions", Current: level == seeSessions},
	}}
}

func (o *peoplePage) newRule() ruleForm {
	sent := o.form.of("/people/rule", "")
	return ruleForm{Viewers: o.teamChoices(sent["viewer"]), Seen: o.teamChoices(sent["seen"]), Level: sent.Get("level")}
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
	return naming(names, 6)
}

// watchers are those who see something of the viewer: first who reads the
// sessions, then who sees the figures.
func (o *peoplePage) watchers() (readers, counters []viewerRow) {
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
				row.Why = append(row.Why, "you are both in "+o.teamName(a.SeenTeam))
			} else {
				row.Why = append(row.Why, o.teamName(a.ViewerTeam)+" can see "+o.teamName(a.SeenTeam))
			}
		}
		if v.Level == seeSessions {
			readers = append(readers, row)
			continue
		}
		if person.Role != roleMember {
			row.Why = append(row.Why, strings.ToLower(roleTitle(person.Role)))
		}
		counters = append(counters, row)
	}
	return readers, counters
}

// naming lists names, and counts those after the first few.
func naming(names []string, most int) string {
	switch {
	case len(names) == 0:
		return ""
	case len(names) == 1:
		return names[0]
	case len(names) > most+1:
		return strings.Join(names[:most], ", ") + " and " + strconv.Itoa(len(names)-most) + " more"
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func (p *Panel) loadPeople(ctx context.Context) (*peoplePage, error) {
	resp, err := p.clients.Organizations.Get(ctx, connect.NewRequest(&prosav1.OrganizationsServiceGetRequest{}))
	if err != nil {
		return nil, err
	}
	return &peoplePage{OrganizationsServiceGetResponse: resp.Msg, viewer: viewerFrom(ctx), Name: organizationName(resp.Msg.Organization)}, nil
}

// said are the notices after a change, by the word in the address.
var said = map[string]string{
	"invited":     "Invited. prosa sends no mail, so tell them to sign in here with that address.",
	"withdrawn":   "The invitation is withdrawn.",
	"changed":     "Saved.",
	"removed":     "Removed. They have no access any more, and their devices are logged out.",
	"team":        "Saved. The rules below say what the people of a team see.",
	"team-gone":   "The team is gone. Its people are still here.",
	"rule":        "Saved. It applies at once.",
	"rule-gone":   "The rule is gone. It applies at once.",
	"mine":        "Done. Only you see your earlier sessions now.",
	"shared":      "Done. Your earlier sessions follow the rules again.",
	"named":       "Saved.",
	"deleted":     "Their sessions are deleted.",
	"joined":      "You are in. This is who sees you. To send your sessions, open Devices.",
	"started":     "Your new organization is ready. Invite someone when you like.",
	"left":        "You left the organization.",
	"org-deleted": "The organization is deleted.",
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
	o, err := p.loadPeople(r.Context())
	if err != nil {
		slog.Error("organization failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	text, _ := refusal(refused)
	if refused != nil {
		o.form = refusedForm{path: r.URL.Path, id: r.FormValue("id")}
		if connect.CodeOf(refused) != connect.CodeAborted {
			o.form.values = r.Form
		}
	}
	data := map[string]any{
		"Title": "People", "Nav": "people", "CSRF": p.csrfFromRequest(r), "Notice": said[r.URL.Query().Get("done")], "Error": text,
		"Name": o.Name, "Named": o.Organization.Name != "", "Manages": o.manages(), "Owner": v.Person.Role == roleOwner, "Tab": tab, "From": tab,
		"PublicURL": p.cfg.PublicBaseURL, "Alone": v.alone(),
	}
	for _, t := range []choice{{Label: "People", URL: peoplePath}, {Label: "Teams and access", URL: accessPath}, {Label: "Who sees you", URL: aboutMePath}, {Label: "Activity", URL: activityPath}} {
		t.Current = t.URL == tab
		tabs, _ := data["Tabs"].([]choice)
		data["Tabs"] = append(tabs, t)
	}
	switch tab {
	case peoplePath:
		here, left := o.people()
		data["People"], data["Left"], data["Invitations"] = here, left, invitationRows(o.Invitations)
		sent := o.form.of("/people/invite", "")
		data["Roles"], data["TeamChoices"] = o.roles(cmp.Or(sent.Get("role"), roleMember)), o.teamChoices(sent["team"])
		data["Email"], data["OrganizationName"] = sent.Get("email"), sent.Get("organization")
	case accessPath:
		data["Rules"], data["Teams"], data["Managers"] = o.rules(), o.teams(), o.managers()
		data["NewTeam"], data["NewRule"] = o.newTeam(), o.newRule()
	case aboutMePath:
		data["Readers"], data["Counters"] = o.watchers()
		data["OwnSessions"], data["PrivateSessions"] = int64(o.OwnSessions), int64(o.PrivateSessions)
		data["Person"] = v.Person
	case activityPath:
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		resp, err := p.clients.Organizations.ListActivity(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceListActivityRequest{Before: before, Limit: activityRows}))
		if err != nil {
			slog.Error("activity failed", "err", err)
			p.unavailable(w, r, err)
			return
		}
		data["Activity"] = activityDays(resp.Msg.Activity)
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
}

func invitationRows(in []*prosav1.Invitation) []invitationRow {
	out := make([]invitationRow, 0, len(in))
	for _, i := range in {
		out = append(out, invitationRow{ID: i.Id, Email: i.Email, Role: roleTitle(i.Role), Teams: strings.Join(i.TeamNames, ", "), By: i.InvitedBy, At: day(i.CreatedAt)})
	}
	return out
}

// refusal is what the server says to someone who may not do a thing, or did it
// wrong. Those sentences are written for them. Anything else is a failure.
func refusal(err error) (string, bool) {
	var one *connect.Error
	if !errors.As(err, &one) {
		return "", false
	}
	switch one.Code() {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodePermissionDenied, connect.CodeFailedPrecondition, connect.CodeAborted:
		return one.Message(), true
	}
	return "", false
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
		if _, refused := refusal(err); refused {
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
		http.Redirect(w, r, withQuery(back, nil, "done", done), http.StatusSeeOther)
	}))
}

func (p *Panel) invite(ctx context.Context, r *http.Request) (string, error) {
	if name := strings.TrimSpace(r.FormValue("organization")); name != "" && viewerFrom(ctx).Organization.Name != name {
		if _, err := p.clients.Organizations.Rename(ctx, connect.NewRequest(&prosav1.OrganizationsServiceRenameRequest{Name: name})); err != nil {
			return "", err
		}
	}
	_, err := p.clients.Organizations.Invite(ctx, connect.NewRequest(&prosav1.OrganizationsServiceInviteRequest{
		Email: r.FormValue("email"), Role: cmp.Or(r.FormValue("role"), roleMember), TeamIds: r.Form["team"],
	}))
	return "invited", err
}

func (p *Panel) withdraw(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.WithdrawInvitation(ctx, connect.NewRequest(&prosav1.OrganizationsServiceWithdrawInvitationRequest{Id: r.FormValue("id")}))
	return "withdrawn", err
}

func (p *Panel) updatePerson(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.UpdatePerson(ctx, connect.NewRequest(&prosav1.OrganizationsServiceUpdatePersonRequest{
		PersonId: r.FormValue("id"), Role: r.FormValue("role"), TeamIds: r.Form["team"], Version: r.FormValue("version"),
	}))
	return "changed", err
}

func (p *Panel) removePerson(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.RemovePerson(ctx, connect.NewRequest(&prosav1.OrganizationsServiceRemovePersonRequest{PersonId: r.FormValue("id")}))
	return "removed", err
}

func (p *Panel) deleteSessions(ctx context.Context, r *http.Request) (string, error) {
	_, err := p.clients.Organizations.DeleteSessions(ctx, connect.NewRequest(&prosav1.OrganizationsServiceDeleteSessionsRequest{PersonId: r.FormValue("id")}))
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
	_, err := p.clients.Organizations.DeleteTeam(ctx, connect.NewRequest(&prosav1.OrganizationsServiceDeleteTeamRequest{Id: r.FormValue("id")}))
	return "team-gone", err
}

func (p *Panel) setAccess(ctx context.Context, r *http.Request) (string, error) {
	level := r.FormValue("level")
	change := &prosav1.OrganizationsServiceSetAccessRequest{ViewerTeam: r.FormValue("viewer"), SeenTeam: r.FormValue("seen"), Level: level}
	if r.Form.Has("before") {
		before := r.FormValue("before")
		change.Before = &before
	}
	_, err := p.clients.Organizations.SetAccess(ctx, connect.NewRequest(change))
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
	_, err := p.clients.Sessions.SetPrivate(ctx, connect.NewRequest(&prosav1.SetPrivateRequest{StartedBefore: timestamppb.New(time.Now()), Private: private}))
	if private {
		return "mine", err
	}
	return "shared", err
}

// notSharedKey marks the page that says why a session could not be shared.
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
	_, err := p.clients.Sessions.SetPrivate(r.Context(), connect.NewRequest(&prosav1.SetPrivateRequest{Id: id, Private: r.FormValue("private") == "yes"}))
	if connect.CodeOf(err) == connect.CodeFailedPrecondition { // the one above it is Only you
		again := r.Clone(context.WithValue(r.Context(), notSharedKey{}, true))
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

type activityRow struct{ Time, Person, Text string }

func activityDays(in []*prosav1.Activity) []activityDay {
	var out []activityDay
	for _, a := range in {
		at := localDay(a.At.AsTime())
		label := dayBucket(a.At.AsTime())
		if label != "Today" && label != "Yesterday" {
			label = at.Format("Monday, 2 January 2006")
		}
		if len(out) == 0 || out[len(out)-1].Day != label {
			out = append(out, activityDay{Day: label})
		}
		last := &out[len(out)-1]
		last.Rows = append(last.Rows, activityRow{Time: clock(a.At.AsTime()), Person: cmp.Or(a.Person, "Someone"), Text: activityText(a)})
	}
	return out
}

func activityText(a *prosav1.Activity) string {
	d := a.Detail
	switch a.Action {
	case "organization.created":
		return "started " + d["organization"]
	case "organization.renamed":
		return "named the organization " + d["organization"]
	case "person.invited":
		text := "invited " + cmp.Or(d["email"], "someone") + " as " + article(d["role"])
		if d["teams"] != "" {
			text += ", in " + d["teams"]
		}
		return text
	case "invitation.withdrawn":
		return "withdrew the invitation of " + cmp.Or(d["email"], "someone")
	case "invitation.declined":
		return "declined the invitation"
	case "person.joined":
		return "joined as " + article(d["role"])
	case "person.left":
		return "left"
	case "person.removed":
		return "removed " + d["person"]
	case "role.changed":
		return "made " + d["person"] + " " + article(d["role"]) + ", from " + d["before"]
	case "teams.changed":
		return "changed the teams of " + d["person"] + ": " + d["teams"] + ", from " + d["before"]
	case "team.created":
		return "made the team " + d["team"]
	case "team.renamed":
		return "renamed the team " + d["before"] + " to " + d["team"]
	case "team.deleted":
		return "deleted the team " + d["team"]
	case "team.joined":
		return "put " + d["people"] + " in " + d["team"]
	case "team.left":
		return "took " + d["people"] + " out of " + d["team"]
	case "access.changed":
		return accessText(d["viewer"], d["seen"], d["level"], d["before"])
	case "sessions.deleted":
		return "deleted the sessions of " + d["person"]
	}
	return a.Action
}

func accessText(viewer, seen, level, before string) string {
	whose := possessive(seen)
	if viewer == seen {
		viewer, whose = "the people of "+viewer, "each other’s"
	}
	switch level {
	case "nothing":
		return "took away that " + viewer + " can see " + whose + " " + before
	case seeFigures:
		if before == seeSessions {
			return "let " + viewer + " see only " + whose + " figures, no longer the sessions"
		}
	}
	return "let " + viewer + " see " + whose + " " + level
}

func article(role string) string {
	if role == roleOwner || role == roleAdmin {
		return "an " + role
	}
	return "a " + role
}
