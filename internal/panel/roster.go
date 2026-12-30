package panel

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// roster is an organization with its people, teams and rules, as the pages of
// Settings need it.
type roster struct {
	*prosav1.OrganizationsServiceGetResponse
	viewer *viewer
	lang   *i18n.Locale
	Name   string
}

func (p *Panel) loadRoster(ctx context.Context, l *i18n.Locale) (*roster, error) {
	resp, err := p.clients.Organizations.Get(ctx, connect.NewRequest(&prosav1.OrganizationsServiceGetRequest{}))
	if err != nil {
		return nil, err
	}
	resp.Msg.People = byName(l, resp.Msg.People)
	resp.Msg.Teams = slices.SortedStableFunc(slices.Values(resp.Msg.Teams), func(a, b *prosav1.Team) int { return l.Compare(a.Name, b.Name) })
	return &roster{OrganizationsServiceGetResponse: resp.Msg, viewer: viewerFrom(ctx), lang: l, Name: organizationName(l, resp.Msg.Organization)}, nil
}

func (o *roster) manages() bool { return o.viewer.manages() }

func (o *roster) owns() bool { return o.viewer.Person.Role == roleOwner }

func (o *roster) person(id string) *prosav1.Person {
	if i := slices.IndexFunc(o.People, func(p *prosav1.Person) bool { return p.Id == id }); i >= 0 {
		return o.People[i]
	}
	return nil
}

func (o *roster) team(id string) *prosav1.Team {
	if i := slices.IndexFunc(o.Teams, func(t *prosav1.Team) bool { return t.Id == id }); i >= 0 {
		return o.Teams[i]
	}
	return nil
}

func (o *roster) teamName(id string) string { return o.team(id).GetName() }

// here are the people who have not left.
func (o *roster) here() []*prosav1.Person {
	return slices.DeleteFunc(slices.Clone(o.People), func(p *prosav1.Person) bool { return p.LeftAt != nil })
}

// members are a team's people who are still here.
func (o *roster) members(team string) []*prosav1.Person {
	return slices.DeleteFunc(o.here(), func(p *prosav1.Person) bool { return !slices.Contains(p.TeamIds, team) })
}

// former are the names of those who left while in a team. Its rules still let
// others see their sessions. Who manages also knows when there are none.
func (o *roster) former(team string) string {
	var out []string
	for _, person := range o.People {
		if person.LeftAt != nil && slices.Contains(person.TeamIds, team) && (person.Sessions > 0 || !o.manages()) {
			out = append(out, person.Name)
		}
	}
	return naming(o.lang, out, 6)
}

// mayChange says whether the viewer can change the role of someone or remove them.
func (o *roster) mayChange(p *prosav1.Person) bool {
	return p != nil && p.LeftAt == nil && o.manages() && (o.owns() || p.Role != roleOwner)
}

// level is what a team sees of another one, or of itself.
func (o *roster) level(viewer, seen string) string {
	for _, a := range o.Access {
		if a.ViewerTeam == viewer && a.SeenTeam == seen {
			return a.Level
		}
	}
	return ""
}

func (o *roster) roles(current string) ticks {
	l := o.lang
	out := ticks{Name: "role", Label: l.T("Role"), Choices: []choice{
		{Value: roleMember, Label: roleTitle(l, roleMember), Title: l.T("Works here and sees what their teams see")},
		{Value: roleAdmin, Label: roleTitle(l, roleAdmin), Title: l.T("Also manages members, teams and access")},
	}}
	if o.owns() {
		out.Choices = append(out.Choices, choice{Value: roleOwner, Label: roleTitle(l, roleOwner), Title: l.T("Also manages owners and can delete the organization")})
	}
	for i := range out.Choices {
		out.Choices[i].Current = out.Choices[i].Value == current
	}
	return out
}

// teamValue is a team in a form, with the version that the page shows.
func (o *roster) teamValue(id string) string { return id + " " + o.team(id).GetVersion() }

// teamsIn takes the values of teams in a form apart.
func teamsIn(values ...string) (ids []string, versions map[string]string) {
	versions = map[string]string{}
	for _, value := range values {
		id, version, _ := strings.Cut(value, " ")
		ids, versions[id] = append(ids, id), version
	}
	return ids, versions
}

// teamTicks are all teams. Those chosen, by ID or as a form sent them, are ticked,
// and keep the version that was sent.
func (o *roster) teamTicks(chosen []string) ticks {
	out := ticks{Name: "team", Label: o.lang.T("Teams"), Many: true}
	for _, t := range o.Teams {
		one := choice{Value: o.teamValue(t.Id), Label: t.Name}
		for _, value := range chosen {
			if id, version, _ := strings.Cut(value, " "); id == t.Id {
				if one.Current = true; version != "" {
					one.Value = value
				}
			}
		}
		out.Choices = append(out.Choices, one)
	}
	return out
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
	at, form := localDay(t.AsTime()), l.Dates.DayYear
	if at.Year() == localDay(nowFn()).Year() {
		form = l.Dates.Day
	}
	return strings.ReplaceAll(l.Format(at, form), " ", "\u00a0")
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// naming lists names, and counts those after the first few.
func naming(l *i18n.Locale, names []string, most int) string {
	if len(names) > most+1 {
		return l.N(len(names)-most, "{list} and {n} more|{list} and {n} more", "list", strings.Join(names[:most], ", "))
	}
	return l.List(names)
}

// addresses takes apart what somebody typed or pasted as a list.
func addresses(typed string) []string {
	return strings.FieldsFunc(typed, func(c rune) bool { return unicode.IsSpace(c) || c == ',' || c == ';' })
}

// said are the notices after a change, by the word in the address.
var said = map[string]string{
	"invited":     i18n.Msg("Invited. prosa sends no email, so copy the link of each one."),
	"cancelled":   i18n.Msg("The invitation is cancelled, and its link does not work any more."),
	"changed":     i18n.Msg("Saved."),
	"removed":     i18n.Msg("Removed. They have no access any more, and their devices are logged out."),
	"team-gone":   i18n.Msg("The team is gone. Its people are still here."),
	"private":     i18n.Msg("Done. Your earlier sessions are private."),
	"shared":      i18n.Msg("Done. Your earlier sessions follow your teams again."),
	"deleted":     i18n.Msg("Their sessions are deleted."),
	"started":     i18n.Msg("Your new organization is ready. Invite people when you like."),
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
		return l.N(kept, "Done, except for {n} session. What started it is still private: it is in another organization of yours, or has a date that is yet to come.|Done, except for {n} sessions. What started them is still private: it is in another organization of yours, or has a date that is yet to come.")
	}
	return l.T(said[done])
}

// refusal is what the server says to someone who may not do a thing, or did it
// wrong. Those sentences are written for them. Anything else is a failure.
func refusal(l *i18n.Locale, err error) (string, bool) {
	var one *connect.Error
	if !errors.As(err, &one) {
		return "", false
	}
	switch one.Code() {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodePermissionDenied, connect.CodeFailedPrecondition, connect.CodeAborted, connect.CodeResourceExhausted:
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

// levelTitle names what is seen of someone.
func levelTitle(l *i18n.Locale, level string) string {
	switch level {
	case seeSessions:
		return l.T("Full sessions")
	case seeFigures:
		return l.T("Usage only")
	}
	return l.T("None // of a team is seen")
}

func levelAbout(l *i18n.Locale, level string) string {
	switch level {
	case seeSessions:
		return l.T("All of that and the whole conversation")
	case seeFigures:
		return l.T("When, how long, agent, model, project and cost")
	}
	return l.T("Not even that there is a session")
}

// levels are the marks of what is seen, by the name of the drawing.
var levels = map[string]string{"": "none", seeFigures: "usage", seeSessions: "full"}

func levelTicks(l *i18n.Locale, name, label, current string) ticks {
	out := ticks{Name: name, Label: label}
	for _, level := range []string{"", seeFigures, seeSessions} {
		out.Choices = append(out.Choices, choice{Value: cmp.Or(level, "none"), Label: levelTitle(l, level), Title: levelAbout(l, level), Current: level == current})
	}
	return out
}

// levelIn is a level as a form sends it.
func levelIn(value string) string {
	if value == "none" {
		return ""
	}
	return value
}
