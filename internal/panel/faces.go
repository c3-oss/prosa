package panel

import (
	"hash/fnv"
	"html/template"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/c3-oss/prosa/internal/panel/templates"
)

// face says who an avatar stands for. Kind is "person", "team", "org" or "agent".
// Runs is the agent behind one with a name of its own. Drawn is one with a face, from
// faceOf.
type face struct {
	Kind, Name, Runs string
	Drawn            template.HTML
}

// avatar draws a face in a color made from its name. The rest is a size,
// "is-small" or "is-large", or what an agent runs on. "icon" is for things without a
// face, and takes the name of the drawing.
func avatar(kind, name string, rest ...string) template.HTML {
	class, runs := "avatar is-"+kind, ""
	for _, one := range rest {
		if strings.HasPrefix(one, "is-") {
			class += " " + one
		} else {
			runs = one
		}
	}
	letters := initials(name)
	if kind != "person" {
		letters = firstLetter(letters)
	}
	color, inside := nameColor(name), template.HTML(template.HTMLEscapeString(letters))
	switch {
	case kind == "icon":
		color, inside = "is-plain", icon(name)
	case kind == "team":
		inside = icon("people")
	case kind == "agent" && runs == "":
		color, inside = "is-plain", agentMark(name)
	case kind == "agent":
		inside += `<span class="avatar-runs">` + agentMark(runs) + `</span>`
	}
	return `<span class="` + template.HTML(template.HTMLEscapeString(class+" "+color)) + `" aria-hidden="true">` + inside + `</span>`
}

// nameColor is one of the eight colors of charts, always the same for a name.
func nameColor(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(name))))
	return "s" + strconv.Itoa(int((h.Sum32()>>16)%8)+1)
}

// initials are the first letters of the first and the last word. Of an address
// only what is before the @ counts.
func initials(name string) string {
	name, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(name), "@"), "@")
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	switch len(words) {
	case 0:
		return "?"
	case 1:
		return firstLetter(words[0])
	}
	return firstLetter(words[0]) + firstLetter(words[len(words)-1])
}

func firstLetter(word string) string {
	for _, r := range word {
		return strings.ToUpper(string(r))
	}
	return ""
}

// faces is a stack of avatars. More counts those that it has no room for.
type faces struct {
	Shown []face
	More  int
	Names string
}

// newFaces shows up to most faces. Label says what they are together.
func newFaces(label string, all []face, most int) faces {
	if len(all) == most+1 {
		most++ // "+1" takes the room of the one it hides
	}
	out := faces{Shown: all[:min(most, len(all))]}
	out.More = len(all) - len(out.Shown)
	names := make([]string, 0, len(all))
	for _, f := range all {
		names = append(names, f.Name)
	}
	out.Names = label + ": " + strings.Join(names, ", ")
	return out
}

// icons are the small drawings of icons.html by name.
var icons = sync.OnceValue(func() map[string]template.HTML {
	text, _ := fs.ReadFile(templates.FS, "icons.html")
	out := map[string]template.HTML{}
	for _, m := range regexp.MustCompile(`{{define "i-([a-z]+)"}}(.*?){{end}}`).FindAllStringSubmatch(string(text), -1) {
		out[m[1]] = template.HTML(m[2])
	}
	return out
})

// icon is {{template "i-…"}} for a name that comes from Go.
func icon(name string) template.HTML { return icons()[name] }
