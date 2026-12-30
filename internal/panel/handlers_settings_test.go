package panel

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

type fakePreferencesService struct {
	prosav1connect.UnimplementedPreferencesServiceHandler
	mu        sync.Mutex
	prefs     map[string]string
	lastEmail string
	setCalls  int
	getErr    error
	answered  func() // runs between reading and answering
}

func (f *fakePreferencesService) Get(_ context.Context, req *connect.Request[prosav1.PreferencesServiceGetRequest]) (*connect.Response[prosav1.PreferencesServiceGetResponse], error) {
	f.mu.Lock()
	out, err, answered := maps.Clone(f.prefs), f.getErr, f.answered
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if answered != nil {
		answered()
	}
	return connect.NewResponse(&prosav1.PreferencesServiceGetResponse{Preferences: out}), nil
}

func (f *fakePreferencesService) Set(_ context.Context, req *connect.Request[prosav1.PreferencesServiceSetRequest]) (*connect.Response[prosav1.PreferencesServiceSetResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prefs == nil {
		f.prefs = map[string]string{}
	}
	f.prefs[req.Msg.Key] = req.Msg.Value
	f.lastEmail = req.Msg.OwnerEmail
	f.setCalls++
	return connect.NewResponse(&prosav1.PreferencesServiceSetResponse{}), nil
}

func (f *fakePreferencesService) Delete(_ context.Context, req *connect.Request[prosav1.PreferencesServiceDeleteRequest]) (*connect.Response[prosav1.PreferencesServiceDeleteResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.prefs, req.Msg.Key)
	f.lastEmail = req.Msg.OwnerEmail
	return connect.NewResponse(&prosav1.PreferencesServiceDeleteResponse{}), nil
}

func (f *fakePreferencesService) snapshot() (calls int, email string, theme string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.setCalls, f.lastEmail, f.prefs["theme"]
}

func (f *fakePreferencesService) snapshotPrefs() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for k, v := range f.prefs {
		out[k] = v
	}
	return out
}

func newPanelWithPreferences(t *testing.T) (*Panel, *fakePreferencesService) {
	t.Helper()
	fake := &fakePreferencesService{}
	path, handler := prosav1connect.NewPreferencesServiceHandler(fake)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	p, err := New(Config{
		ServerURL:     server.URL,
		AdminToken:    "secret",
		CookieKey:     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OwnerEmails:   []string{"dev@localhost"},
		ListenAddr:    ":0",
		PublicBaseURL: "http://panel.test",
	})
	require.NoError(t, err)
	return p, fake
}

type fakeAppTokens struct {
	prosav1connect.UnimplementedAppTokensServiceHandler
}

func (fakeAppTokens) Create(context.Context, *connect.Request[prosav1.AppTokensServiceCreateRequest]) (*connect.Response[prosav1.AppTokensServiceCreateResponse], error) {
	return connect.NewResponse(&prosav1.AppTokensServiceCreateResponse{Secret: "made-up-token"}), nil
}

// A new token shows once, with a button to copy it.
func TestNewAppTokenHasACopyButton(t *testing.T) {
	t.Parallel()
	p, _ := newPanelWithPreferences(t)
	_, handler := prosav1connect.NewAppTokensServiceHandler(fakeAppTokens{})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	p.clients.AppTokens = prosav1connect.NewAppTokensServiceClient(http.DefaultClient, server.URL)
	req := httptest.NewRequest(http.MethodPost, "/settings/app-tokens/new", strings.NewReader("name=widgets"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(issueTestSessionCookie(t, p))
	rr := httptest.NewRecorder()
	p.handleNewAppToken(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `<code>made-up-token</code><button class="btn" type="button" data-copy>Copy</button>`)

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/settings/app-tokens", nil)
	req.AddCookie(issueTestSessionCookie(t, p))
	p.handleAppTokens(rr, req)
	require.NotContains(t, rr.Body.String(), "made-up-token")
}

func TestSetThemePersistsValidChoice(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)

	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/settings/theme",
		strings.NewReader(url.Values{
			"theme": {"dracula"},
			"csrf":  {csrfForTestSessionCookie(t, p, cookie)},
		}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNoContent, rec.Code)
	calls, email, theme := fake.snapshot()
	require.Equal(t, 1, calls)
	require.Equal(t, "dev@localhost", email)
	require.Equal(t, "dracula", theme)
}

func TestSetThemeRejectsUnknownTheme(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)

	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/settings/theme",
		strings.NewReader(url.Values{
			"theme": {"neon-disco"},
			"csrf":  {csrfForTestSessionCookie(t, p, cookie)},
		}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	calls, _, _ := fake.snapshot()
	require.Equal(t, 0, calls)
}

func TestSetThemeRequiresCSRF(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)

	req := httptest.NewRequest(http.MethodPost, "/settings/theme",
		strings.NewReader("theme=dracula"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(issueTestSessionCookie(t, p))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code)
	calls, _, _ := fake.snapshot()
	require.Equal(t, 0, calls)
}

func TestSetDefaultWindowPersistsValidChoice(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)

	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/settings/window",
		strings.NewReader(url.Values{
			"window": {"7d"},
			"csrf":   {csrfForTestSessionCookie(t, p, cookie)},
		}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNoContent, rec.Code)
	prefs := fake.snapshotPrefs()
	require.Equal(t, "7d", prefs[windowDefaultKey])
}

func TestSetDefaultWindowToThirtyDaysClearsStoredDefault(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)
	fake.mu.Lock()
	fake.prefs = map[string]string{windowDefaultKey: "7d"}
	fake.mu.Unlock()

	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/settings/window",
		strings.NewReader(url.Values{
			"window": {"30d"},
			"csrf":   {csrfForTestSessionCookie(t, p, cookie)},
		}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNoContent, rec.Code)
	prefs := fake.snapshotPrefs()
	require.NotContains(t, prefs, windowDefaultKey)
}

func TestSetDefaultWindowRejectsUnknownWindow(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)

	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/settings/window",
		strings.NewReader(url.Values{
			"window": {"90d"},
			"csrf":   {csrfForTestSessionCookie(t, p, cookie)},
		}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	prefs := fake.snapshotPrefs()
	require.NotContains(t, prefs, windowDefaultKey)
}

func TestResetPreferencesClearsThemeAndWindows(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)
	fake.mu.Lock()
	fake.prefs = map[string]string{
		themePrefKey:                  "dracula",
		windowDefaultKey:              "7d",
		windowPageKey(windowPageHome): "12h",
	}
	fake.mu.Unlock()
	p.cacheLook("dev@localhost", look{"dracula", shapeRound, ""})

	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/settings/reset",
		strings.NewReader(url.Values{
			"csrf": {csrfForTestSessionCookie(t, p, cookie)},
		}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/settings/appearance", rec.Header().Get("Location"))
	prefs := fake.snapshotPrefs()
	require.NotContains(t, prefs, themePrefKey)
	require.NotContains(t, prefs, windowDefaultKey)
	require.NotContains(t, prefs, windowPageKey(windowPageHome))

	req = httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, `data-theme="atlas"`)
	require.Contains(t, body, `value="30d" checked`)
}

func TestSettingsPageRendersThemePicker(t *testing.T) {
	t.Parallel()
	p, _ := newPanelWithPreferences(t)

	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.AddCookie(issueTestSessionCookie(t, p))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, `data-theme="atlas"`)
	for _, theme := range Themes {
		require.Contains(t, body, `data-theme="`+theme.ID+`"`)
	}
	require.Contains(t, body, "theme-map")
	require.Contains(t, body, `value="dracula"`)
	require.Contains(t, body, "Solarized Dark")
	require.Contains(t, body, `action="/settings/reset"`)
	require.Contains(t, body, `setting('window', '30d')`)
	require.Contains(t, body, "Default window")
	require.NotContains(t, body, "ZgotmplZ")
}

func TestSettingsDoNotShowDefaultsAsChoices(t *testing.T) {
	t.Parallel()
	p, prefs := newPanelWithPreferences(t)
	prefs.getErr = errors.New("away")
	owner := func(r *http.Request) { r.AddCookie(issueTestSessionCookie(t, p)) }
	page := ask(t, p, http.MethodGet, "/settings", nil, owner)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), "Your preferences did not load.")
	require.NotRegexp(t, `name="(window|shape|theme|language)"`, page.Body.String())

	tokens := ask(t, p, http.MethodGet, "/settings/app-tokens", nil, owner).Body.String()
	require.Contains(t, tokens, "The app tokens did not load.")
	require.NotContains(t, tokens, "No app tokens yet")
}

// What somebody typed is still there when the server refuses it.
func TestARefusedFormSaysWhatIsWrong(t *testing.T) {
	t.Parallel()
	p, _ := newPanelWithPreferences(t)
	cookie := issueTestSessionCookie(t, p)
	owner := func(r *http.Request) { r.AddCookie(cookie) }
	send := func(name string) *httptest.ResponseRecorder {
		return ask(t, p, http.MethodPost, "/settings/app-tokens/new", url.Values{"csrf": {csrfForTestSessionCookie(t, p, cookie)}, "name": {name}}, owner)
	}
	rec := send("  ")
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), `aria-describedby="name-hint name-problem" aria-invalid="true" data-problem-id="name-problem"`)
	require.Contains(t, rec.Body.String(), "Give the token a name.")

	rec = send("widgets") // and here the server is away
	require.Contains(t, rec.Body.String(), "The token was not created. Try again.")
	require.Contains(t, rec.Body.String(), `value="widgets"`)
	_, form, _ := strings.Cut(rec.Body.String(), `<section class="form"`)
	require.Contains(t, form, "The token was not created. Try again.", "a dialog shows only the form")
}

func TestSettingsAreForWhoMaySeeThem(t *testing.T) {
	t.Parallel()
	p, _ := newPanelWithPreferences(t)
	owner := func(r *http.Request) { r.AddCookie(issueTestSessionCookie(t, p)) }
	for _, group := range settingsGroups() {
		for _, entry := range group.Entries {
			if entry.Shown != nil && entry.ID != "storage" { // of an organization, and this server has none
				require.Equal(t, http.StatusNotFound, ask(t, p, http.MethodGet, "/settings/"+entry.ID, nil, owner).Code, entry.ID)
				continue
			}
			page := ask(t, p, http.MethodGet, "/settings/"+entry.ID, nil, owner)
			require.Equal(t, http.StatusOK, page.Code, entry.ID)
			require.Contains(t, page.Body.String(), `href="/settings/`+entry.ID+`" aria-current="page"`)
			require.NotEmpty(t, icon(entry.Icon), "icons.html has no i-%s", entry.Icon)
			require.Equal(t, http.StatusFound, ask(t, p, http.MethodGet, "/settings/"+entry.ID, nil, func(*http.Request) {}).Code, "without a session")
		}
	}
	require.Equal(t, http.StatusNotFound, ask(t, p, http.MethodGet, "/settings/nowhere", nil, owner).Code)

	hidden := settingsEntry{ID: "x", Shown: func(*Panel, *http.Request) bool { return false }}
	require.False(t, hidden.shownTo(p, httptest.NewRequest(http.MethodGet, "/settings/x", nil)))
	require.True(t, settingsEntry{}.shownTo(p, nil))
}

// Two settings changed at once both stay.
func TestThemeAndFinishSaveTogether(t *testing.T) {
	t.Parallel()
	for range 20 {
		p, _ := newPanelWithPreferences(t)
		cookie := issueTestSessionCookie(t, p)
		csrf := csrfForTestSessionCookie(t, p, cookie)
		var wg sync.WaitGroup
		for key, value := range map[string]string{"theme": "dracula", "shape": "round"} {
			wg.Go(func() {
				req := httptest.NewRequest(http.MethodPost, "/settings/"+key, strings.NewReader(url.Values{key: {value}, "csrf": {csrf}}.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.AddCookie(cookie)
				p.mux.ServeHTTP(httptest.NewRecorder(), req)
			})
		}
		wg.Wait()
		require.Equal(t, look{"dracula", "round", ""}, p.lookFor(t.Context(), "dev@localhost"))
	}
}

// A page that asked for the look before a change does not bring it back.
func TestOlderReadDoesNotUndoAChange(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)
	const owner = "dev@localhost"
	reading, answer := make(chan struct{}), make(chan struct{})
	fake.answered = sync.OnceFunc(func() { close(reading); <-answer })

	page := make(chan look)
	go func() { page <- p.lookFor(t.Context(), owner) }()
	<-reading
	p.cacheLook(owner, look{"dracula", shapeRound, ""})
	close(answer)
	require.Equal(t, look{"dracula", shapeRound, ""}, <-page)
	require.Equal(t, look{"dracula", shapeRound, ""}, p.lookFor(t.Context(), owner))
}

// The look is read again after a change that could not read the rest of it.
func TestChangeAfterAFailedReadKeepsTheOtherSetting(t *testing.T) {
	t.Parallel()
	p, fake := newPanelWithPreferences(t)
	fake.prefs, fake.getErr = map[string]string{shapePrefKey: shapeRound}, connect.NewError(connect.CodeUnavailable, errors.New("down"))
	cookie := issueTestSessionCookie(t, p)
	req := httptest.NewRequest(http.MethodPost, "/settings/theme", strings.NewReader(url.Values{"theme": {"dracula"}, "csrf": {csrfForTestSessionCookie(t, p, cookie)}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	p.mux.ServeHTTP(httptest.NewRecorder(), req)

	fake.mu.Lock()
	fake.getErr = nil
	fake.mu.Unlock()
	require.Equal(t, look{"dracula", shapeRound, ""}, p.lookFor(t.Context(), "dev@localhost"))
}
