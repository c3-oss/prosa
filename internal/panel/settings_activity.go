package panel

import (
	"cmp"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	activityPath = "/settings/activity"
	activityRows = 50
)

// handleActivity lists what changed in the organization, the latest first.
func (p *Panel) handleActivity(w http.ResponseWriter, r *http.Request) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	resp, err := p.clients.Organizations.ListActivity(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceListActivityRequest{Before: before, Limit: activityRows}))
	if err != nil {
		slog.Error("activity failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	page := map[string]any{"Months": activityMonths(langOf(r), resp.Msg.Activity)}
	if n := len(resp.Msg.Activity); resp.Msg.More && n > 0 {
		page["Earlier"] = withQuery(activityPath, nil, "before", strconv.FormatInt(resp.Msg.Activity[n-1].Id, 10))
	}
	p.drawSettings(w, r, "activity", "activity", page)
}

// activityMonth is what changed in one month, the latest first.
type activityMonth struct {
	Month string
	Rows  []activityRow
}

type activityRow struct {
	Face template.HTML
	Time string
	Text template.HTML
}

func activityMonths(l *i18n.Locale, in []*prosav1.Activity) []activityMonth {
	var out []activityMonth
	for _, a := range in {
		at := localDay(a.At.AsTime())
		label := i18n.Upper(l.Format(at, l.Dates.Month))
		if len(out) == 0 || out[len(out)-1].Month != label {
			out = append(out, activityMonth{Month: label})
		}
		last := &out[len(out)-1]
		who := avatar("person", a.Person, "is-small")
		if a.Person == "" { // it happened to an invitation
			who = avatar("icon", "mail", "is-small")
		}
		last.Rows = append(last.Rows, activityRow{Face: who, Time: l.Stamp(cmp.Or(nearDay(l, at), l.Format(at, l.Dates.Day)), clock(l, a.At.AsTime())), Text: activityText(l, a)})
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
			return say(i18n.Msg("*{person}* cancelled an invitation"))
		}
		return say(i18n.Msg("*{person}* cancelled the invitation to {email}"))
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
	texts := [2]string{i18n.Msg("*{person}* gave {viewer} the full sessions of {seen}"), i18n.Msg("*{person}* let the people in {viewer} see each other’s full sessions")}
	switch {
	case level == "nothing":
		texts = [2]string{i18n.Msg("*{person}* took {seen} away from what {viewer} sees"), i18n.Msg("*{person}* stopped the people in {viewer} from seeing each other")}
	case level == seeFigures && before == seeSessions:
		texts = [2]string{i18n.Msg("*{person}* left {viewer} only the usage of {seen}"), i18n.Msg("*{person}* left the people in {viewer} only each other’s usage")}
	case level == seeFigures:
		texts = [2]string{i18n.Msg("*{person}* gave {viewer} the usage of {seen}"), i18n.Msg("*{person}* let the people in {viewer} see each other’s usage")}
	}
	return texts[btoi(inside)]
}
