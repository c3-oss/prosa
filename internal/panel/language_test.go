package panel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

var en, pt, es = i18n.English, i18n.Find("pt-BR"), i18n.Find("es-ES")

func ask(t *testing.T, p *Panel, method, target string, form url.Values, change func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if change != nil {
		change(req)
	}
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec
}

func speaks(tag string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Accept-Language", tag) }
}

func TestEveryPageSpeaksEveryLanguage(t *testing.T) {
	t.Parallel()
	p := newAtlasPanel(t, nil)
	owner := cookieFor(t, p, "owner@example.com")
	pages := []string{
		"/", "/?view=log", "/?view=day", "/?view=week", "/?view=month", "/?view=year", "/sessions", "/sessions?session=one",
		"/projects", "/projects/acme/rocket", "/insights", "/insights/time", "/insights/spend", "/insights/models", "/insights/tools",
		"/insights/delegation", "/insights/issues", "/profiles", "/profiles?agent=codex&profile=default", "/devices",
	}
	for _, l := range i18n.All {
		for _, page := range pages {
			rec := ask(t, p, http.MethodGet, page, nil, func(r *http.Request) {
				r.AddCookie(owner)
				speaks(l.Tag)(r)
			})
			require.Equal(t, http.StatusOK, rec.Code, "%s in %s", page, l.Tag)
			require.Equal(t, l.Tag, rec.Header().Get("Content-Language"), page)
			body := rec.Body.String()
			require.Contains(t, body, `<html lang="`+l.Tag+`"`, page)
			require.Contains(t, body, ">"+l.T("Projects")+"</a>", page)
			require.NotContains(t, body, "ZgotmplZ", "%s in %s", page, l.Tag)
			require.NotRegexp(t, `>[^<>{}]*\{\w+\}[^<>{}]*<`, body, "%s in %s: a value is missing", page, l.Tag)
		}
	}
}

func TestLoginFollowsTheBrowserAndKeepsAChoice(t *testing.T) {
	t.Parallel()
	p := newPanelWithOwners(t, "dev@localhost")
	rec := ask(t, p, http.MethodGet, "/login", nil, speaks("es-MX,es;q=0.9"))
	require.Contains(t, rec.Body.String(), "Todas tus sesiones con agentes de IA, en un solo sitio")
	require.Contains(t, rec.Header().Get("Vary"), "Accept-Language")
	require.Equal(t, "es-ES", rec.Result().Header.Get("Content-Language")) //nolint:bodyclose // the recorder keeps it in memory

	rec = ask(t, p, http.MethodGet, "/login?lang=pt-BR", nil, speaks("es"))
	require.Equal(t, http.StatusFound, rec.Code)
	chosen := findCookie(rec.Result().Cookies(), languageCookie)
	require.NotNil(t, chosen)
	rec = ask(t, p, http.MethodGet, "/login", nil, func(r *http.Request) { speaks("es")(r); r.AddCookie(chosen) })
	require.Contains(t, rec.Body.String(), "Todas as suas sessões com agentes de IA em um só lugar")

	rec = ask(t, p, http.MethodGet, "/login?error=denied", nil, nil)
	require.Contains(t, rec.Body.String(), `href="/login?lang=es-ES&amp;error=denied"`)
	rec = ask(t, p, http.MethodGet, "/login?lang=es-ES&error=denied", nil, nil)
	require.Equal(t, "/login?error=denied", rec.Header().Get("Location"), "the reason stays in the new language")

	rec = ask(t, p, http.MethodGet, "/login?error=gone", nil, nil)
	require.Contains(t, rec.Body.String(), "This person has no access any more.")

	rec = ask(t, p, http.MethodGet, "/login?lang=xx", nil, nil)
	require.Nil(t, findCookie(rec.Result().Cookies(), languageCookie), "an unknown language is not kept")
}

func TestAChoiceAtTheLoginIsSaved(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)
	rec := httptest.NewRecorder()
	p.keepLoginLanguage(rec, func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/dev-login", nil)
		r.AddCookie(&http.Cookie{Name: languageCookie, Value: newChoice + "pt-BR"})
		return r
	}(), "dev@localhost")
	require.Equal(t, "pt-BR", fake.snapshotPrefs()[languagePrefKey])

	// The cookie of an earlier visit is not a choice.
	require.NoError(t, p.saveLanguage(t.Context(), "dev@localhost", "es-ES"))
	r := httptest.NewRequest(http.MethodPost, "/dev-login", nil)
	r.AddCookie(findCookie(rec.Result().Cookies(), languageCookie))
	p.keepLoginLanguage(httptest.NewRecorder(), r, "dev@localhost")
	require.Equal(t, "es-ES", fake.snapshotPrefs()[languagePrefKey])
}

func TestSettingsChooseTheLanguage(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)
	owner := issueTestSessionCookie(t, p)
	csrf := csrfForTestSessionCookie(t, p, owner)
	choose := func(tag string) *httptest.ResponseRecorder {
		return ask(t, p, http.MethodPost, "/settings/language", url.Values{"csrf": {csrf}, "language": {tag}}, func(r *http.Request) { r.AddCookie(owner) })
	}
	settings := func() string {
		return ask(t, p, http.MethodGet, "/settings", nil, func(r *http.Request) { r.AddCookie(owner); speaks("es")(r) }).Body.String()
	}
	require.Contains(t, settings(), "<h1>Ajustes</h1>")
	require.Contains(t, settings(), `value="auto" selected`)

	require.Equal(t, http.StatusSeeOther, choose("pt-BR").Code)
	require.Equal(t, "pt-BR", fake.snapshotPrefs()[languagePrefKey])
	require.Contains(t, settings(), "<h1>Configurações</h1>", "the choice wins over the browser")
	require.Contains(t, settings(), `value="pt-BR" lang="pt-BR" selected`)

	require.Equal(t, http.StatusBadRequest, choose("xx").Code)
	require.NotContains(t, settings(), `value="en-XA"`)
	require.Equal(t, http.StatusBadRequest, choose("en-XA").Code)
	p.cfg.DevLoginEmail = "dev@localhost"
	require.Equal(t, http.StatusSeeOther, choose("en-XA").Code)
	require.Contains(t, settings(), `value="en-XA" lang="en-XA" selected`)
	require.Equal(t, http.StatusSeeOther, choose("auto").Code)
	require.NotContains(t, fake.snapshotPrefs(), languagePrefKey)
	require.Contains(t, settings(), "<h1>Ajustes</h1>")
}

// Another browser may have cleared the choice that this one has a cookie of.
func TestAnOldCookieDoesNotOutliveTheChoice(t *testing.T) {
	t.Parallel()
	p, _ := newPanelWithPreferences(t)
	owner := issueTestSessionCookie(t, p)
	old := func(r *http.Request) {
		r.AddCookie(owner)
		r.AddCookie(&http.Cookie{Name: languageCookie, Value: "pt-BR"})
		speaks("es")(r)
	}
	require.Contains(t, ask(t, p, http.MethodGet, "/settings", nil, old).Body.String(), "<h1>Ajustes</h1>")

	csrf := csrfForTestSessionCookie(t, p, owner)
	rec := ask(t, p, http.MethodPost, "/settings/reset", url.Values{"csrf": {csrf}}, old)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Negative(t, findCookie(rec.Result().Cookies(), languageCookie).MaxAge)
}

// A page left open does not get parts in another language.
func TestAPageInTheOldLanguageLoadsAgain(t *testing.T) {
	t.Parallel()
	p := newAtlasPanel(t, nil)
	owner := cookieFor(t, p, "owner@example.com")
	part := func(has string) *httptest.ResponseRecorder {
		return ask(t, p, http.MethodGet, "/sessions", nil, func(r *http.Request) {
			r.AddCookie(owner)
			speaks("pt-BR")(r)
			r.Header.Set("HX-Request", "true")
			r.Header.Set(languageHeader, has)
		})
	}
	require.Equal(t, "true", part("en-US").Header().Get("HX-Refresh"))
	require.Empty(t, part("pt-BR").Header().Get("HX-Refresh"))
}

// A page that the browser kept asks this way whether it is old.
func TestAKeptPageAsksForTheLanguage(t *testing.T) {
	t.Parallel()
	p, _ := newPanelWithPreferences(t)
	owner := issueTestSessionCookie(t, p)
	require.NoError(t, p.saveLanguage(t.Context(), "dev@localhost", "es-ES"))
	for has, want := range map[string]string{"en-US": "true", "es-ES": ""} {
		rec := ask(t, p, http.MethodGet, "/settings/language", nil, func(r *http.Request) {
			r.AddCookie(owner)
			r.Header.Set("HX-Request", "true")
			r.Header.Set(languageHeader, has)
		})
		require.Equal(t, http.StatusNoContent, rec.Code)
		require.Equal(t, want, rec.Header().Get("HX-Refresh"), has)
	}
}

func TestThePseudoLanguageNeedsTheDevLogin(t *testing.T) {
	t.Parallel()
	p := newPanelWithOwners(t, "dev@localhost")
	require.Nil(t, p.findLanguage("en-XA"))
	p.cfg.DevLoginEmail = "dev@localhost"
	require.Equal(t, i18n.Pseudo, p.findLanguage("en-XA"))
}

func TestNamesSortByTheLanguage(t *testing.T) {
	t.Parallel()
	require.Negative(t, en.Compare("ágil", "beta"))
	require.Negative(t, es.Compare("nube", "ñandú"))
	require.Negative(t, es.Compare("ñandú", "oro"))

	// The same names with the marks written apart.
	require.Negative(t, en.Compare("a\u0301gil", "azul"))
	require.Negative(t, es.Compare("nube", "n\u0303andu\u0301"))
	require.Negative(t, es.Compare("n\u0303andu\u0301", "oro"))
}

func TestFilterMenusSortByTheLanguage(t *testing.T) {
	a, b, c := atlasSessions()[0], atlasSessions()[0], atlasSessions()[0]
	a.Id, a.Profile, b.Id, b.Profile, c.Id, c.Profile = "a", "Beta", "b", "\u00c1gil", "c", "casa"
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{a, b, c}, TotalCount: 3}})
	body := getPage(t, p, "/sessions")
	at := func(name string) int { return strings.Index(body, `name="profile" value="`+name+`"`) }
	require.Positive(t, at("\u00c1gil"))
	require.Less(t, at("\u00c1gil"), at("Beta"))
	require.Less(t, at("Beta"), at("casa"))

	devices := deviceNames{"1": "Beta", "2": "\u00c1gil"}
	menus := p.menus(httptest.NewRequest(http.MethodGet, "/sessions", nil), filterChoice{}, nil, devices)
	require.Equal(t, "\u00c1gil", menus[3].Options[0].Label)

	require.Positive(t, profilesByName(pt)(profileKey{"codex", "Beta"}, profileKey{"codex", "\u00c1gil"}))
	require.Negative(t, profilesByName(pt)(profileKey{"codex", "Beta"}, profileKey{"gemini", "\u00c1gil"}))
}

func TestTheWindowInAHeadline(t *testing.T) {
	t.Parallel()
	for last, want := range map[string][3]string{
		"1h":   {"In the last hour", "Na \u00faltima hora", "En la \u00faltima hora"},
		"24h":  {"In the last 24 hours", "Nas \u00faltimas 24 horas", "En las \u00faltimas 24 horas"},
		"1d":   {"In the last day", "No \u00faltimo dia", "En el \u00faltimo d\u00eda"},
		"30d":  {"In the last 30 days", "Nos \u00faltimos 30 dias", "En los \u00faltimos 30 d\u00edas"},
		"365d": {"In the last year", "No \u00faltimo ano", "En el \u00faltimo a\u00f1o"},
	} {
		for i, l := range []*i18n.Locale{en, pt, es} {
			require.Equal(t, want[i], windowPhrase(l, last))
		}
	}
	for last, want := range map[string][3]string{
		"1h":  {"in the hour before", "na hora anterior", "en la hora anterior"},
		"24h": {"in the 24 hours before", "nas 24 horas anteriores", "en las 24 horas anteriores"},
		"1d":  {"in the day before", "no dia anterior", "en el día anterior"},
		"30d": {"in the 30 days before", "nos 30 dias anteriores", "en los 30 días anteriores"},
	} {
		for i, l := range []*i18n.Locale{en, pt, es} {
			require.Equal(t, want[i], windowBefore(l, last))
		}
	}
}

// What a language costs in a page full of words.
func BenchmarkSettings(b *testing.B) {
	views, err := allViews()
	require.NoError(b, err)
	for _, l := range i18n.All {
		b.Run(l.Tag, func(b *testing.B) {
			own, err := views[look{Shape: shapeSharp, Lang: l.Tag}]()
			require.NoError(b, err)
			data := map[string]any{"Title": "x", "Me": person{}, "Bar": (*Panel).barItems(nil, nil), "Themes": Themes, "Shapes": Shapes, "Languages": i18n.All, "Browser": l, "Windows": windowChoices(l, "30d")}
			for b.Loop() {
				require.NoError(b, own["settings_appearance"].ExecuteTemplate(io.Discard, "settings_appearance", data))
			}
		})
	}
}

func BenchmarkFirstLanguage(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		views, err := allViews()
		require.NoError(b, err)
		_, err = views[look{Shape: shapeSharp, Lang: "en-US"}]()
		require.NoError(b, err)
	}
}
