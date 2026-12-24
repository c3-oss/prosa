package panel

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/rpc"
)

// frame is what the top of every page says about the viewer. Alone in one
// organization there is nothing to say, and it stays as it is without any.
type frame struct {
	Name         string
	Organization string // the current one, when there is another to go to
	Others       []choice
	Invitations  []string // the organizations that wait for an answer
	People       bool     // the organization has people to show
	Become       bool     // the development login can make them someone else
	News         *news
}

func (p *Panel) frameFor(r *http.Request) frame {
	l, v := langOf(r), viewerFrom(r.Context())
	f := frame{Name: v.Person.Name, People: !v.alone(), News: newsFor(r)}
	f.Become = p.cfg.DevLoginEmail != "" && f.People
	if len(v.All) > 1 || len(v.Invitations) > 0 {
		f.Organization = v.nameOf(l, v.Organization)
	}
	for _, o := range v.All {
		if o.Id != v.Organization.Id {
			f.Others = append(f.Others, choice{Value: o.Id, Label: v.nameOf(l, o)})
		}
	}
	for _, i := range v.Invitations {
		f.Invitations = append(f.Invitations, invitedTo(l, i))
	}
	return f
}

func invitedTo(l *i18n.Locale, i *prosav1.Invitation) string {
	return cmp.Or(i.OrganizationName, l.T("The organization of {name}", "name", i.InvitedBy))
}

// enterOrganization gives the browser a new cookie for another organization. Its
// form token is new too, so a page of the one before cannot change this one.
func (p *Panel) enterOrganization(w http.ResponseWriter, r *http.Request, id, next string) {
	v := viewerFrom(r.Context())
	if err := p.cookie.Issue(w, v.Email, id); err != nil {
		slog.Error("cookie issue failed", "err", err)
		http.Error(w, "internal panel error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// handleSwitch goes to another organization of the viewer.
func (p *Panel) handleSwitch(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("organization")
	for _, o := range viewerFrom(r.Context()).All {
		if r.Method == http.MethodPost && o.Id == id {
			p.enterOrganization(w, r, id, cmp.Or(safeNextPath(r.FormValue("next")), "/"))
			return
		}
	}
	p.missing(w, r)
}

// placeOf finds a session that is not in this organization in another one of the
// viewer, nil when they may not read it there either.
func (p *Panel) placeOf(ctx context.Context, id string) *prosav1.Organization {
	v := viewerFrom(ctx)
	for _, o := range v.All {
		if o.Id == v.Organization.Id {
			continue
		}
		there := rpc.WithViewer(ctx, rpc.Viewer{Email: v.Email, Organization: o.Id})
		if _, err := p.clients.Sessions.Get(there, connect.NewRequest(&prosav1.GetRequest{Id: id, TurnLimit: 1})); err == nil {
			return o
		}
	}
	return nil
}

type joinRow struct {
	ID, Name, By, Email, Role, Teams string
	Readers, Counters                string
	Terms                            string
}

// handleJoin shows the invitations that wait for the viewer, and who would see
// their sessions.
func (p *Panel) handleJoin(w http.ResponseWriter, r *http.Request) { p.drawJoin(w, r, "") }

func (p *Panel) drawJoin(w http.ResponseWriter, r *http.Request, refused string) {
	l, v := langOf(r), viewerFrom(r.Context())
	next := safeNextPath(r.FormValue("next")) // where they were going
	if len(v.Invitations) == 0 && refused == "" {
		http.Redirect(w, r, cmp.Or(next, "/"), http.StatusFound)
		return
	}
	rows := make([]joinRow, 0, len(v.Invitations))
	for _, i := range v.Invitations {
		row := joinRow{ID: i.Id, Name: invitedTo(l, i), By: i.InvitedBy, Email: i.Email, Role: asRole(l, i.Role), Teams: l.List(i.TeamNames), Readers: l.List(i.Readers), Counters: l.List(i.Counters), Terms: i.Terms}
		rows = append(rows, row)
	}
	if refused != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	p.render(w, r, "join", map[string]any{
		"CSRF": p.csrfFromRequest(r), "Invitations": rows, "Error": refused, "Home": v.Organization.Id != "", "Person": v.Person, "Next": next,
	})
}

func (p *Panel) handleAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, joinPath, http.StatusFound)
		return
	}
	accept := r.FormValue("answer") == "yes"
	resp, err := p.clients.Organizations.AnswerInvitation(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceAnswerInvitationRequest{
		Id: r.FormValue("id"), Accept: accept, Terms: r.FormValue("terms"),
	}))
	if text, refused := refusal(langOf(r), err); refused {
		p.drawJoin(w, r, text)
		return
	}
	if err != nil {
		slog.Error("invitation answer failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	if !accept {
		http.Redirect(w, r, withQuery(joinPath, nil, "next", safeNextPath(r.FormValue("next"))), http.StatusSeeOther)
		return
	}
	next := cmp.Or(safeNextPath(r.FormValue("next")), withQuery(aboutMePath, nil, "done", "joined"))
	p.enterOrganization(w, r, resp.Msg.OrganizationId, next)
}

// handleLeave ends the viewer's access to the organization they are in.
func (p *Panel) handleLeave(w http.ResponseWriter, r *http.Request) {
	_, err := p.clients.Organizations.Leave(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceLeaveRequest{}))
	p.leftOrganization(w, r, err, "left")
}

func (p *Panel) handleDeleteOrganization(w http.ResponseWriter, r *http.Request) {
	resp, err := p.clients.Organizations.Delete(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceDeleteRequest{Name: r.FormValue("name")}))
	done := "org-deleted"
	if err == nil && resp.Msg.FilesLeft > 0 {
		done = "org-deleted-later"
	}
	p.leftOrganization(w, r, err, done)
}

func (p *Panel) leftOrganization(w http.ResponseWriter, r *http.Request, err error, done string) {
	if text, refused := refusal(langOf(r), err); refused {
		if done == "org-deleted" {
			data := p.settingsData(r, "", trouble{})
			data["OrganizationError"] = text
			p.render(w, r, "settings", data)
			return
		}
		p.drawPeople(w, r, err)
		return
	}
	if err != nil {
		slog.Error("leaving failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	for _, o := range viewerFrom(r.Context()).All {
		if o.Id != viewerFrom(r.Context()).Organization.Id {
			p.enterOrganization(w, r, o.Id, withQuery("/settings", nil, "done", done))
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleStartOrganization makes another organization and goes there.
func (p *Panel) handleStartOrganization(w http.ResponseWriter, r *http.Request) {
	resp, err := p.clients.Organizations.Create(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceCreateRequest{Name: r.FormValue("name")}))
	if text, refused := refusal(langOf(r), err); refused {
		if r.FormValue("from") == peoplePath { // someone alone starts it there
			p.drawPeople(w, r, err)
			return
		}
		data := p.settingsData(r, "", trouble{})
		data["OrganizationError"], data["NewOrganization"] = text, r.FormValue("name")
		p.render(w, r, "settings", data)
		return
	}
	if err != nil {
		slog.Error("organization create failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	p.enterOrganization(w, r, resp.Msg.Id, withQuery(peoplePath, nil, "done", "started"))
}
