package panel

import (
	"log/slog"
	"net/http"
	"net/url"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// inOrganizationNow shows an entry of Settings to whoever is in an organization, and
// inSharedOne only when others are there too.
func inOrganizationNow(_ *Panel, r *http.Request) bool {
	return viewerFrom(r.Context()).Organization.Id != ""
}

func inSharedOne(_ *Panel, r *http.Request) bool { return !viewerFrom(r.Context()).alone() }

// runsTheServer is not true for an owner of an organization: there are many of them.
func runsTheServer(_ *Panel, r *http.Request) bool { return viewerFrom(r.Context()).Founder }

func organizationTitle(_ *Panel, r *http.Request) string {
	v := viewerFrom(r.Context())
	return v.nameOf(langOf(r), v.Organization)
}

// generalPage is what someone can do with the organization as a whole.
type generalPage struct {
	Name        string
	Named       bool
	CanRename   bool
	CanLeave    bool
	StayBecause string // why they cannot leave
	Owns        bool
	KeepBecause string // why it cannot be deleted
}

func newGeneralPage(l *i18n.Locale, v *viewer, o *roster) *generalPage {
	owners, here := 0, o.here()
	for _, p := range here {
		owners += btoi(p.Role == roleOwner)
	}
	g := &generalPage{Name: o.Name, Named: o.Organization.GetName() != "", CanRename: o.manages(), CanLeave: len(here) > 1, Owns: o.owns()}
	if o.owns() && owners < 2 {
		g.StayBecause = l.T("You are the only owner. Make someone else one first.")
	}
	switch {
	case len(here) > 1:
		g.KeepBecause = l.N(len(here)-1, "Remove the other member first.|Remove the other {n} members first.")
	case len(v.All) < 2:
		g.KeepBecause = l.T("This is your only organization.")
	case !g.Named:
		g.KeepBecause = l.T("Name it first.")
	}
	return g
}

func (p *Panel) handleGeneral(w http.ResponseWriter, r *http.Request) {
	drawGeneral(p, w, r, trouble{})
}

func drawGeneral(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble) {
	withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		p.drawSettings(w, r, "general", "general", map[string]any{
			"General": newGeneralPage(o.lang, o.viewer, o), "Notice": doneText(o.lang, r.URL.Query()), "Wrong": wrong,
		})
	})(p, w, r)
}

func renameForm(_ *Panel, _ *http.Request, o *roster, sent url.Values) *smallForm {
	l := o.lang
	return &smallForm{
		Title: l.T("Name of the organization"), Post: "/settings/general/rename", Action: l.T("Save"), Back: "/settings/general",
		Fields: []formField{{Name: "name", Label: l.T("Name"), Value: typed(sent, "name", o.Organization.GetName()), First: true}},
	}
}

// typed is what a form sent, or what there is when nothing was sent.
func typed(sent url.Values, name, now string) string {
	if sent == nil {
		return now
	}
	return sent.Get(name)
}

func rename(p *Panel, _ http.ResponseWriter, r *http.Request, _ *roster) (string, error) {
	_, err := p.clients.Organizations.Rename(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceRenameRequest{Name: r.FormValue("name")}))
	return "/settings/general?done=changed", err
}

func newOrganizationForm(_ *Panel, _ *http.Request, o *roster, sent url.Values) *smallForm {
	l := o.lang
	return &smallForm{
		Title: l.T("New organization"), Text: l.T("It has its own people, teams and sessions. You choose there which computers send to it."),
		Post: "/settings/general/new", Action: l.T("Create organization"), Back: "/settings/general",
		Fields: []formField{{Name: "name", Label: l.T("Name"), Value: sent.Get("name"), First: true}},
	}
}

func newOrganization(p *Panel, w http.ResponseWriter, r *http.Request, _ *roster) (string, error) {
	id, err := p.startOrganization(r)
	if err != nil {
		return "", err
	}
	return "/settings/members?done=started", p.cookie.Issue(w, viewerFrom(r.Context()).Email, id)
}

func deleteOrganizationForm(_ *Panel, _ *http.Request, o *roster, sent url.Values) *smallForm {
	l := o.lang
	if g := newGeneralPage(l, o.viewer, o); !g.Owns || g.KeepBecause != "" {
		return nil
	}
	return &smallForm{
		Title: l.T("Delete {organization}?", "organization", o.Name), Text: l.T("Every session in it is deleted for good. Nobody can bring them back."),
		Post: "/settings/general/delete", Action: l.T("Delete {organization}", "organization", o.Name), Back: "/settings/general", Danger: true,
		Fields: []formField{{Name: "name", Label: l.T("Type {name} to go on", "name", o.Name), Value: sent.Get("name"), First: true}},
	}
}

func deleteOrganization(p *Panel, w http.ResponseWriter, r *http.Request, _ *roster) (string, error) {
	resp, err := p.clients.Organizations.Delete(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceDeleteRequest{Name: r.FormValue("name")}))
	if err != nil {
		return "", err
	}
	if resp.Msg.FilesLeft > 0 {
		return p.goElsewhere(w, r, "org-deleted-later"), nil
	}
	return p.goElsewhere(w, r, "org-deleted"), nil
}

// handleLeave ends the viewer's access to the organization they are in.
func (p *Panel) handleLeave(w http.ResponseWriter, r *http.Request) {
	action(drawGeneral, func(p *Panel, r *http.Request) (string, error) {
		if _, err := p.clients.Organizations.Leave(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceLeaveRequest{})); err != nil {
			return "", err
		}
		return p.goElsewhere(w, r, "left"), nil
	})(p, w, r)
}

// goElsewhere is where someone goes on who is no longer in this organization: another
// one of theirs, or the first steps.
func (p *Panel) goElsewhere(w http.ResponseWriter, r *http.Request, done string) string {
	v := viewerFrom(r.Context())
	for _, o := range v.All {
		if o.Id == v.Organization.Id {
			continue
		}
		if err := p.cookie.Issue(w, v.Email, o.Id); err != nil {
			slog.Error("cookie issue failed", "err", err)
			return "/"
		}
		return withQuery("/settings/general", nil, "done", done)
	}
	return "/"
}

func yourNameForm(_ *Panel, _ *http.Request, o *roster, sent url.Values) *smallForm {
	l := o.lang
	return &smallForm{
		Title: l.T("Your name"), Text: l.T("How others see you."), Post: "/settings/account/name", Action: l.T("Save"), Back: "/settings/account",
		Fields: []formField{{Name: "name", Label: l.T("Name"), Value: typed(sent, "name", o.viewer.Person.Name), First: true}},
	}
}

func setYourName(p *Panel, _ http.ResponseWriter, r *http.Request, _ *roster) (string, error) {
	_, err := p.clients.Organizations.SetName(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceSetNameRequest{Name: r.FormValue("name")}))
	return "/settings/account", err
}
