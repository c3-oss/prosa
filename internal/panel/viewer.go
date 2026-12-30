package panel

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/rpc"
)

const (
	roleOwner  = "owner"
	roleAdmin  = "admin"
	roleMember = "member"

	seeFigures  = "figures"
	seeSessions = "sessions"
)

// viewer is the person behind a request, the organization they are in and whose
// sessions the page is about. It goes with the context of the request, so that
// every call to the server is made for them.
type viewer struct {
	Email        string
	Person       *prosav1.Person
	Founder      bool
	OnlyPerson   bool // nobody else has ever signed in on this server
	Organization *prosav1.Organization
	All          []*prosav1.Organization
	People       []*prosav1.Person // those they see something of
	Teams        []*prosav1.Team
	Invitations  []*prosav1.Invitation
	News         []*prosav1.NewViewer // who sees more of them than before
	NewsUntil    int64
	Connected    bool // they have had a device

	Who string // the choice of the page, "" for themselves
	key string // names what the panel remembers for them
}

type viewerKey struct{}

// viewerFrom returns who a request is for. Without one it is nobody, to whom the
// server answers nothing.
func viewerFrom(ctx context.Context) *viewer {
	if v, ok := ctx.Value(viewerKey{}).(*viewer); ok {
		return v
	}
	return &viewer{Person: &prosav1.Person{}, Organization: &prosav1.Organization{}}
}

// whoEveryone is the choice of all that someone sees.
const whoEveryone = "everyone"

// nobody is an ID that no person has. An empty list would mean everyone.
const nobody = "-"

// alone says that there is no one else, so that nothing of organizations shows.
func (v *viewer) alone() bool { return !v.Organization.Shared }

func (v *viewer) manages() bool { return v.Person.Role == roleOwner || v.Person.Role == roleAdmin }

func (v *viewer) person(id string) *prosav1.Person {
	if id == v.Person.Id {
		return v.Person
	}
	i := slices.IndexFunc(v.People, func(p *prosav1.Person) bool { return p.Id == id })
	if i < 0 {
		return nil
	}
	return v.People[i]
}

// about returns the people that a choice stands for, or false when it is not one
// this viewer has.
func (v *viewer) about(who string) ([]string, bool) {
	switch {
	case who == "" || who == v.Person.Id:
		return []string{v.Person.Id}, true
	case who == whoEveryone:
		return nil, true
	case v.person(who) != nil:
		return []string{who}, true
	}
	for _, t := range v.Teams {
		if t.Id == who {
			return t.PersonIds, len(t.PersonIds) > 0
		}
	}
	return nil, false
}

// enter puts the viewer in the context, looking at the sessions of who.
func (v *viewer) enter(ctx context.Context, who string) context.Context {
	one := *v
	people, known := v.about(who)
	switch {
	case v.Person.Id == "": // a server without organizations
		people = nil
	case !known:
		people = []string{nobody}
	case who == v.Person.Id:
		who = ""
	}
	one.Who = who
	one.key = strings.Join([]string{v.key, who, strings.Join(people, ",")}, " ")
	ctx = rpc.WithViewer(ctx, rpc.Viewer{Email: v.Email, Organization: v.Organization.Id, People: people})
	return context.WithValue(ctx, viewerKey{}, &one)
}

// lastViewer stands in for a server that fails, for as long as the sessions in
// memory do. That is only for someone alone in their organization, whom nobody
// can have removed since.
type lastViewer struct {
	v  *viewer
	at time.Time
}

// identify asks the server who an address is, and where. A server without
// organizations knows one person, in PROSA_OWNER_EMAILS.
func (p *Panel) identify(ctx context.Context, email, organization string) (*viewer, error) {
	key := email + " " + organization
	ctx, cancel := context.WithTimeout(rpc.WithViewer(ctx, rpc.Viewer{Email: email, Organization: organization}), identifyLimit)
	defer cancel()
	resp, err := p.clients.Organizations.Me(ctx, connect.NewRequest(&prosav1.OrganizationsServiceMeRequest{}))
	if connect.CodeOf(err) == connect.CodeUnauthenticated && p.cfg.IsOwnerEmail(email) {
		if _, err := p.signIn(ctx, []string{email}, ""); err != nil {
			return nil, err
		}
		resp, err = p.clients.Organizations.Me(ctx, connect.NewRequest(&prosav1.OrganizationsServiceMeRequest{}))
	}
	if connect.CodeOf(err) == connect.CodeUnimplemented {
		return &viewer{Email: email, Founder: true, OnlyPerson: true, Person: &prosav1.Person{Email: email}, Organization: &prosav1.Organization{}, key: email}, nil
	}
	if err != nil {
		p.viewerMu.Lock()
		defer p.viewerMu.Unlock()
		last := p.viewers[key]
		switch connect.CodeOf(err) {
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeInternal:
			if last.v != nil && last.v.alone() && time.Since(last.at) < indexServeStale {
				return last.v, nil
			}
		}
		delete(p.viewers, key)
		return nil, err
	}
	me := resp.Msg
	v := &viewer{
		Email: email, Person: me.Person, Founder: me.Founder, OnlyPerson: me.OnlyPerson, Organization: me.Organization, All: me.Organizations,
		People: me.People, Teams: me.Teams, Invitations: me.Invitations, News: me.NewViewers, NewsUntil: me.NewViewersUntil, Connected: me.Connected,
	}
	if v.Organization == nil {
		v.Organization = &prosav1.Organization{}
	}
	// What is remembered has names in it too.
	h := sha256.New()
	for _, one := range me.People {
		fmt.Fprintf(h, "%q %q %q\n", one.Id, one.Name, one.Level)
	}
	v.key = fmt.Sprintf("%s %s %s %x", me.Person.Id, v.Organization.Id, me.Stamp, h.Sum(nil)[:8])

	p.viewerMu.Lock()
	defer p.viewerMu.Unlock()
	if p.viewers == nil || len(p.viewers) > viewersKept {
		p.viewers = map[string]lastViewer{}
	}
	p.viewers[key] = lastViewer{v: v, at: time.Now()}
	return v, nil
}

const (
	viewersKept   = 1000
	identifyLimit = 10 * time.Second
)

var errNoAccess = errors.New("no access")

// signIn finds the person behind verified addresses, and returns the address to
// use from now on.
func (p *Panel) signIn(ctx context.Context, emails []string, name string) (string, error) {
	req := &prosav1.OrganizationsServiceSignInRequest{Emails: emails, Name: name, Open: p.cfg.SignUpOpen}
	for _, e := range emails {
		if p.cfg.IsOwnerEmail(e) {
			req.OwnerEmails = append(req.OwnerEmails, e)
		}
	}
	resp, err := p.clients.Organizations.SignIn(ctx, connect.NewRequest(req))
	if connect.CodeOf(err) == connect.CodeUnimplemented && len(req.OwnerEmails) > 0 {
		return req.OwnerEmails[0], nil
	}
	if err != nil {
		return "", err
	}
	if resp.Msg.Email == "" {
		return "", errNoAccess
	}
	return resp.Msg.Email, nil
}

// memory is what the panel remembers for one viewer and one choice of people.
// Nothing in it is shared with anyone else.
type memory struct {
	index   *sessionIndex
	reports *reportCache // nil means every report is fetched
	used    time.Time
}

const (
	memoriesKept = 64
	memoryIdle   = 2 * time.Hour
)

// memory returns what is remembered for the viewer of a request. When what they
// may see changes, their key does too, and they start with nothing.
func (p *Panel) memory(ctx context.Context) *memory {
	key := viewerFrom(ctx).key
	p.memoryMu.Lock()
	defer p.memoryMu.Unlock()
	m := p.memories[key]
	if m == nil {
		m = &memory{index: newSessionIndex(p.clients.Sessions)}
		m.index.names = viewerFrom(ctx).names()
		if p.remembers {
			m.reports = &reportCache{}
		}
		if p.memories == nil {
			p.memories = map[string]*memory{}
		}
		p.memories[key] = m
	}
	m.used = time.Now()
	for k, other := range p.memories {
		if m.used.Sub(other.used) > memoryIdle {
			delete(p.memories, k)
		}
	}
	for len(p.memories) > memoriesKept {
		oldest := key
		for k, other := range p.memories {
			if other.used.Before(p.memories[oldest].used) {
				oldest = k
			}
		}
		delete(p.memories, oldest)
	}
	return m
}

// warm loads what the first pages of the founder need, recent sessions first.
// Before their first sign-in there is nobody to load it for.
func (p *Panel) warm(ctx context.Context) {
	if len(p.cfg.OwnerEmails) == 0 {
		return
	}
	var v *viewer
	for {
		var err error
		// All the addresses there are one person.
		if v, err = p.identify(ctx, p.cfg.OwnerEmails[0], ""); err == nil {
			break
		}
		if connect.CodeOf(err) == connect.CodeUnauthenticated {
			return
		}
		slog.Warn("session index warm-up failed", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(indexWarmRetry):
		}
	}
	ctx = v.enter(ctx, "")
	if err := p.memory(ctx).index.warm(ctx, nowFn().UTC().AddDate(0, 0, -65)); err != nil {
		return
	}
	for _, last := range []string{defaultWindowValue, "7d", "365d", "all"} {
		p.warmInsights(ctx, filterChoice{}, last)
	}
}

// requireSession is for pages about the viewer's own sessions, whatever their
// address says.
func (p *Panel) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return p.requirePerson(next, func(*http.Request) string { return "" })
}

// requireSessionAbout lets the address say whose sessions a page is about.
func (p *Panel) requireSessionAbout(next http.HandlerFunc) http.HandlerFunc {
	return p.requirePerson(next, func(r *http.Request) string { return r.URL.Query().Get("who") })
}

// requirePerson is the auth gate. Anonymous browsers get a 302 to /login.
func (p *Panel) requirePerson(next http.HandlerFunc, who func(*http.Request) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		s, ok := p.cookie.FromRequest(r)
		if !ok {
			toLogin(w, r)
			return
		}
		r = withLanguage(r, p.browserLanguage(r)) // until the preferences are theirs
		v, err := p.identify(r.Context(), s.Email, s.Organization)
		switch {
		case connect.CodeOf(err) == connect.CodeUnauthenticated:
			p.lockOut(w, r, s.Email)
			return
		case err != nil:
			slog.Error("viewer not identified", "err", err)
			p.unavailable(w, r, err)
			return
		// Removing an address from PROSA_OWNER_EMAILS is the documented way to
		// lock the owner of the installation out, so it is looked at each time.
		case v.Founder && !p.cfg.IsOwnerEmail(s.Email):
			slog.Warn("panel session rejected: email no longer whitelisted", "email", s.Email)
			p.lockOut(w, r, s.Email)
			return
		}
		// Every form belongs to one organization, so the cookie that signs it
		// names it, and a new one is made for another.
		if s.CSRF == "" || s.Organization != v.Organization.Id {
			if err := p.cookie.Issue(w, s.Email, v.Organization.Id); err != nil {
				slog.Error("session refresh failed", "err", err)
				http.Error(w, "internal panel error", http.StatusInternalServerError)
				return
			}
			next := r.URL.RequestURI()
			if s.Organization != "" { // they are no longer in that one
				next = "/"
			}
			http.Redirect(w, r, next, http.StatusFound)
			return
		}
		r = r.WithContext(v.enter(r.Context(), who(r)))
		if v.Organization.Id == "" && v.Person.Id != "" {
			if !p.maySettle(v) {
				p.lockOut(w, r, s.Email)
				return
			}
			if !homeless(r.URL.Path) {
				next := ""
				if r.Method == http.MethodGet && r.URL.Path != "/" {
					next = r.URL.RequestURI()
				}
				http.Redirect(w, r, withQuery(welcomePath, nil, "next", next), http.StatusFound)
				return
			}
		}
		if r = withLanguage(r, p.language(r)); staleLanguage(w, r) {
			return
		}
		next(w, r)
	}
}

// maySettle says whether someone in no organization can get into one.
func (p *Panel) maySettle(v *viewer) bool {
	return p.cfg.SignUpOpen || v.Founder || len(v.Invitations) > 0
}

// homeless are the pages for someone in no organization yet.
func homeless(path string) bool {
	switch path {
	case welcomePath, "/settings/theme", "/settings/shape", "/settings/language":
		return true
	}
	return path == joinPath || strings.HasPrefix(path, joinPath+"/")
}

func toLogin(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/login?next="+queryEscape(r.URL.RequestURI()), http.StatusFound)
}

// lockOut ends the session of someone without access, and tells them only that.
func (p *Panel) lockOut(w http.ResponseWriter, r *http.Request, email string) {
	p.cookie.Clear(w)
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	p.noAccess(w, r, email)
}

// noAccess says that an address is not let in. Someone who came by the link of an
// invitation learns which address it is for.
func (p *Panel) noAccess(w http.ResponseWriter, r *http.Request, email string) {
	r = withLanguage(r, p.browserLanguage(r))
	next := nextOf(r)
	p.drawDoor(w, r, http.StatusForbidden, "no_access", langOf(r).T("No access"), map[string]any{
		"Me": person{}, "Email": email, "Invitation": p.lookAt(r, next), "Again": withQuery("/login", nil, "next", next),
	})
}

// organizationName is what to call an organization that nobody named.
func organizationName(l *i18n.Locale, o *prosav1.Organization) string {
	return cmp.Or(o.GetName(), l.T("Your organization"))
}

// nameOf is what the viewer calls an organization of theirs. Of two with one name
// it also says whose they are, and numbers those that still look the same.
func (v *viewer) nameOf(l *i18n.Locale, o *prosav1.Organization) string {
	labels, count := make([]string, len(v.All)), map[string]int{}
	for i, one := range v.All {
		labels[i] = organizationName(l, one)
		count[strings.ToLower(labels[i])]++
	}
	taken := map[string]int{}
	for i, one := range v.All {
		if name := labels[i]; one.GetOwner() != "" && (count[strings.ToLower(name)] > 1 || strings.Contains(name, "@")) {
			labels[i] = name + " (" + one.GetOwner() + ")"
		}
		taken[strings.ToLower(labels[i])]++
	}
	for i, one := range v.All {
		name := labels[i]
		for n := 1; taken[strings.ToLower(labels[i])] > 1; n++ {
			if next := fmt.Sprintf("%s (%d)", name, n); taken[strings.ToLower(next)] == 0 {
				labels[i] = next
				taken[strings.ToLower(next)]++
			}
		}
		if one.GetId() == o.GetId() {
			return labels[i]
		}
	}
	return organizationName(l, o)
}
