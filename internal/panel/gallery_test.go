package panel

import (
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template/parse"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/assets"
	"github.com/c3-oss/prosa/internal/panel/templates"
)

// The frame of every page, and files that belong to one screen. sharedStyles hold
// what more than one screen is built from.
var (
	notParts     = []string{"base.html", "side_panel.html", "raw_chunk.html", "calendar.html", "storage_parts.html"}
	sharedStyles = []string{"controls.css", "components.css"}
)

func eachPart(visit func(part)) {
	for _, group := range gallery() {
		for _, p := range group.Parts {
			visit(p)
		}
	}
}

// drawnGallery draws every example in English, in both shapes.
func drawnGallery(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, shape := range Shapes {
		a, err := newArtist(i18n.English, shape.ID)
		require.NoError(t, err)
		eachPart(func(p part) {
			for i, e := range p.Examples {
				html, _, err := a.draw(&p, i)
				require.NoError(t, err)
				require.NotEmpty(t, strings.TrimSpace(string(html)), "%s: %s shows nothing", p.ID, e.Name)
				require.NotContains(t, string(html), "ZgotmplZ", "%s: %s has a value that the template refuses", p.ID, e.Name)
				out.WriteString(string(html))
			}
		})
	}
	return out.String()
}

func TestEveryPartSaysWhatItIsFor(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	eachPart(func(p part) {
		require.False(t, seen[p.ID], "%s is there twice", p.ID)
		seen[p.ID] = true
		require.NotEmpty(t, p.Name, p.ID)
		require.NotEmpty(t, p.Group, p.ID)
		require.NotEmpty(t, p.To, p.ID)
		require.NotEmpty(t, p.When, p.ID)
		require.NotEmpty(t, p.Examples, p.ID)
		require.NotEmpty(t, p.Hears, "%s: say what a screen reader hears", p.ID)
	})
}

// A new shared template or class without an entry here cannot be found by whoever
// builds the next screen.
func TestTheGalleryShowsEverySharedPart(t *testing.T) {
	t.Parallel()
	documented := map[string]bool{}
	scripted := map[string]bool{}
	eachPart(func(p part) {
		for _, name := range p.Defines {
			documented[name] = true
		}
		for _, name := range p.Scripted {
			scripted[name] = true
		}
	})
	defines := map[string]bool{}
	for _, file := range sharedTemplates {
		if slices.Contains(notParts, file) {
			continue
		}
		text, err := fs.ReadFile(templates.FS, file)
		require.NoError(t, err)
		for _, m := range regexp.MustCompile(`{{define "([^"]+)"}}`).FindAllStringSubmatch(string(text), -1) {
			defines[m[1]] = true
			if !strings.HasPrefix(m[1], "i-") {
				require.True(t, documented[m[1]], "%s: add %q to the gallery, in the Defines of its part", file, m[1])
			}
		}
	}
	all, err := loadViews()
	require.NoError(t, err)
	for name := range documented {
		require.NotNil(t, all["gallery"].Lookup(name), "no template has the name %q", name)
	}

	frame, err := fs.ReadFile(templates.FS, "base.html") // is around the gallery too
	require.NoError(t, err)
	shown := map[string]bool{"page": true, "sp-facts": true /* the head of an open session, which is settled */}
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(drawnGallery(t)+string(frame), -1) {
		for _, class := range strings.Fields(m[1]) {
			shown[class] = true
		}
	}
	comment := regexp.MustCompile(`(?s)/\*.*?\*/|url\([^)]*\)|"[^"]*"`)
	var missing []string
	for _, file := range sharedStyles {
		css, err := fs.ReadFile(assets.FS, "css/"+file)
		require.NoError(t, err)
		for _, m := range regexp.MustCompile(`\.(-?[a-zA-Z][\w-]*)`).FindAllStringSubmatch(comment.ReplaceAllString(string(css), ""), -1) {
			if !shown[m[1]] && !scripted[m[1]] {
				missing = append(missing, file+" ."+m[1])
			}
		}
	}
	slices.Sort(missing)
	require.Empty(t, slices.Compact(missing), "no example shows these classes")
}

// Every color that a theme sets has a role.
func TestTheGalleryNamesEveryColor(t *testing.T) {
	t.Parallel()
	listed := map[string]bool{}
	for _, role := range colorRoles {
		listed[string(role.Token)] = true
	}
	for _, size := range typeSizes {
		listed[string(size[0])] = true
	}
	for _, name := range spaces {
		listed[string(name)] = true
	}
	for _, corner := range corners {
		listed[string(corner[0])] = true
	}
	// These are explained in words, or drawn by their classes.
	elsewhere := regexp.MustCompile(`^--(w|font|chart|fam|land|relief|duration|tile|ease|control|press|plate|radius-panel)\b`)
	names := tokenNames()
	require.Greater(t, len(names), 60)
	var missing []string
	for _, name := range names {
		if !listed[name] && !elsewhere.MatchString(name) {
			missing = append(missing, name)
		}
	}
	require.Empty(t, missing, "tokens.css: say what these are for in gallery_basics.go")
}

// An example says what the panel says, so it needs no words of its own.
func TestExamplesSayWhatThePanelSays(t *testing.T) {
	t.Parallel()
	known := i18n.All[1].Words
	var unknown []string
	eachPart(func(p part) {
		for _, e := range p.Examples {
			one := parse.New(e.Name)
			one.Mode = parse.SkipFuncCheck
			_, err := one.Parse(e.Markup, "", "", map[string]*parse.Tree{})
			require.NoError(t, err)
			eachCommand(one.Root, func(cmd *parse.CommandNode) {
				fun, ok := cmd.Args[0].(*parse.IdentifierNode)
				if !ok {
					return
				}
				if at, ok := translates[fun.Ident]; ok && len(cmd.Args) > at+1 {
					if lit, ok := cmd.Args[at+1].(*parse.StringNode); ok {
						if known[lit.Text] == "" {
							unknown = append(unknown, p.ID+": "+lit.Text)
						}
					}
				}
			})
		}
	})
	require.Empty(t, unknown, "the panel says none of these")
}

func galleryPanel(t *testing.T, devLogin string) (*Panel, *http.Cookie) {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler()) // one without organizations
	t.Cleanup(server.Close)
	p, err := New(Config{
		ServerURL: server.URL, AdminToken: "secret", CookieKey: strings.Repeat("0123456789abcdef", 4),
		OwnerEmails: []string{"a@example.com"}, ListenAddr: ":0", PublicBaseURL: "http://panel.test", DevLoginEmail: devLogin,
	})
	require.NoError(t, err)
	return p, cookieFor(t, p, "a@example.com")
}

// The gallery is there for whoever builds the panel, and no bar links to it.
func TestTheGalleryIsOnlyForDevelopment(t *testing.T) {
	t.Parallel()
	for login, want := range map[string]int{"": http.StatusNotFound, "a@example.com": http.StatusOK} {
		p, ck := galleryPanel(t, login)
		for _, path := range []string{"/design", "/design/button", "/design/window/button", "/design/button?theme=every&shape=round&lang=pt-BR", "/design/button?width=390"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.AddCookie(ck)
			p.securityHeaders(p.mux).ServeHTTP(w, r)
			require.Equal(t, want, w.Code, "%s with the login %q", path, login)
			bar, _, _ := strings.Cut(w.Body.String(), "<main")
			require.NotContains(t, bar, `href="/design`, path)
			framed := w.Code == http.StatusOK && strings.HasPrefix(path, "/design/window/")
			require.Equal(t, map[bool]string{true: "SAMEORIGIN", false: "DENY"}[framed], w.Header().Get("X-Frame-Options"), path)
			require.Contains(t, w.Header().Get("Content-Security-Policy"), "img-src 'self'", path)
		}
	}
}

func TestSeparateKeepsNamesApart(t *testing.T) {
	t.Parallel()
	require.Equal(t, template.HTML(`<input id="a-x" name="a-y"><b data-find-in="#a-x" title="id=&#34;x&#34;">`),
		separate(`<input id="x" name="y"><b data-find-in="#x" title="id=&#34;x&#34;">`, "a"))
}

func TestGoValueLeavesOutWhatIsEmpty(t *testing.T) {
	t.Parallel()
	require.Equal(t, `[]choice{
  choice{Label: "One", Current: true},
  choice{Label: "Two"},
  // and 1 more
}`, goValue([]choice{{Label: "One", Current: true}, {Label: "Two"}, {}}))
}

// --- the index for whoever writes the next screen ------------------------------------

var writeParts = flag.Bool("write-parts", false, "write docs/panel/parts.md")

const partsFile = "../../docs/panel/parts.md"

// docs/panel/parts.md says the same as the gallery, for readers without a browser.
func TestPartsFileIsCurrent(t *testing.T) {
	t.Parallel()
	if *writeParts {
		require.NoError(t, os.WriteFile(partsFile, []byte(partsText()), 0o644))
	}
	have, err := os.ReadFile(partsFile)
	require.NoError(t, err)
	require.Equal(t, partsText(), string(have), "run: just parts")
}

func partsText() string {
	var b strings.Builder
	b.WriteString("# Parts: prosa-panel\n\n<!-- Written by `just parts` from internal/panel/gallery_*.go. Change it there. -->\n\n")
	b.WriteString("Find what you want to do, then copy the markup. A panel with the dev login shows all\nof these with their states, at `/design`. The view types are in\n`internal/panel/components.go`.\n")
	for _, group := range gallery() {
		fmt.Fprintf(&b, "\n## %s\n\n| To | Use |\n| --- | --- |\n", group.Name)
		for _, p := range group.Parts {
			fmt.Fprintf(&b, "| %s | [%s](#%s) |\n", p.To, p.Name, strings.ReplaceAll(strings.ToLower(p.Name), " ", "-"))
		}
		for _, p := range group.Parts {
			fmt.Fprintf(&b, "\n### %s\n\n", p.Name)
			if p.Proposal {
				b.WriteString("No screen has it yet.\n\n")
			}
			fmt.Fprintf(&b, "- **Use it:** %s\n", p.When)
			fmt.Fprintf(&b, "- **Also called:** %s\n", p.Also)
			if p.Not != "" {
				fmt.Fprintf(&b, "- **Not for:** %s\n", p.Not)
			}
			if p.Write != "" {
				fmt.Fprintf(&b, "- **Write it:** %s\n", strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(p.Write))
			}
			if len(p.Keys) > 0 {
				var keys []string
				for _, k := range p.Keys {
					keys = append(keys, k[0]+" "+k[1])
				}
				fmt.Fprintf(&b, "- **Keys:** %s.\n", strings.Join(keys, "; "))
			}
			fmt.Fprintf(&b, "- **Heard:** %s\n", p.Hears)
			said := map[string]bool{}
			var markup []string
			for _, e := range p.Examples {
				if !e.Bare && !said[e.Markup] {
					said[e.Markup] = true
					markup = append(markup, "{{/* "+e.Name+" */}}\n"+e.Markup)
				}
			}
			if len(markup) > 0 {
				fmt.Fprintf(&b, "\n```html\n%s\n```\n", strings.Join(markup, "\n"))
			}
		}
	}
	return b.String()
}
