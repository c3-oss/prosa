package panel

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

const accessPath = "/settings/access"

// levelCell is what one team sees of another, or of itself. Without Choices it is
// only to read.
type levelCell struct {
	ID         string // of its button, so that the focus finds it again
	Mark, Word string // the mark is "none", "usage" or "full"
	Title      string // all of it in words
	Question   template.HTML
	Choices    []levelChoice
	Wide       bool // over both columns
}

// Icon is the drawing of the level.
func (c levelCell) Icon() template.HTML { return icon(c.Mark) }

type levelChoice struct {
	Value              string
	Mark, Label, About string
	Current            bool
}

func (c levelChoice) Icon() template.HTML { return icon(c.Mark) }

// levelRow is what the people of one team see.
type levelRow struct {
	Row   thing
	Cells []levelCell
}

func (o *roster) cell(viewer, seen *prosav1.Team) levelCell {
	l, now := o.lang, o.level(viewer.Id, seen.Id)
	c := levelCell{ID: "see-" + viewer.Id + "-" + seen.Id, Mark: levels[now], Word: levelTitle(l, now)}
	c.Title = l.T("What {viewer} sees of {seen}: {level}", "viewer", viewer.Name, "seen", seen.Name, "level", c.Word)
	c.Question = l.Rich("People in *{viewer}* see of *{seen}*", "viewer", viewer.Name, "seen", seen.Name)
	if viewer.Id == seen.Id {
		c.Title = l.T("What people in {team} see of each other: {level}", "team", viewer.Name, "level", c.Word)
		c.Question = l.Rich("People in *{team}* see of each other", "team", viewer.Name)
	}
	if !o.manages() {
		return c
	}
	for _, level := range []string{"", seeFigures, seeSessions} {
		c.Choices = append(c.Choices, levelChoice{
			Value: o.accessValue(viewer.Id, seen.Id, now, level), Mark: levels[level], Label: levelTitle(l, level), About: levelAbout(l, level), Current: level == now,
		})
	}
	return c
}

// accessValue is a change in one button: both teams with the versions on the page,
// what the one sees of the other there, and what it is to see.
func (o *roster) accessValue(viewer, seen, now, level string) string {
	return strings.Join([]string{o.teamValue(viewer), o.teamValue(seen), cmp.Or(now, "none"), cmp.Or(level, "none")}, " ")
}

func (o *roster) grid() []levelRow {
	var out []levelRow
	for _, viewer := range o.Teams {
		row := levelRow{Row: thing{Face: avatar("team", viewer.Name), Name: viewer.Name, Note: o.peopleCount(viewer.Id)}}
		for _, seen := range o.Teams {
			row.Cells = append(row.Cells, o.cell(viewer, seen))
		}
		out = append(out, row)
	}
	return out
}

// crossOf is the part of the grid that is about one team: itself, then what it sees
// of the others and they of it.
func (o *roster) crossOf(t *prosav1.Team) []levelRow {
	inside := o.cell(t, t)
	inside.Wide = true
	out := []levelRow{{Row: thing{Name: o.lang.T("Each other // the people of a team")}, Cells: []levelCell{inside}}}
	for _, other := range o.Teams {
		if other.Id != t.Id {
			out = append(out, levelRow{
				Row: thing{Face: avatar("team", other.Name, "is-small"), Name: other.Name}, Cells: []levelCell{o.cell(t, other), o.cell(other, t)},
			})
		}
	}
	return out
}

// accessSaid is the last change, in words, with what takes it back, or why there was
// none.
type accessSaid struct {
	Text  template.HTML
	Undo  string
	Wrong string
}

// saidOfLevels says what a team sees now, of another one and of itself.
var saidOfLevels = map[string][2]string{
	"":          {i18n.Msg("*{viewer}* sees nothing of *{seen}* now."), i18n.Msg("People in *{viewer}* see nothing of each other now.")},
	seeFigures:  {i18n.Msg("*{viewer}* sees the usage of *{seen}* now."), i18n.Msg("People in *{viewer}* see each other’s usage now.")},
	seeSessions: {i18n.Msg("*{viewer}* sees the full sessions of *{seen}* now."), i18n.Msg("People in *{viewer}* see each other’s full sessions now.")},
}

// changeMark shows that an address comes from a change made in this session, and is
// not a link that somebody wrote.
func (p *Panel) changeMark(r *http.Request, viewer, seen, was string) string {
	mac := hmac.New(sha256.New, []byte(p.csrfFromRequest(r)))
	fmt.Fprintf(mac, "%q %q %q", viewer, seen, was)
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func (p *Panel) accessSaid(r *http.Request, o *roster, wrong trouble) *accessSaid {
	if wrong.Text != "" {
		return &accessSaid{Wrong: wrong.Text}
	}
	q := r.URL.Query()
	viewer, seen, was := o.team(q.Get("viewer")), o.team(q.Get("seen")), levelIn(q.Get("was"))
	made := p.changeMark(r, q.Get("viewer"), q.Get("seen"), q.Get("was"))
	if viewer == nil || seen == nil || !o.manages() || !hmac.Equal([]byte(made), []byte(q.Get("made"))) {
		return nil
	}
	now := o.level(viewer.Id, seen.Id)
	if _, known := levels[was]; !known || now == was {
		return nil
	}
	return &accessSaid{
		Text: o.lang.Rich(saidOfLevels[now][btoi(viewer.Id == seen.Id)], "viewer", viewer.Name, "seen", seen.Name),
		Undo: o.accessValue(viewer.Id, seen.Id, now, was),
	}
}

func (p *Panel) handleAccess(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		byManagers(action(drawAccess, setAccess))(p, w, r)
		return
	}
	drawAccess(p, w, r, trouble{})
}

func drawAccess(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble) {
	if r.PostFormValue("team") != "" {
		again := r.Clone(r.Context())
		again.SetPathValue("id", r.PostFormValue("team"))
		drawTeam(p, w, again, wrong)
		return
	}
	withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		own := map[string]any{"Manages": o.manages(), "Rows": o.grid(), "Said": p.accessSaid(r, o, wrong), "Blank": o.noTeams()}
		var heads []string
		for _, t := range o.Teams {
			heads = append(heads, t.Name)
		}
		own["Teams"], own["Many"] = heads, len(heads) > 6
		p.drawSettings(w, r, "access", "access", own)
	})(p, w, r)
}

// setAccess takes the value of one button apart, as accessValue puts it together.
func setAccess(p *Panel, r *http.Request) (string, error) {
	part := strings.Fields(r.PostFormValue("set"))
	if len(part) != 6 {
		return "", connect.NewError(connect.CodeInvalidArgument, errText(langOf(r).T("Choose what they can see.")))
	}
	viewer, seen, before, level := part[0], part[2], levelIn(part[4]), levelIn(part[5])
	_, err := p.clients.Organizations.SetAccess(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceSetAccessRequest{
		ViewerTeam: viewer, SeenTeam: seen, Level: level, Before: before, TeamVersions: map[string]string{viewer: part[1], seen: part[3]},
	}))
	back := accessPath
	if team := r.PostFormValue("team"); team != "" {
		back = teamsPath + "/" + url.PathEscape(team)
	}
	return withQuery(back, nil, "viewer", viewer, "seen", seen, "was", part[4], "made", p.changeMark(r, viewer, seen, part[4])), err
}
