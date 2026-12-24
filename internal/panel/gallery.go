package panel

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/c3-oss/prosa/internal/i18n"
)

// The gallery shows every shared part of the panel in its states, drawn by the
// templates, styles and scripts of the screens. docs/panel/design-system.md says
// why it is built this way.

// part is one entry. Its texts are documentation, in English like docs/.
type part struct {
	ID, Name, Group string
	Also            string // what others call it, to be found by
	To              string // what somebody wants when they need it
	When, Not       string
	Write           string // what the markup does not say
	Keys            [][2]string
	Hears           string
	Defines         []string // the templates it documents
	Scripted        []string // classes that only a script adds
	Small           bool     // its examples stand side by side
	Proposal        bool     // not on any screen yet
	Examples        []example
}

// example is a state of a part. Markup is the text that is shown to copy, and it
// is what the gallery runs.
type example struct {
	Name, Note string
	Markup     string
	Data       func(*i18n.Locale) any
	Pose       string // "hover .btn": the state to hold, and what holds it
	Bare       bool   // the markup says nothing that is worth copying
	Held       bool   // keeps what floats over a page inside its box
}

type partGroup struct {
	Name  string
	Parts []part
}

// Wide parts need the room of a page, so the overview shows them from further away.
func (p part) Wide() bool { return !p.Small && p.Group != "Controls" }

func gallery() []partGroup {
	var out []partGroup
	for _, p := range slices.Concat(galleryBasics(), galleryControls(), galleryThings(), galleryContent(), galleryData(), galleryRuns(), galleryBoards()) {
		if len(out) == 0 || out[len(out)-1].Name != p.Group {
			out = append(out, partGroup{Name: p.Group})
		}
		last := &out[len(out)-1]
		last.Parts = append(last.Parts, p)
	}
	return out
}

func findPart(id string) *part {
	for _, group := range gallery() {
		for i := range group.Parts {
			if group.Parts[i].ID == id {
				return &group.Parts[i]
			}
		}
	}
	return nil
}

// data names several values for one example.
type data map[string]any

// always is data that is the same in every language.
func always(v any) func(*i18n.Locale) any {
	return func(*i18n.Locale) any { return v }
}

// --- drawing an example ---------------------------------------------------------

// everyTheme draws each example once per theme.
const everyTheme = "every"

var galleryTree = sync.OnceValues(func() (*template.Template, error) {
	all, err := loadViews()
	if err != nil {
		return nil, err
	}
	return all["gallery"], nil
})

// artist draws examples in one language and shape. Its tree holds all of them,
// because a template that has run takes no new ones.
type artist struct {
	tree *template.Template
	lang *i18n.Locale
}

type artistKey struct{ lang, shape string }

var artists sync.Map // artistKey to *artist

func newArtist(l *i18n.Locale, shape string) (*artist, error) {
	key := artistKey{l.Tag, shape}
	if a, ok := artists.Load(key); ok {
		return a.(*artist), nil
	}
	tree, err := galleryTree()
	if err != nil {
		return nil, err
	}
	own, err := tree.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone the gallery: %w", err)
	}
	a := &artist{own.Funcs(templateFuncs(l, shape == shapeRound)), l}
	for _, group := range gallery() {
		for _, p := range group.Parts {
			for i, e := range p.Examples {
				if _, err := own.New(exampleName(p.ID, i)).Parse(e.Markup); err != nil {
					return nil, fmt.Errorf("parse %q of %s: %w", e.Name, p.ID, err)
				}
			}
		}
	}
	artists.Store(key, a)
	return a, nil
}

func exampleName(id string, i int) string { return id + "/" + strconv.Itoa(i+1) }

// draw gives the i-th example of p, and its data.
func (a *artist) draw(p *part, i int) (template.HTML, any, error) {
	e := p.Examples[i]
	var with any
	if e.Data != nil {
		with = e.Data(a.lang)
	}
	var out bytes.Buffer
	if err := a.tree.ExecuteTemplate(&out, exampleName(p.ID, i), with); err != nil {
		return "", nil, fmt.Errorf("draw %q of %s: %w", e.Name, p.ID, err)
	}
	return template.HTML(out.String()), with, nil
}

// ownIDs keeps the names of one drawing apart from the others on its page. A
// quote in a text is escaped, so only attributes match.
var ownIDs = regexp.MustCompile(` (id|name|for|popovertarget|aria-controls|aria-labelledby|aria-describedby|data-find-in|data-fold)="(#?)`)

func separate(html template.HTML, prefix string) template.HTML {
	return template.HTML(ownIDs.ReplaceAllString(string(html), ` $1="${2}`+prefix+`-`))
}

// --- the page --------------------------------------------------------------------

type drawing struct {
	Theme, Label string
	HTML         template.HTML
}

type shownExample struct {
	example
	ID       string
	Drawings []drawing
	Code     string // the data, as Go writes it
}

type galleryPage struct {
	Groups   []partGroup
	Part     *part
	Examples []shownExample
	Tiles    map[string]template.HTML // the first example of each part, on the overview

	Theme  string
	Themes []ThemeMeta
	Langs  []*i18n.Locale
	Shapes []choice
	Widths []choice
	Width  string
	Shape  string
	Lang   string
	Frame  string // where the examples are drawn in a window of their own
	Bare   bool   // is that window
	Query  string
}

var galleryWidths = []string{"", "1024", "768", "390", "320"}

type lookKey struct{}

// handleGallery serves /design and /design/<part>. The look in the address only
// counts for that page and is saved nowhere.
func (p *Panel) handleGallery(w http.ResponseWriter, r *http.Request) {
	q, seen := r.URL.Query(), p.currentLook(r)
	if validTheme(q.Get("theme")) {
		seen.Theme = q.Get("theme")
	}
	if validShape(q.Get("shape")) {
		seen.Shape = q.Get("shape")
	}
	if l := p.findLanguage(q.Get("lang")); l != nil {
		r = withLanguage(r, l)
	}
	l := langOf(r)
	seen.Lang = l.Tag
	r = r.WithContext(context.WithValue(r.Context(), lookKey{}, seen))

	id, bare := strings.CutPrefix(strings.Trim(strings.TrimPrefix(r.URL.Path, "/design"), "/"), "window/")
	page := galleryPage{
		Groups: gallery(), Part: findPart(id), Themes: Themes, Langs: append(slices.Clone(i18n.All), i18n.Pseudo),
		Theme: seen.Theme, Shape: seen.Shape, Lang: l.Tag, Bare: bare,
	}
	if (page.Part == nil && id != "") || (bare && page.Part == nil) {
		p.missing(w, r)
		return
	}
	if q.Get("theme") == everyTheme {
		page.Theme = everyTheme
	}
	if slices.Contains(galleryWidths, q.Get("width")) {
		page.Width = q.Get("width")
	}
	page.links(l, id, q)
	draw, err := newArtist(l, seen.Shape)
	if err == nil {
		err = page.drawWith(draw)
	}
	if err != nil {
		p.answer(w, r, http.StatusInternalServerError, trouble{Title: "The gallery did not draw", Text: "An example has an error.", Reason: err.Error(), URL: "/design", Action: "Go to the overview"})
		return
	}
	title := "Design"
	if page.Part != nil {
		title = page.Part.Name
	}
	if bare {
		// Made-up data only, so the panel may frame this one address.
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	}
	p.render(w, r, "gallery", map[string]any{"Title": title, "Nav": "design", "CSRF": p.csrfFromRequest(r), "Gallery": page})
}

// links builds the switches. Each keeps what the others say.
func (g *galleryPage) links(l *i18n.Locale, id string, q url.Values) {
	keep := url.Values{}
	for _, name := range []string{"theme", "shape", "lang", "width"} {
		if q.Get(name) != "" {
			keep.Set(name, q.Get(name))
		}
	}
	path := "/design"
	if id != "" {
		path += "/" + id
	}
	for _, s := range Shapes {
		g.Shapes = append(g.Shapes, choice{Label: l.T(s.Label), URL: withQuery(path, keep, "shape", s.ID), Current: s.ID == g.Shape})
	}
	for _, width := range galleryWidths {
		g.Widths = append(g.Widths, choice{Label: cmp.Or(width, "Full"), URL: withQuery(path, keep, "width", width), Current: width == g.Width})
	}
	if g.Width != "" && id != "" && !g.Bare {
		g.Frame = withQuery("/design/window/"+id, keep, "width", "")
	}
	if len(keep) > 0 {
		g.Query = "?" + keep.Encode()
	}
}

func (g *galleryPage) drawWith(a *artist) error {
	if g.Part == nil {
		g.Tiles = map[string]template.HTML{}
		for _, group := range g.Groups {
			for i := range group.Parts {
				p := &group.Parts[i]
				html, _, err := a.draw(p, 0)
				if err != nil {
					return err
				}
				g.Tiles[p.ID] = separate(html, p.ID)
			}
		}
		return nil
	}
	if g.Frame != "" {
		return nil
	}
	for i, e := range g.Part.Examples {
		html, with, err := a.draw(g.Part, i)
		if err != nil {
			return err
		}
		shown := shownExample{example: e, ID: "e" + strconv.Itoa(i+1)}
		if with != nil {
			shown.Code = goValue(with)
		}
		if g.Theme != everyTheme {
			shown.Drawings = []drawing{{HTML: separate(html, shown.ID)}}
		} else {
			for _, t := range Themes {
				if t.ID != "system" {
					shown.Drawings = append(shown.Drawings, drawing{t.ID, a.lang.T(t.Label), separate(html, shown.ID+"-"+t.ID)})
				}
			}
		}
		g.Examples = append(g.Examples, shown)
	}
	return nil
}

// --- the data of an example ---------------------------------------------------------

const goRows = 2 // of a list are enough to see its shape

// goValue writes v the way Go code does, without what is empty.
func goValue(v any) string {
	var b strings.Builder
	writeGo(&b, reflect.ValueOf(v), "")
	return b.String()
}

func writeGo(b *strings.Builder, v reflect.Value, in string) {
	deeper := in + "  "
	name := strings.NewReplacer("panel.", "", "interface {}", "any").Replace(v.Type().String())
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		if v.Kind() == reflect.Pointer {
			b.WriteString("&")
		}
		writeGo(b, v.Elem(), in)
	case reflect.String:
		text := v.String()
		if r := []rune(text); len(r) > 90 {
			text = string(r[:90]) + "…"
		}
		b.WriteString(strconv.Quote(text))
	case reflect.Slice:
		fmt.Fprintf(b, "%s{\n", name)
		for i := range min(v.Len(), goRows) {
			b.WriteString(deeper)
			writeGo(b, v.Index(i), deeper)
			b.WriteString(",\n")
		}
		if more := v.Len() - goRows; more > 0 {
			fmt.Fprintf(b, "%s// and %d more\n", deeper, more)
		}
		b.WriteString(in + "}")
	case reflect.Map:
		fmt.Fprintf(b, "%s{\n", name)
		keys := v.MapKeys()
		slices.SortFunc(keys, func(x, y reflect.Value) int { return strings.Compare(x.String(), y.String()) })
		for _, key := range keys {
			fmt.Fprintf(b, "%s%q: ", deeper, key.String())
			writeGo(b, v.MapIndex(key), deeper)
			b.WriteString(",\n")
		}
		b.WriteString(in + "}")
	case reflect.Struct:
		var fields []string
		for i := range v.NumField() {
			if f := v.Type().Field(i); (f.IsExported() || f.Anonymous) && !v.Field(i).IsZero() {
				var one strings.Builder
				writeGo(&one, v.Field(i), deeper)
				fields = append(fields, f.Name+": "+one.String())
			}
		}
		if line := strings.Join(fields, ", "); len(line) < 90 && !strings.Contains(line, "\n") {
			fmt.Fprintf(b, "%s{%s}", name, line)
			return
		}
		fmt.Fprintf(b, "%s{\n%s%s,\n%s}", name, deeper, strings.Join(fields, ",\n"+deeper), in)
	default:
		fmt.Fprintf(b, "%v", v)
	}
}

// Current is the part whose page this is.
func (g galleryPage) Current() string {
	if g.Part == nil {
		return ""
	}
	return g.Part.ID
}
