package panel

import (
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// branchMap draws a session and its subagents on one time axis: the parent
// is the trunk, each subagent a branch that starts when it was spawned.
type branchMap struct {
	Title    string
	Trunk    branch
	Branches []branch
	Span     string
}

type branch struct {
	ID, Title, Full string
	URL             string
	Left, Width     float64 // percent of the axis
	Start, Duration string
	Agent           string
	Current         bool
}

func buildBranchMap(l *i18n.Locale, parent *prosav1.Session, children []*prosav1.Session, current string, link func(string) string) branchMap {
	if len(children) == 0 {
		return branchMap{}
	}
	kids := slices.Clone(children)
	slices.SortStableFunc(kids, func(a, b *prosav1.Session) int { return sessionStartedAt(a).Compare(sessionStartedAt(b)) })
	from, to := sessionSpan(kids[0])
	for _, s := range kids {
		a, b := sessionSpan(s)
		if a.Before(from) {
			from = a
		}
		if b.After(to) {
			to = b
		}
	}
	if parent != nil {
		a, b := sessionSpan(parent)
		if a.Before(from) {
			from = a
		}
		if b.After(to) {
			to = b
		}
	}
	span := max(to.Sub(from), time.Second)
	make := func(s *prosav1.Session) branch {
		a, b := sessionSpan(s)
		title, _ := promptTitle(l, s.FirstPrompt)
		pct := func(d time.Duration) float64 { return math.Round(float64(d)/float64(span)*1e4) / 100 }
		width := max(pct(b.Sub(a)), 1.2)
		return branch{
			ID: s.Id, Title: title, Full: s.FirstPrompt, URL: link(s.Id), Agent: displayAgent(s.Agent),
			Left: min(pct(a.Sub(from)), 100-width), Width: width,
			Start: clock(l, a), Duration: l.Duration(b.Sub(a)), Current: s.Id == current,
		}
	}
	out := branchMap{Span: l.Duration(span)}
	if parent != nil {
		out.Trunk = make(parent)
	}
	for _, s := range kids {
		out.Branches = append(out.Branches, make(s))
	}
	trimShared(out.Branches)
	return out
}

// trimShared cuts the opening words that at least half of the branches have in
// common, so each title starts where it differs.
func trimShared(branches []branch) {
	if len(branches) < 2 {
		return
	}
	words := make([][]string, len(branches))
	count := map[string]int{}
	for i, b := range branches {
		words[i] = strings.Fields(b.Title)
		for n := range words[i] {
			count[strings.Join(words[i][:n+1], " ")]++
		}
	}
	for i := range branches {
		shared := 0
		for n := range words[i] {
			if c := count[strings.Join(words[i][:n+1], " ")]; c < 2 || 2*c < len(branches) {
				break
			}
			shared = n + 1
		}
		if shared >= 4 && len(words[i])-shared >= 2 {
			branches[i].Title = "…" + strings.Join(words[i][shared:], " ")
		}
	}
}

func sessionSpan(s *prosav1.Session) (from, to time.Time) {
	from = sessionStartedAt(s)
	to = from
	if s.LastActivityAt != nil && s.LastActivityAt.AsTime().After(from) {
		to = s.LastActivityAt.AsTime()
	}
	return from, to
}

// locate adds where the session belongs on the map.
func (p *Panel) locate(r *http.Request, sp *sidePanelData) {
	s := sp.Session
	sp.CSRF, sp.Back = p.csrfFromRequest(r), sp.RelatedURL(s.GetId())
	here := placeOf(firstNonEmpty(s.GetProjectRemote(), s.GetProjectMarker(), s.GetProjectPath()))
	fam := p.familiesFor(r, []string{here.Region})
	l := langOf(r)
	sp.PlaceName, sp.RegionName = here.label(l), regionName(l, here.Region)
	sp.Place, sp.Land, sp.RegionLand = here, fam.land(here), fam.region(here.Region)
	last := lastValueOrDefault(sp.listQuery["last"], "")
	if last == "" {
		last, _ = p.resolvePageWindow(r, windowPageSessions)
	}
	sp.PlaceURL = withQuery(placeURL(here.Slug), placeQuery(sp.listQuery), "last", last)
	if folder := shortenHomePath(s.GetProjectPath()); folder != here.Name {
		sp.Folder, sp.FolderInHead = folder, folder == here.Region+"/"+here.Name
	}
}
