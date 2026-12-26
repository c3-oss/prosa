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

// frame is what the top of every page says about the viewer.
type frame struct {
	Places      []orgLink // empty on a server without organizations
	Current     orgLink
	Invitations []orgLink
	Become      bool // the development login can make them someone else
	News        *news
	Founder     bool // runs the server
}

// orgLink is an organization in the menu of them. URL answers an invitation.
type orgLink struct{ ID, Name, Note, URL string }

func (p *Panel) frameFor(r *http.Request) frame {
	l, v := langOf(r), viewerFrom(r.Context())
	f := frame{News: newsFor(r), Founder: v.Founder, Become: p.cfg.DevLoginEmail != "" && v.Person.Id != ""}
	for _, o := range v.All {
		one := orgLink{ID: o.Id, Name: v.nameOf(l, o), Note: roleTitle(l, o.Role)}
		if o.Id == v.Organization.Id {
			f.Current = one
		}
		f.Places = append(f.Places, one)
	}
	for _, i := range v.Invitations {
		f.Invitations = append(f.Invitations, orgLink{Name: invitedTo(l, i), Note: l.T("{name} invited you", "name", i.InvitedBy), URL: joinURL(i, "")})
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
