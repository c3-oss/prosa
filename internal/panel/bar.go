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

// barItem is a page in the bar at the top. On a phone, those that come Later are
// under More.
type barItem struct {
	ID, Label, URL string
	Later          bool
}

func (p *Panel) barItems(*http.Request) []barItem {
	return []barItem{
		{ID: "home", Label: i18n.Msg("Home"), URL: "/"},
		{ID: "sessions", Label: i18n.Msg("Sessions"), URL: "/sessions"},
		{ID: "projects", Label: i18n.Msg("Projects"), URL: "/projects"},
		{ID: "agents", Label: i18n.Msg("Agents"), URL: "/agents"},
		{ID: "insights", Label: i18n.Msg("Insights"), URL: "/insights", Later: true},
		{ID: "profiles", Label: i18n.Msg("Profiles"), URL: "/profiles", Later: true},
		{ID: "devices", Label: i18n.Msg("Devices"), URL: "/devices", Later: true},
	}
}
