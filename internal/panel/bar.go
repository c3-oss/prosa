package panel

import (
	"cmp"
	"net/http"

	"github.com/c3-oss/prosa/internal/i18n"
)

// person is who uses the panel.
type person struct{ Name, Email string }

// Called is the name, or the address of somebody without one.
func (p person) Called() string { return cmp.Or(p.Name, p.Email) }

func (p *Panel) whoIs(r *http.Request) person {
	s, _ := p.cookie.FromRequest(r)
	return person{Email: s.Email}
}

// barItem is a page in the bar at the top. A phone has room for four and More: what
// comes Later is under More there, and in a long bar too, and what is for a Desk only
// there.
type barItem struct {
	ID, Label, URL string
	Later, Desk    bool
}

func (p *Panel) barItems(*http.Request) []barItem {
	return []barItem{
		{ID: "home", Label: i18n.Msg("Home"), URL: "/"},
		{ID: "sessions", Label: i18n.Msg("Sessions"), URL: "/sessions"},
		{ID: "projects", Label: i18n.Msg("Projects"), URL: "/projects", Desk: true},
		{ID: "boards", Label: i18n.Msg("Boards"), URL: "/boards"},
		{ID: "agents", Label: i18n.Msg("Agents"), URL: "/agents"},
		{ID: "insights", Label: i18n.Msg("Insights"), URL: "/insights", Later: true},
		{ID: "profiles", Label: i18n.Msg("Profiles"), URL: "/profiles", Later: true},
		{ID: "devices", Label: i18n.Msg("Devices"), URL: "/devices", Later: true},
	}
}

// barNote is a short link before the search, for what waits for whoever is logged in.
// Word is a message for one and for more, and stands after the number: "4 need you".
type barNote struct {
	Count     int
	Word, URL string
}

// barNote has no Count when nothing waits, and then nothing shows.
func (p *Panel) barNote(r *http.Request) barNote {
	return barNote{Count: p.needsYou(r.Context()), Word: i18n.Msg("needs you|need you // after a number: 3 need you"), URL: "/inbox"}
}
