package panel

import (
	"context"
	"html/template"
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
	"github.com/c3-oss/prosa/internal/i18n"
)

const privacyPath = "/settings/privacy"

// viewerRow is someone who sees the person that looks at the page, and why.
type viewerRow struct {
	Row        thing
	Mark, Word string // the level, as in a levelCell
}

func (v viewerRow) Icon() template.HTML { return icon(v.Mark) }

func (p *Panel) handlePrivacy(w http.ResponseWriter, r *http.Request) {
	drawPrivacy(p, w, r, trouble{})
}

func drawPrivacy(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble) {
	withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		p.drawSettings(w, r, "privacy", "privacy", map[string]any{
			"Name": o.Name, "Viewers": o.watchers(), "Own": int(o.OwnSessions), "Private": int(o.PrivateSessions), "Audience": o.Audience,
			"Notice": doneText(o.lang, r.URL.Query()), "Wrong": wrong,
		})
	})(p, w, r)
}

// watchers are those who see something of the viewer: first who reads the
// sessions, then who sees the figures.
func (o *roster) watchers() []viewerRow {
	l := o.lang
	var readers, counters []viewerRow
	mine := map[string]bool{}
	for _, t := range o.Teams {
		mine[t.Id] = slices.Contains(t.PersonIds, o.viewer.Person.Id)
	}
	for _, v := range o.Viewers {
		person := o.person(v.Id)
		if person == nil {
			continue
		}
		var why []string
		for _, a := range o.Access {
			if a.Level != v.Level || !mine[a.SeenTeam] || !slices.Contains(person.TeamIds, a.ViewerTeam) {
				continue
			}
			if a.ViewerTeam == a.SeenTeam {
				why = append(why, l.T("you are both in {team}", "team", o.teamName(a.SeenTeam)))
			} else {
				why = append(why, l.T("{viewer} sees {seen} // teams", "viewer", o.teamName(a.ViewerTeam), "seen", o.teamName(a.SeenTeam)))
			}
		}
		if v.Level != seeSessions && person.Role != roleMember {
			why = append(why, roleTitle(l, person.Role))
		}
		row := viewerRow{Row: thing{Face: avatar("person", v.Name), Name: v.Name, Note: i18n.Upper(strings.Join(why, ", "))}, Mark: levels[v.Level], Word: levelTitle(l, v.Level)}
		if v.Level == seeSessions {
			readers = append(readers, row)
		} else {
			counters = append(counters, row)
		}
	}
	return append(readers, counters...)
}

// keepEarlier marks everything until now as only for the viewer, or undoes it.
func (p *Panel) keepEarlier(r *http.Request) (string, error) {
	private := r.FormValue("private") == "yes"
	resp, err := p.clients.Sessions.SetPrivate(r.Context(), connect.NewRequest(&prosav1.SetPrivateRequest{
		StartedBefore: timestamppb.New(time.Now()), Private: private, Audience: r.FormValue("audience"),
	}))
	switch {
	case err != nil:
		return "", err
	case private:
		return privacyPath + "?done=private", nil
	case resp.Msg.Kept > 0:
		return withQuery(privacyPath, nil, "done", "shared", "kept", strconv.Itoa(int(resp.Msg.Kept))), nil
	}
	return privacyPath + "?done=shared", nil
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
