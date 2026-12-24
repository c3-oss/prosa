package panel

import (
	"net/http"
	"net/url"
	"slices"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

const teamsPath = "/settings/teams"

type teamRow struct {
	Row     thing
	Faces   *faces
	Members string
	Inside  string // what they see of each other
	Menu    rowMenu
}

func (o *roster) peopleCount(team string) string {
	if n := len(o.members(team)); n > 0 {
		return o.lang.N(n, "{n} person|{n} people")
	}
	return o.lang.T("Nobody yet")
}

func (o *roster) facesOf(team string) *faces {
	var all []face
	for _, person := range o.members(team) {
		all = append(all, face{Kind: "person", Name: person.Name})
	}
	if len(all) == 0 {
		return nil
	}
	f := newFaces(o.lang.T("Members"), all, 5)
	return &f
}

func (p *Panel) handleTeams(w http.ResponseWriter, r *http.Request) { drawTeams(p, w, r, trouble{}) }

func drawTeams(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble) {
	withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		var rows []teamRow
		for _, t := range o.Teams {
			rows = append(rows, teamRow{
				Row:   thing{Face: avatar("team", t.Name), Name: t.Name, URL: teamsPath + "/" + t.Id},
				Faces: o.facesOf(t.Id), Members: o.peopleCount(t.Id), Inside: levelTitle(o.lang, o.level(t.Id, t.Id)), Menu: o.teamMenu(t, p.csrfFromRequest(r)),
			})
		}
		p.drawSettings(w, r, "teams", "teams", map[string]any{
			"Manages": o.manages(), "Teams": rows, "Find": len(rows) > 9, "Blank": o.noTeams(), "Notice": doneText(o.lang, r.URL.Query()), "Wrong": wrong,
		})
	})(p, w, r)
}

// noTeams is where Teams and Access begin.
func (o *roster) noTeams() blank {
	l := o.lang
	out := blank{Title: l.T("No teams yet"), Text: l.T("With teams you choose who sees whose sessions. Until then each person sees only their own.")}
	if o.manages() {
		out.Action, out.URL, out.Dialog = l.T("New team"), teamsPath+"/new", true
	}
	return out
}

func (o *roster) teamMenu(t *prosav1.Team, csrf string) rowMenu {
	if !o.manages() {
		return rowMenu{}
	}
	l := o.lang
	return rowMenu{Name: t.Name, CSRF: csrf, Items: []menuItem{
		{Label: l.T("Rename"), URL: teamsPath + "/" + t.Id + "/rename", Dialog: true},
		{
			Label: l.T("Delete team"), Post: teamsPath + "/delete", Fields: map[string]string{"id": t.Id, "version": t.Version}, Danger: true,
			Confirm: l.T("Delete {team}? Its people stay in the organization, and nobody sees anything through this team any more.", "team", t.Name),
		},
	}}
}

// peopleTicks are the people to put in a team, those already in it left out.
func (o *roster) peopleTicks(team string, chosen []string) ticks {
	out := ticks{Name: "person", Label: o.lang.T("Members"), Many: true}
	for _, person := range o.here() {
		if team == "" || !slices.Contains(person.TeamIds, team) {
			out.Choices = append(out.Choices, choice{Value: person.Id, Label: person.Name, Title: person.Email, Current: slices.Contains(chosen, person.Id)})
		}
	}
	return out
}

func newTeamForm(_ *Panel, _ *http.Request, o *roster, sent url.Values) *smallForm {
	l := o.lang
	return &smallForm{
		Title: l.T("New team"), Post: teamsPath + "/new", Action: l.T("Create team"), Back: teamsPath,
		Fields: []formField{{Name: "name", Label: l.T("Name"), Value: sent.Get("name"), First: true}},
		Ticks: []ticks{
			o.peopleTicks("", sent["person"]),
			levelTicks(l, "level", l.T("What they see of each other"), levelIn(typed(sent, "level", ""))),
		},
	}
}

func newTeam(p *Panel, _ http.ResponseWriter, r *http.Request, _ *roster) (string, error) {
	resp, err := p.clients.Organizations.SaveTeam(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceSaveTeamRequest{
		Name: r.PostFormValue("name"), PersonIds: r.PostForm["person"], Level: levelIn(r.PostFormValue("level")),
	}))
	if err != nil {
		return "", err
	}
	return teamsPath + "/" + resp.Msg.Id, nil
}

func (p *Panel) handleTeam(w http.ResponseWriter, r *http.Request) { drawTeam(p, w, r, trouble{}) }

// drawTeam is the page of one team. A form of it says which one it was on.
func drawTeam(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble) {
	withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		t := o.team(firstNonEmpty(r.PathValue("id"), r.FormValue("id")))
		if t == nil {
			if wrong.Text != "" { // it has just gone
				drawTeams(p, w, r, wrong)
				return
			}
			p.missing(w, r)
			return
		}
		l, csrf := o.lang, p.csrfFromRequest(r)
		var people []memberRow
		for _, person := range o.members(t.Id) {
			row := memberRow{Row: thing{Face: avatar("person", person.Name), Name: person.Name, Note: roleTitle(l, person.Role)}, Menu: rowMenu{Name: person.Name, CSRF: csrf}}
			if person.Id == o.viewer.Person.Id {
				row.Row.Tag = l.T("You // whose sessions")
			} else {
				row.Menu.Items = seeItems(o, person)
			}
			if o.manages() {
				row.Menu.Items = append(row.Menu.Items, menuItem{
					Label: l.T("Remove from {team}", "team", t.Name), Post: teamsPath + "/remove", Danger: true,
					Fields: map[string]string{"id": t.Id, "version": t.Version, "person": person.Id},
				})
			}
			people = append(people, row)
		}
		said := trouble{}
		if r.URL.Path == accessPath { // the grid says it beside itself
			said, wrong = wrong, said
		}
		page := map[string]any{
			"Title": t.Name, "Team": t, "Manages": o.manages(), "People": people, "Former": o.former(t.Id), "Menu": o.teamMenu(t, csrf),
			"CanAdd": o.manages() && len(o.peopleTicks(t.Id, nil).Choices) > 0,
			"Notice": doneText(l, r.URL.Query()), "Wrong": wrong, "Cross": o.crossOf(t), "Said": p.accessSaid(r, o, said),
		}
		p.drawSettings(w, r, "teams", "team", page)
	})(p, w, r)
}

func renameTeamForm(_ *Panel, r *http.Request, o *roster, sent url.Values) *smallForm {
	t := o.team(r.PathValue("id"))
	if t == nil {
		return nil
	}
	l := o.lang
	return &smallForm{
		Title: l.T("Rename {team}", "team", t.Name), Post: r.URL.Path, Action: l.T("Save"), Back: teamsPath + "/" + t.Id,
		Hidden: map[string]string{"version": typed(sent, "version", t.Version)},
		Fields: []formField{{Name: "name", Label: l.T("Name"), Value: typed(sent, "name", t.Name), First: true}},
	}
}

func renameTeam(p *Panel, _ http.ResponseWriter, r *http.Request, o *roster) (string, error) {
	name := r.PostFormValue("name")
	if name == "" { // the server takes that as the one there is
		return "", connect.NewError(connect.CodeInvalidArgument, errText(o.lang.T("Type a name for the team.")))
	}
	_, err := p.clients.Organizations.SaveTeam(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceSaveTeamRequest{
		Id: r.PathValue("id"), Name: name, Version: r.PostFormValue("version"),
	}))
	return teamsPath + "/" + r.PathValue("id"), err
}

type errText string

func (e errText) Error() string { return string(e) }

func addPeopleForm(_ *Panel, r *http.Request, o *roster, sent url.Values) *smallForm {
	t := o.team(r.PathValue("id"))
	if t == nil {
		return nil
	}
	l := o.lang
	f := &smallForm{
		Title: l.T("Add people to {team}", "team", t.Name), Post: r.URL.Path, Action: l.T("Add // people to a team"), Back: teamsPath + "/" + t.Id,
		Hidden: map[string]string{"version": typed(sent, "version", t.Version)},
		Ticks:  []ticks{o.peopleTicks(t.Id, sent["person"])},
	}
	if o.level(t.Id, t.Id) != "" {
		f.Text = l.T("They see what this team sees, and the others in it see them the same way.")
	}
	return f
}

func addPeople(p *Panel, _ http.ResponseWriter, r *http.Request, _ *roster) (string, error) {
	_, err := p.clients.Organizations.SaveTeam(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceSaveTeamRequest{
		Id: r.PathValue("id"), PersonIds: r.PostForm["person"], Version: r.PostFormValue("version"),
	}))
	return teamsPath + "/" + r.PathValue("id"), err
}

func (p *Panel) removeFromTeam(r *http.Request) (string, error) {
	id := r.PostFormValue("id")
	_, err := p.clients.Organizations.SaveTeam(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceSaveTeamRequest{
		Id: id, LeavingIds: []string{r.PostFormValue("person")}, Version: r.PostFormValue("version"),
	}))
	return teamsPath + "/" + url.PathEscape(id), err
}

func (p *Panel) deleteTeam(r *http.Request) (string, error) {
	_, err := p.clients.Organizations.DeleteTeam(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceDeleteTeamRequest{Id: r.PostFormValue("id"), Version: r.PostFormValue("version")}))
	return teamsPath + "?done=team-gone", err
}
