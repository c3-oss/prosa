package panel

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/i18n"
)

func TestTheBarShowsWhatWaitsOnlyWhenSomethingDoes(t *testing.T) {
	t.Parallel()
	views, err := loadViews()
	require.NoError(t, err)
	draw := func(note barNote) string {
		var out strings.Builder
		require.NoError(t, views["gallery"].ExecuteTemplate(&out, "base", map[string]any{
			"Me": person{Email: "marlow@example.com"}, "BarNote": note, "Nav": "projects",
			"Bar": []barItem{{ID: "home", Label: i18n.Msg("Home"), URL: "/"}, {ID: "projects", Label: i18n.Msg("Projects"), URL: "/projects", Desk: true}},
		}))
		return out.String()
	}
	require.NotContains(t, draw(barNote{}), "top-note")
	page := draw(barNote{Count: 4, Word: "new|new // sessions, after their number", URL: "/waiting"})
	require.Contains(t, page, `<a class="top-note" href="/waiting"><span class="tag is-on">4</span> <span>new</span></a>`)
	require.Contains(t, page, `<a class="nav-desk" href="/projects">Projects</a>`, "under More on a phone")
	require.Contains(t, page, `<summary class="tab is-mine">`, "More says where the reader is")
}
