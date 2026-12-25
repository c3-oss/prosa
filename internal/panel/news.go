package panel

import (
	"cmp"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// news tells the viewer who sees more of them than before, until they put it away.
type news struct {
	Lines []newsLine
	More  int // lines that are not shown
	Until int64
	Back  string // the page it is on
	Here  bool   // that page says who sees the viewer
}

// newsLine is who got the same access from the same person on one day.
type newsLine struct {
	Text template.HTML
	By   string
	When string
}

const newsLines = 4

func newsFor(r *http.Request) *news {
	l, v := langOf(r), viewerFrom(r.Context())
	if len(v.News) == 0 {
		return nil
	}
	type access struct {
		level, by string
		self      bool
		day       time.Time
	}
	var order []access
	groups := map[access][]*prosav1.NewViewer{}
	for _, one := range v.News {
		a := access{one.Level, one.By, one.ByThemselves, localDay(one.At.AsTime())}
		if groups[a] == nil {
			order = append(order, a)
		}
		groups[a] = append(groups[a], one)
	}
	out := &news{Until: v.NewsUntil, Back: "/", Here: strings.HasPrefix(r.URL.Path, privacyPath)}
	if r.Method == http.MethodGet {
		out.Back = withQuery(r.URL.Path, r.URL.Query(), "done", "", "kept", "")
	}
	if len(order) > newsLines+1 {
		order, out.More = order[:newsLines], len(order)-newsLines
	}
	for _, a := range order {
		out.Lines = append(out.Lines, newsLineOf(l, groups[a]))
	}
	return out
}

func newsLineOf(l *i18n.Locale, group []*prosav1.NewViewer) newsLine {
	names, at, once := make([]string, len(group)), group[0].At.AsTime(), true
	for i, one := range group {
		names[i] = one.Name
		once = once && one.At.AsTime().Equal(at)
	}
	text := i18n.Msg("*{people}* can now see the *usage* of your sessions, but not what was said|*{people}* can now see the *usage* of your sessions, but not what was said")
	if group[0].Level == seeSessions {
		text = i18n.Msg("*{people}* can now read your *full sessions*|*{people}* can now read your *full sessions*")
	}
	line := newsLine{Text: l.RichN(len(group), text, "people", naming(l, names, 4)), By: l.T("Access given by {name}", "name", group[0].By)}
	if group[0].ByThemselves {
		line.By = l.T("This person gave the access to themselves")
	}
	line.When = cmp.Or(nearDay(l, localDay(at)), l.Format(localDay(at), l.Dates.DayYear))
	if once {
		line.When = l.Stamp(line.When, clock(l, at))
	}
	return line
}

// handleNewsSeen puts the notice away, as far as the page showed it.
func (p *Panel) handleNewsSeen(w http.ResponseWriter, r *http.Request) {
	until, _ := strconv.ParseInt(r.FormValue("until"), 10, 64)
	if _, err := p.clients.Organizations.PutAwayNewViewers(r.Context(), connect.NewRequest(&prosav1.OrganizationsServicePutAwayNewViewersRequest{Until: until})); err != nil {
		slog.Error("news not put away", "err", err)
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, cmp.Or(safeNextPath(r.FormValue("back")), "/"), http.StatusSeeOther)
}
