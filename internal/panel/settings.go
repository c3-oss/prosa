package panel

import (
	"html/template"
	"maps"
	"net/http"

	"github.com/c3-oss/prosa/internal/i18n"
)

// settingsPage answers an address of Settings.
type settingsPage func(*Panel, http.ResponseWriter, *http.Request)

// settingsEntry is a line of the list on the left, with its page at /settings/<ID>.
type settingsEntry struct {
	ID, Label, Icon string
	Shown           func(*Panel, *http.Request) bool // nil shows it to everybody
	Open            settingsPage
	Below           map[string]settingsPage // by the rest of the address, behind the same Shown
}

// settingsGroup is a part of the list. Name is for one that is no message, such
// as that of an organization.
type settingsGroup struct {
	Label   string
	Name    func(*Panel, *http.Request) string
	Entries []settingsEntry
}

// settingsGroups is all of Settings: the list, the routes and who may see them.
func settingsGroups() []settingsGroup {
	return []settingsGroup{
		{Label: i18n.Msg("You // the settings of one person"), Entries: []settingsEntry{
			{ID: "appearance", Label: i18n.Msg("Appearance"), Icon: "look", Open: (*Panel).handleAppearance},
			{ID: "privacy", Label: i18n.Msg("Privacy"), Icon: "eye", Shown: inSharedOne, Open: (*Panel).handlePrivacy, Below: map[string]settingsPage{
				"keep": action(drawPrivacy, (*Panel).keepEarlier),
			}},
			{ID: "app-tokens", Label: i18n.Msg("App tokens"), Icon: "key", Open: (*Panel).handleAppTokens, Below: map[string]settingsPage{
				"new":    (*Panel).handleNewAppToken,
				"revoke": (*Panel).handleRevokeAppToken,
			}},
			{ID: "account", Label: i18n.Msg("Account"), Icon: "person", Open: (*Panel).handleAccount, Below: map[string]settingsPage{
				"name": formPage("account", yourNameForm, setYourName),
			}},
		}},
		{Label: i18n.Msg("Organization"), Name: organizationTitle, Entries: []settingsEntry{
			{ID: "general", Label: i18n.Msg("General // settings of an organization"), Icon: "org", Shown: inOrganizationNow, Open: (*Panel).handleGeneral, Below: map[string]settingsPage{
				"rename": byManagers(formPage("general", renameForm, rename)),
				"new":    formPage("general", newOrganizationForm, newOrganization),
				"leave":  (*Panel).handleLeave,
				"delete": formPage("general", deleteOrganizationForm, deleteOrganization),
			}},
			{ID: "members", Label: i18n.Msg("Members"), Icon: "people", Shown: inOrganizationNow, Open: (*Panel).handleMembers, Below: map[string]settingsPage{
				"invite":          byManagers(formPage("members", inviteForm, invite)),
				"cancel":          action(drawMembers, (*Panel).cancelInvitation),
				"role":            byManagers(formPage("members", roleForm, changeRole)),
				"teams":           byManagers(formPage("members", teamsForm, changeTeams)),
				"remove":          action(drawMembers, (*Panel).removePerson),
				"former":          (*Panel).handleFormer,
				"delete-sessions": action(drawFormer, (*Panel).deleteSessions),
			}},
			{ID: "teams", Label: i18n.Msg("Teams"), Icon: "team", Shown: inSharedOne, Open: (*Panel).handleTeams, Below: map[string]settingsPage{
				"new":         byManagers(formPage("teams", newTeamForm, newTeam)),
				"{id}":        (*Panel).handleTeam,
				"{id}/rename": byManagers(formPage("teams", renameTeamForm, renameTeam)),
				"{id}/add":    byManagers(formPage("teams", addPeopleForm, addPeople)),
				"remove":      action(drawTeam, (*Panel).removeFromTeam),
				"delete":      action(drawTeams, (*Panel).deleteTeam),
			}},
			{ID: "access", Label: i18n.Msg("Access"), Icon: "lock", Shown: inSharedOne, Open: (*Panel).handleAccess},
			{ID: "activity", Label: i18n.Msg("Activity"), Icon: "clock", Shown: inSharedOne, Open: (*Panel).handleActivity},
		}},
		{Label: i18n.Msg("Server // the group of settings about the server"), Entries: []settingsEntry{
			{ID: "storage", Label: i18n.Msg("Storage // where the raw files are"), Icon: "disk", Shown: runsTheServer, Open: (*Panel).handleStorage, Below: map[string]settingsPage{
				"change":  (*Panel).handleStorageChange,
				"ready":   (*Panel).handleStorageReady,
				"test":    (*Panel).handleStorageTest,
				"move":    (*Panel).handleStorageMove,
				"accept":  (*Panel).handleStorageAccept,
				"loss":    (*Panel).handleStorageLoss,
				"clean":   (*Panel).handleStorageClean,
				"state":   (*Panel).handleStorageState,
				"job":     (*Panel).handleStorageJob,
				"live":    (*Panel).handleStorageLive,
				"alert":   (*Panel).handleStorageAlert,
				"checks":  (*Panel).handleStorageChecks,
				"routine": (*Panel).handleStorageRoutine,
			}},
		}},
	}
}

func (e settingsEntry) shownTo(p *Panel, r *http.Request) bool {
	return e.Shown == nil || e.Shown(p, r)
}

// settingsRoutes serves each entry and what is below it.
func (p *Panel) settingsRoutes() {
	p.mux.HandleFunc("/settings", p.requireSession(p.handleSettings))
	p.mux.HandleFunc("/settings/", p.requireSession(p.missing))
	for _, group := range settingsGroups() {
		for _, entry := range group.Entries {
			serve := func(path string, page settingsPage) {
				p.mux.HandleFunc(path, p.requireSession(p.csrfProtected(func(w http.ResponseWriter, r *http.Request) {
					if !entry.shownTo(p, r) {
						p.missing(w, r)
						return
					}
					page(p, w, r)
				})))
			}
			serve("/settings/"+entry.ID, entry.Open)
			for rest, page := range entry.Below {
				serve("/settings/"+entry.ID+"/"+rest, page)
			}
		}
	}
}

// handleSettings opens the first entry. On a phone the list stands alone there.
func (p *Panel) handleSettings(w http.ResponseWriter, r *http.Request) {
	for _, group := range settingsGroups() {
		for _, entry := range group.Entries {
			if entry.shownTo(p, r) {
				entry.Open(p, w, r)
				return
			}
		}
	}
	p.missing(w, r)
}

type settingsLink struct {
	Label, URL string
	Icon       template.HTML
	Current    bool
}

type settingsLinks struct {
	Name  string // only where there is more than one group
	Links []settingsLink
}

func (p *Panel) settingsList(r *http.Request, current string) (list []settingsLinks, title string) {
	l := langOf(r)
	for _, group := range settingsGroups() {
		one := settingsLinks{}
		for _, entry := range group.Entries {
			if !entry.shownTo(p, r) {
				continue
			}
			label := l.T(entry.Label)
			if entry.ID == current {
				title = label
			}
			one.Links = append(one.Links, settingsLink{label, "/settings/" + entry.ID, icon(entry.Icon), entry.ID == current})
		}
		if len(one.Links) == 0 {
			continue
		}
		if one.Name = l.T(group.Label); group.Name != nil {
			one.Name = group.Name(p, r)
		}
		list = append(list, one)
	}
	if len(list) == 1 {
		list[0].Name = ""
	}
	return list, title
}

// drawSettings draws settings_<view>.html beside the list, where entry is marked.
// The page is named after the entry unless own has a Title.
func (p *Panel) drawSettings(w http.ResponseWriter, r *http.Request, entry, view string, own map[string]any) {
	list, title := p.settingsList(r, entry)
	page := map[string]any{
		"Title": title, "Nav": "settings", "CSRF": p.csrfFromRequest(r),
		"List": list, "Index": r.URL.Path == "/settings",
	}
	maps.Copy(page, own)
	p.render(w, r, "settings_"+view, page)
}
