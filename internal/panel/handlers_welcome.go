package panel

import (
	"cmp"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	joinPath     = "/join"
	welcomePath  = "/welcome"
	invitePath   = "/welcome/people"
	computerPath = "/welcome/computer"

	// computerLaterKey is the preference of someone who put off connecting one.
	computerLaterKey = "computer.later"
)

// knownAgents are named on the front door.
var knownAgents = []string{"claude-code", "codex", "gemini", "cursor", "opencode", "grok-build", "antigravity", "hermes"}

func joinURL(i *prosav1.Invitation, next string) string {
	return withQuery(joinPath+"/"+i.Secret, nil, "next", next)
}

// handleJoin goes to the first invitation that waits.
func (p *Panel) handleJoin(w http.ResponseWriter, r *http.Request) {
	to := "/"
	if v := viewerFrom(r.Context()); len(v.Invitations) > 0 {
		to = joinURL(v.Invitations[0], safeNextPath(r.FormValue("next")))
	}
	http.Redirect(w, r, to, http.StatusFound)
}

// handleInvitation opens the link of an invitation. Whoever has it learns what it is
// for, and only the person with its address can answer.
func (p *Panel) handleInvitation(w http.ResponseWriter, r *http.Request) {
	if _, in := p.cookie.FromRequest(r); in {
		p.requireSession(p.answerableInvitation)(w, r)
		return
	}
	r = withLanguage(r, p.browserLanguage(r))
	if one, err := p.lookAtSecret(r, r.PathValue("secret")); one == nil && err == nil {
		p.deadLink(w, r)
		return
	}
	toLogin(w, r)
}

func (p *Panel) deadLink(w http.ResponseWriter, r *http.Request) {
	p.drawDoor(w, r, http.StatusNotFound, "dead_link", langOf(r).T("Invitation"), nil)
}

func (p *Panel) answerableInvitation(w http.ResponseWriter, r *http.Request) {
	secret := r.PathValue("secret")
	if i := slices.IndexFunc(viewerFrom(r.Context()).Invitations, func(i *prosav1.Invitation) bool { return i.Secret == secret }); i >= 0 {
		p.drawInvitation(w, r, viewerFrom(r.Context()).Invitations[i], "")
		return
	}
	one, err := p.lookAtSecret(r, secret)
	switch {
	case err != nil:
		slog.Error("invitation failed", "err", err)
		p.unavailable(w, r, err)
	case one == nil:
		p.deadLink(w, r)
	default:
		p.drawDoor(w, r, http.StatusForbidden, "other_address", langOf(r).T("Invitation"), map[string]any{"Invitation": one, "Again": r.URL.Path})
	}
}

// drawInvitation shows what someone would join and who would see their sessions.
func (p *Panel) drawInvitation(w http.ResponseWriter, r *http.Request, i *prosav1.Invitation, refused string) {
	l, v := langOf(r), viewerFrom(r.Context())
	next := safeNextPath(r.FormValue("next"))
	var others []choice
	for _, other := range v.Invitations {
		if other.Id != i.Id {
			others = append(others, choice{Label: invitedTo(l, other), URL: joinURL(other, next)})
		}
	}
	status := http.StatusOK
	if refused != "" {
		status = http.StatusUnprocessableEntity
	}
	p.drawDoor(w, r, status, "join", l.T("Invitation"), map[string]any{
		"ID": i.Id, "Terms": i.Terms, "Next": next, "Refused": refused, "Others": others,
		"Name": invitedTo(l, i), "By": i.InvitedBy, "Role": asRole(l, i.Role), "Teams": l.List(i.TeamNames),
		"Readers": naming(l, i.Readers, 8), "Counters": naming(l, i.Counters, 8),
		"Homeless": v.Organization.Id == "", "Own": withQuery(welcomePath, nil, "own", "1", "next", next),
	})
}

// handleAnswer joins an organization, or declines to.
func (p *Panel) handleAnswer(w http.ResponseWriter, r *http.Request) {
	v, id := viewerFrom(r.Context()), r.FormValue("id")
	accept, next := r.FormValue("answer") == "yes", safeNextPath(r.FormValue("next"))
	resp, err := p.clients.Organizations.AnswerInvitation(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceAnswerInvitationRequest{
		Id: id, Accept: accept, Terms: r.FormValue("terms"),
	}))
	if text, refused := refusal(langOf(r), err); refused {
		if i := slices.IndexFunc(v.Invitations, func(i *prosav1.Invitation) bool { return i.Id == id }); i >= 0 {
			p.drawInvitation(w, r, v.Invitations[i], text)
			return
		}
		p.deadLink(w, r)
		return
	}
	if err != nil {
		slog.Error("invitation answer failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	switch {
	case accept:
		p.enterOrganization(w, r, resp.Msg.OrganizationId, cmp.Or(next, "/"))
	case v.Organization.Id == "":
		http.Redirect(w, r, withQuery(welcomePath, nil, "next", next), http.StatusSeeOther)
	default:
		http.Redirect(w, r, cmp.Or(next, "/"), http.StatusSeeOther)
	}
}

// firstSteps are the stages of someone who starts an organization.
func firstSteps(l *i18n.Locale, at int) []stage {
	return newStages(at, l.T("Organization"), l.T("People"), l.T("Computer"))
}

// startsOut says that the viewer has just made the organization they are in, or
// works in it alone.
func (v *viewer) startsOut() bool {
	return v.Person.Role == roleOwner && v.Organization.People < 2
}

// startOrganization makes one with the name in the form.
func (p *Panel) startOrganization(r *http.Request) (string, error) {
	resp, err := p.clients.Organizations.Create(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceCreateRequest{Name: r.PostFormValue("name"), Open: p.cfg.SignUpOpen}))
	if err != nil {
		return "", err
	}
	return resp.Msg.Id, nil
}

// handleWelcome is for someone in no organization. An invitation comes first, and
// ?own asks for the name of one of their own.
func (p *Panel) handleWelcome(w http.ResponseWriter, r *http.Request) {
	l, v := langOf(r), viewerFrom(r.Context())
	next := safeNextPath(r.FormValue("next"))
	switch {
	case v.Organization.Id != "" || v.Person.Id == "":
		http.Redirect(w, r, cmp.Or(next, "/"), http.StatusFound)
		return
	case r.Method != http.MethodPost && len(v.Invitations) > 0 && !r.URL.Query().Has("own"):
		http.Redirect(w, r, joinURL(v.Invitations[0], next), http.StatusFound)
		return
	}
	name, status := formField{Name: "name", Label: l.T("Name"), Value: r.PostFormValue("name"), First: true}, http.StatusOK
	if r.Method == http.MethodPost {
		id, err := p.startOrganization(r)
		text, refused := refusal(l, err)
		switch {
		case refused:
			name.Problem, status = text, http.StatusUnprocessableEntity
		case err != nil:
			slog.Error("organization create failed", "err", err)
			p.unavailable(w, r, err)
			return
		default:
			if !strings.HasPrefix(next, "/cli/") { // a terminal waits for an answer
				next = invitePath
			}
			p.enterOrganization(w, r, id, next)
			return
		}
	}
	back := ""
	if len(v.Invitations) > 0 {
		back = joinURL(v.Invitations[0], next)
	}
	p.drawDoor(w, r, status, "welcome", l.T("Welcome"), map[string]any{"Stages": firstSteps(l, 0), "Name": name, "Next": next, "Back": back})
}

// handleWelcomePeople invites the first people, and then has a link for each.
func (p *Panel) handleWelcomePeople(w http.ResponseWriter, r *http.Request) {
	l, v := langOf(r), viewerFrom(r.Context())
	if !v.manages() {
		http.Redirect(w, r, computerPath, http.StatusFound)
		return
	}
	emails, status := emailsField(l, r.PostFormValue("emails")), http.StatusOK
	var links []inviteLink
	if r.Method == http.MethodPost {
		resp, err := p.clients.Organizations.Invite(r.Context(), connect.NewRequest(&prosav1.OrganizationsServiceInviteRequest{Emails: addresses(emails.Value), Role: roleMember}))
		text, refused := refusal(l, err)
		switch {
		case refused:
			emails.Problem, status = text, http.StatusUnprocessableEntity
		case err != nil:
			slog.Error("invite failed", "err", err)
			p.unavailable(w, r, err)
			return
		default:
			links = p.inviteLinks(l, resp.Msg.Addresses)
		}
	}
	p.drawDoor(w, r, status, "people", l.T("Invite people"), map[string]any{"Stages": firstSteps(l, 1), "Emails": emails, "Links": links, "Next": computerPath})
}

// handleWelcomeComputer says how to connect the first computer, and notices when it
// is there. The page asks for itself again until then.
func (p *Panel) handleWelcomeComputer(w http.ResponseWriter, r *http.Request) {
	l, v := langOf(r), viewerFrom(r.Context())
	if r.Method == http.MethodPost {
		if err := p.setPreferenceValue(r.Context(), v.Email, computerLaterKey, "yes"); err != nil {
			slog.Error("preferences.set failed", "email", v.Email, "key", computerLaterKey, "err", err)
			p.unavailable(w, r, err)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	devices, err := p.listDevices(r.Context())
	if err != nil {
		slog.Error("devices.list failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	connected := ""
	if len(devices) > 0 {
		last := slices.MaxFunc(devices, func(a, b *prosav1.Device) int {
			return a.FingerprintedAt.AsTime().Compare(b.FingerprintedAt.AsTime())
		})
		connected = newDeviceNames(devices)[last.Id]
	}
	page := map[string]any{"Install": "brew install c3-oss/prosa/prosa", "Connect": p.connecting(l, v), "Connected": connected}
	if v.startsOut() {
		page["Stages"] = firstSteps(l, 2)
	}
	p.drawDoor(w, r, http.StatusOK, "computer", l.T("Connect your computer"), page)
}

// inviteLink is an address that was invited, with the link to hand over. Without
// one the person is here already. An invitation from before stays as it was, so
// Before says what it is for.
type inviteLink struct{ Email, URL, Before string }

func (p *Panel) inviteLinks(l *i18n.Locale, in []*prosav1.InvitedAddress) []inviteLink {
	out := make([]inviteLink, 0, len(in))
	for _, one := range in {
		link := inviteLink{Email: one.Email}
		if one.Invitation != nil {
			link.URL = p.invitationURL(one.Invitation)
		}
		if one.State == "waiting" {
			link.Before = l.T("Already invited on {day} as {role}", "day", day(l, one.Invitation.CreatedAt), "role", asRole(l, one.Invitation.Role))
		}
		out = append(out, link)
	}
	return out
}

func (p *Panel) invitationURL(i *prosav1.Invitation) string {
	return strings.TrimSuffix(p.cfg.PublicBaseURL, "/") + joinPath + "/" + i.Secret
}

func emailsField(l *i18n.Locale, typed string) formField {
	return formField{
		Name: "emails", Label: l.T("Email addresses"), Hint: l.T("The addresses of their GitHub accounts, separated by commas."),
		Kind: "long", Value: typed, Placeholder: l.T("ana@example.com, leo@example.com"), First: true,
	}
}
