// Package i18n has the words, numbers and dates of each language prosa speaks.
//
// The English text is the key of a message. docs/panel/languages.md describes
// how messages are written and how to add a language.
package i18n

import (
	"fmt"
	"html/template"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Locale is one language with its formats.
type Locale struct {
	Tag  string // BCP 47, as in <html lang>
	Name string // in the language itself

	// Plural picks the form of a message for a number: 0 is the first one. The
	// last form stands in for those that a message leaves out.
	Plural func(n float64, compact bool) int
	Forms  int

	Numbers  Numbers
	Dates    Dates
	Lengths  Lengths
	FirstDay time.Weekday

	// Join writes the word between the last two items of a list.
	Join func(next string) string

	// Ordinal writes the place in a ranking: "3rd".
	Ordinal func(n int) string

	// Letters are those that come after another one in the alphabet, written
	// as that letter and a mark: "ñ" is "n~".
	Letters map[string]string

	Words map[string]string
	swaps map[string]string
}

// Swapping returns the language with some messages in the place of others.
func (l *Locale) Swapping(swaps map[string]string) *Locale {
	one := *l
	one.swaps = swaps
	return &one
}

// English is the language of the keys and the default.
var English = enUS

// All lists the languages people can choose, in the order they are shown.
var All = []*Locale{enUS, ptBR, esES}

// Find returns the language of a tag, or nil.
func Find(tag string) *Locale {
	for _, l := range All {
		if l.Tag == tag {
			return l
		}
	}
	if tag == Pseudo.Tag {
		return Pseudo
	}
	return nil
}

// Match picks the language for an Accept-Language header. A region that prosa
// does not speak gets its language, so pt-PT reads pt-BR.
func Match(header string) *Locale {
	best, weight := English, 0.0
	for _, part := range strings.Split(header, ",") {
		tag, params, _ := strings.Cut(strings.ToLower(strings.Join(strings.Fields(part), "")), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(params, "q="); ok {
			q, _ = strconv.ParseFloat(v, 64)
		}
		if q <= weight {
			continue
		}
		if l := nearest(tag); l != nil {
			best, weight = l, q
		}
	}
	return best
}

func nearest(tag string) *Locale {
	language, _, _ := strings.Cut(strings.ToLower(tag), "-")
	var same *Locale
	for _, l := range All {
		if strings.EqualFold(l.Tag, tag) {
			return l
		}
		if own, _, _ := strings.Cut(strings.ToLower(l.Tag), "-"); own == language && same == nil {
			same = l
		}
	}
	return same
}

// Num is a number as it is written, with the plural form it asks for.
type Num struct {
	Text string
	form int
}

func (n Num) String() string { return n.Text }

// T writes a message. args are names and values for its placeholders:
//
//	l.T("Page {page} of {pages}", "page", 2, "pages", 9)
func (l *Locale) T(msg string, args ...any) string {
	return l.fill(l.word(msg), args, plain)
}

// N writes a message that depends on a number, with a form for one and a form
// for more. {n} is the number:
//
//	l.N(3, "{n} session|{n} sessions")
func (l *Locale) N(n any, msg string, args ...any) string {
	form, args := l.form(n, msg, args)
	return l.fill(form, args, plain)
}

// Rich writes a message with markup: *strong*, `code` and [a link]({url}), where
// {url} is a placeholder like any other. Values never add markup.
func (l *Locale) Rich(msg string, args ...any) template.HTML {
	return template.HTML(l.fill(l.word(msg), args, markup)) //nolint:gosec // fill escapes text and values
}

// RichN is N with the markup of Rich.
func (l *Locale) RichN(n any, msg string, args ...any) template.HTML {
	form, args := l.form(n, msg, args)
	return template.HTML(l.fill(form, args, markup)) //nolint:gosec // fill escapes text and values
}

// Msg marks a message that T gets later, or N when it has a bar, for the tests
// that look for them.
func Msg(msg string) string { return msg }

// word is the message in this language, or in English while it has none.
func (l *Locale) word(msg string) string {
	if other, ok := l.swaps[msg]; ok {
		msg = other
	}
	if out, ok := l.Words[msg]; ok {
		return out
	}
	if l.Tag == Pseudo.Tag {
		return stretch(Plain(msg))
	}
	return Plain(msg)
}

// Message is a message with its placeholders and forms, for the scripts.
func (l *Locale) Message(msg string) string { return l.word(msg) }

// Plain is a key without its note to the translator.
func Plain(msg string) string {
	text, _, _ := strings.Cut(msg, " // ")
	return text
}

func (l *Locale) form(n any, msg string, args []any) (string, []any) {
	num, ok := n.(Num)
	if !ok {
		num = l.Count(reflect.ValueOf(n).Int())
	}
	forms := strings.Split(l.word(msg), "|")
	return forms[min(num.form, len(forms)-1)], append([]any{"n", num}, args...)
}

type style int

const (
	plain style = iota
	markup
)

// fill puts the values in a message and turns its markup into HTML.
func (l *Locale) fill(msg string, args []any, s style) string {
	if s == plain && !strings.Contains(msg, "{") {
		return msg
	}
	esc := func(text string) string {
		if s == plain {
			return text
		}
		return template.HTMLEscapeString(text)
	}
	value := func(name string) string {
		for i := 0; i+1 < len(args); i += 2 {
			if args[i] == name {
				return l.value(args[i+1])
			}
		}
		return "{" + name + "}"
	}
	var out strings.Builder
	open := map[string]bool{}
	toggle := func(tag string) {
		if open[tag] {
			out.WriteString("</" + tag + ">")
		} else {
			out.WriteString("<" + tag + ">")
		}
		open[tag] = !open[tag]
	}
	for msg != "" {
		stop := "{"
		if s == markup {
			stop = "{*`["
		}
		i := strings.IndexAny(msg, stop)
		if i < 0 {
			out.WriteString(esc(msg))
			break
		}
		out.WriteString(esc(msg[:i]))
		mark, rest := msg[i], msg[i+1:]
		switch mark {
		case '*':
			toggle("b")
		case '`':
			toggle("code")
		case '[':
			if text, tail, ok := strings.Cut(rest, "]({"); ok {
				if name, after, ok := strings.Cut(tail, "})"); ok {
					out.WriteString(`<a href="` + esc(address(value(name))) + `">` + l.fill(text, args, s) + "</a>")
					rest = after
				}
			}
		default:
			name, after, ok := strings.Cut(rest, "}")
			if !ok {
				out.WriteString(esc(msg[i:]))
				return out.String()
			}
			out.WriteString(esc(value(name)))
			rest = after
		}
		msg = rest
	}
	return out.String()
}

// address lets a link lead inside prosa or to a web page, and nowhere else.
func address(to string) string {
	if strings.HasPrefix(to, "/") || strings.HasPrefix(to, "?") || strings.HasPrefix(to, "#") || strings.HasPrefix(to, "https://") {
		return to
	}
	return "#"
}

func (l *Locale) value(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case template.HTML:
		return string(v)
	case Num:
		return v.Text
	}
	if n := reflect.ValueOf(v); n.CanInt() {
		return l.Int(n.Int())
	}
	return fmt.Sprint(v)
}
