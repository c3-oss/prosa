package panel

import (
	"log/slog"
	"maps"
	"net/http"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// drawDoor draws door_<view>.html: a page that stands alone, for signing in and for
// the first steps.
func (p *Panel) drawDoor(w http.ResponseWriter, r *http.Request, status int, view, title string, own map[string]any) {
	seen := p.currentLook(r)
	page := map[string]any{
		"Title": title, "Theme": seen.Theme, "Shape": seen.Shape, "Me": p.whoIs(r), "CSRF": p.csrfFromRequest(r),
	}
	maps.Copy(page, own)
	w.Header().Add("Vary", "Accept-Language, Cookie")
	w.Header().Set("Cache-Control", "no-store")
	if status != http.StatusOK {
		p.status(w, r, status)
	}
	p.render(w, r, "door_"+view, page)
}

// invitationLink is what somebody with the link of an invitation may know.
type invitationLink struct{ Name, By, Email string }

// lookAt says what the invitation behind an address of the panel is for. It is nil
// for any other address, and for a link that leads nowhere.
func (p *Panel) lookAt(r *http.Request, address string) *invitationLink {
	secret, ok := strings.CutPrefix(address, joinPath+"/")
	if !ok {
		return nil
	}
	secret, _, _ = strings.Cut(secret, "?")
	one, err := p.lookAtSecret(r, secret)
	if err != nil {
		slog.Warn("invitation not looked at", "err", err)
	}
	return one
}

func (p *Panel) lookAtSecret(r *http.Request, secret string) (*invitationLink, error) {
	resp, err := p.clients.Organizations.LookAtInvitation(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceLookAtInvitationRequest{Secret: secret}))
	if err != nil || resp.Msg.Email == "" {
		return nil, err
	}
	name := invitedTo(langOf(r), &prosav1.Invitation{OrganizationName: resp.Msg.OrganizationName, InvitedBy: resp.Msg.InvitedBy})
	return &invitationLink{Name: name, By: resp.Msg.InvitedBy, Email: resp.Msg.Email}, nil
}
