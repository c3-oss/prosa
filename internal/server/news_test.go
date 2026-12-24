package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// news is what the notice of somebody says, one line for each new viewer.
func (w *world) news(name string) (lines []string, until string) {
	w.t.Helper()
	var me struct {
		NewViewers []struct {
			Name, Level, By string
			ByThemselves    bool
			At              time.Time
		}
		NewViewersUntil string
	}
	require.NoError(w.t, json.Unmarshal([]byte(w.can(panel(name, "acme"), organizations+"Me", `{}`)), &me))
	lines = []string{}
	for _, v := range me.NewViewers {
		require.WithinDuration(w.t, time.Now(), v.At, time.Minute)
		by := v.By
		if v.ByThemselves {
			by = "themselves"
		}
		lines = append(lines, v.Name+" "+v.Level+" by "+by)
	}
	return lines, me.NewViewersUntil
}

// tells checks what everyone in acme is told. Those not in it are told nothing,
// and nobody is told of someone that Who sees you does not name.
func (w *world) tells(want map[string][]string) {
	w.t.Helper()
	for _, name := range []string{"ana", "rui", "bia", "caio", "davi", "gil", "hugo"} {
		got, _ := w.news(name)
		if len(want[name]) == 0 {
			require.Empty(w.t, got, name)
		} else {
			require.Equal(w.t, want[name], got, name)
		}
		var page struct {
			Viewers []struct{ Name, Level string }
		}
		require.NoError(w.t, json.Unmarshal([]byte(w.can(panel(name, "acme"), organizations+"Get", `{}`)), &page))
		for _, line := range got {
			said, _, _ := strings.Cut(line, " by ")
			require.Contains(w.t, fmt.Sprint(page.Viewers), "{"+said+"}", name)
		}
	}
	require.NotContains(w.t, w.can(panel("fay", "other"), organizations+"Me", `{}`), "newViewers")
	require.NotContains(w.t, w.can(panel("gil", "other"), organizations+"Me", `{}`), "newViewers")
}

func (w *world) putAway(name string) {
	w.t.Helper()
	_, until := w.news(name)
	w.can(panel(name, "acme"), organizations+"PutAwayNewViewers", `{"until":"`+until+`"}`)
}

func TestAWiderRuleIsNews(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rui := panel("rui", "acme")
	w.tells(nil)

	// davi is in Platform, which sees the figures of Support, where hugo and rui are.
	w.can(rui, organizations+"SetAccess", w.rule("platform", "support", "sessions", "figures"))
	w.tells(map[string][]string{"hugo": {"davi sessions by rui"}}) // rui did it, so it is no news to him
	w.putAway("hugo")
	w.tells(nil)

	w.can(rui, organizations+"SetAccess", w.rule("platform", "support", "figures", "sessions"))
	w.can(rui, organizations+"SetAccess", w.rule("platform", "support", "", "figures"))
	w.tells(nil)

	// A new rule, made by someone else than those in it.
	w.can(panel("ana", "acme"), organizations+"SetAccess", w.rule("payments", "support", "figures", ""))
	both := []string{"bia figures by ana", "caio figures by ana"}
	w.tells(map[string][]string{"hugo": both, "rui": both})
}

func TestSomeoneNewInATeamIsNews(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	// gil comes to Platform: he reads davi, bia and caio, and davi reads him. What he
	// sees of Support is the figures.
	w.can(ana, organizations+"UpdatePerson", w.updated("gil", "member", "platform"))
	w.tells(map[string][]string{
		"davi": {"gil sessions by ana"}, "bia": {"gil sessions by ana"}, "caio": {"gil sessions by ana"},
		"hugo": {"gil figures by ana"}, "rui": {"gil figures by ana"},
		"gil": {"davi sessions by ana", "hugo sessions by ana", "rui sessions by ana"},
	})
	// As an admin he sees no more of them than now, and of ana the figures.
	w.can(panel("rui", "acme"), organizations+"UpdatePerson", w.updated("gil", "admin", "platform"))
	require.Equal(t, []string{"gil figures by rui"}, first(w.news("ana")))

	// With the team gone he is an admin still, and davi sees nothing of him.
	w.can(ana, organizations+"UpdatePerson", w.updated("gil", "admin"))
	w.tells(map[string][]string{
		"ana": {"gil figures by rui"}, "davi": {"gil figures by ana"}, "bia": {"gil figures by ana"}, "caio": {"gil figures by ana"},
		"hugo": {"gil figures by ana"}, "rui": {"gil figures by ana"},
	})
}

func first(lines []string, _ string) []string { return lines }

func TestAccessForOneselfIsSaid(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rui := panel("rui", "acme")
	w.can(rui, organizations+"SetAccess", w.rule("support", "payments", "sessions", ""))
	told := []string{"hugo sessions by rui", "rui sessions by themselves"}
	w.tells(map[string][]string{"bia": told, "caio": told})
	require.Contains(t, w.can(panel("bia", "acme"), organizations+"Me", `{}`), `"byThemselves":true`)
}

func TestWhatIsUndoneIsNoNews(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	w.can(ana, organizations+"SetAccess", w.rule("payments", "support", "sessions", ""))
	w.can(ana, organizations+"SetAccess", w.rule("payments", "support", "figures", "sessions"))
	w.tells(map[string][]string{"hugo": {"bia figures by ana", "caio figures by ana"}, "rui": {"bia figures by ana", "caio figures by ana"}})
	w.can(ana, organizations+"SetAccess", w.rule("payments", "support", "", "figures"))
	w.tells(nil)
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM new_viewers`))

	w.can(ana, organizations+"UpdatePerson", w.updated("gil", "member", "payments"))
	w.can(ana, organizations+"RemovePerson", w.about(ana, "gil"))
	for _, name := range []string{"bia", "caio", "davi"} {
		require.Empty(t, first(w.news(name)), name)
	}
}

// Putting the notice away is for what it said.
func TestPuttingAwayNewViewers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana, hugo := panel("ana", "acme"), panel("hugo", "acme")
	w.can(ana, organizations+"SetAccess", w.rule("payments", "support", "figures", ""))
	_, until := w.news("hugo")
	w.can(ana, organizations+"SetAccess", w.rule("payments", "support", "sessions", "figures"))
	w.can(hugo, organizations+"PutAwayNewViewers", `{"until":"`+until+`"}`)
	require.Equal(t, []string{"bia sessions by ana", "caio sessions by ana"}, first(w.news("hugo")))
	w.can(hugo, organizations+"PutAwayNewViewers", `{}`)
	require.Len(t, first(w.news("hugo")), 2, "nothing was read")
	w.putAway("hugo")
	require.Empty(t, first(w.news("hugo")))
	require.Equal(t, "0", w.one(`SELECT COUNT(*) FROM new_viewers WHERE person_id = 'hugo'`))

	// It is theirs alone to put away, and not that of another organization.
	require.Equal(t, []string{"bia sessions by ana", "caio sessions by ana"}, first(w.news("rui")))
	w.can(panel("gil", "other"), organizations+"PutAwayNewViewers", `{"until":"9999"}`)
	require.Len(t, first(w.news("rui")), 2)
}

// Whoever joins has read who sees them. Those they see have not.
func TestJoiningIsNewsForTheOthers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ana := panel("ana", "acme")
	w.can(ana, organizations+"Invite", `{"emails":["eva@example.com"],"role":"member","teamIds":["payments"],`+w.in("payments")+`}`)
	id := w.one(`SELECT id FROM invitations`)
	w.tells(nil)
	w.joins(panel("eva", "acme"), id)
	require.Empty(t, first(w.news("eva")))
	w.tells(map[string][]string{"bia": {"eva figures by ana"}, "caio": {"eva figures by ana"}})

	w.can(ana, organizations+"UpdatePerson", w.updated("eva", "member", "support"))
	w.tells(map[string][]string{"davi": {"eva sessions by ana"}})
	require.Empty(t, first(w.news("eva")), "davi saw more of her before")
}
