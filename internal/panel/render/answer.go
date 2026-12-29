package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	answerValues = 4000 // a larger document is data, not an answer
	answerLevels = 32
	answerDepth  = 5 // deeper than this, JSON says it better
	shortValue   = 72
	cardsAtOnce  = 20
)

type (
	member struct {
		key   string
		value any
	}
	object []member // in the order it was written
)

// Answer renders what an agent wrote. A message that is one JSON document
// becomes fields, lists and cards, and its source comes back indented. All
// else is Markdown.
func Answer(l *i18n.Locale, s string) (template.HTML, string) {
	doc := strings.TrimSpace(s)
	if m := fenced.FindStringSubmatch(doc); m != nil {
		doc = strings.TrimSpace(m[1])
	}
	v, ok := readAnswer(doc)
	if !ok {
		return Markdown(s), ""
	}
	var source bytes.Buffer
	if err := json.Indent(&source, []byte(doc), "", "  "); err != nil {
		return Markdown(s), ""
	}
	w := answerWriter{l: l}
	w.value(v, 1)
	return template.HTML(`<div class="answer">` + w.String() + `</div>`), source.String()
}

var fenced = regexp.MustCompile("(?s)^```(?:json|JSON)?[ \t]*\r?\n(.*)\n\\s*```$")

// readAnswer reads an object with fields or a list of them.
func readAnswer(s string) (any, bool) {
	if s == "" || s[0] != '{' && s[0] != '[' || !json.Valid([]byte(s)) {
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	left := answerValues
	v := readValue(dec, &left, answerLevels)
	if left < 0 {
		return nil, false
	}
	switch v := v.(type) {
	case object:
		return v, len(v) > 0
	case []any:
		return v, len(v) > 0 && !slices.ContainsFunc(v, func(one any) bool { _, ok := one.(object); return !ok })
	}
	return nil, false
}

// readValue reads one value of a valid document without its null and blank ones.
// It stops, with left below 0, after that many values or levels.
func readValue(dec *json.Decoder, left *int, levels int) any {
	if *left--; *left < 0 {
		return nil
	}
	tok, err := dec.Token()
	if err != nil {
		*left = -1
		return nil
	}
	if _, nests := tok.(json.Delim); nests && levels == 0 {
		*left = -1
		return nil
	}
	switch tok {
	case json.Delim('{'):
		out := object{}
		for *left >= 0 && dec.More() {
			key, _ := dec.Token()
			name, _ := key.(string)
			if v := readValue(dec, left, levels-1); !isBlank(v) {
				out = append(out, member{name, v})
			}
		}
		_, _ = dec.Token()
		return out
	case json.Delim('['):
		out := []any{}
		for *left >= 0 && dec.More() {
			if v := readValue(dec, left, levels-1); !isBlank(v) {
				out = append(out, v)
			}
		}
		_, _ = dec.Token()
		return out
	}
	return tok
}

func isBlank(v any) bool {
	s, isText := v.(string)
	return v == nil || isText && strings.TrimSpace(s) == ""
}

// These fields say how something stands, so their short values lead as a tag.
var standingKeys = []string{"verdict", "outcome", "decision", "status", "state", "severity", "priority"}

var (
	nameKeys = []string{"id", "title", "name", "claim"}
	fileKeys = []string{"file", "path", "file_path", "filename"}
	lineKeys = []string{"line", "line_number", "start_line", "line_start"}
)

var badValue = regexp.MustCompile(`(?i)^(fail(ed|ure)?|error|errored|reject(ed)?|den(y|ied)|block(ed|er|ing)?|critical|high|major|severe|p0|p1|(request[-_ ]changes)|(changes[-_ ]requested)|no[-_ ]?go|not[-_ ]ready|unsafe)$`)

type answerWriter struct {
	strings.Builder
	l *i18n.Locale
}

func (w *answerWriter) value(v any, depth int) {
	if depth > answerDepth {
		w.source(v)
		return
	}
	switch v := v.(type) {
	case object:
		w.object(v, depth)
	case []any:
		w.list(v, depth)
	case string:
		w.WriteString(string(Markdown(v)))
	default:
		w.WriteString("<p>" + w.short(v) + "</p>")
	}
}

func (w *answerWriter) object(o object, depth int) {
	o = w.head(o)
	for len(o) > 0 {
		facts := 0
		for facts < len(o) && isShort(o[facts].value) {
			facts++
		}
		if facts > 0 {
			w.facts(o[:facts])
			o = o[facts:]
			continue
		}
		w.field(o[0], depth)
		o = o[1:]
	}
}

// head writes how a thing stands, its name and its place in one line, and
// returns the other fields.
func (w *answerWriter) head(o object) object {
	var tags, names, rest object
	file, line := member{}, member{}
	hasFile := slices.ContainsFunc(o, isFile)
	for _, m := range o {
		key := strings.ToLower(m.key)
		switch {
		case !isShort(m.value):
			rest = append(rest, m)
		case slices.Contains(standingKeys, key) && len([]rune(plain(m.value))) <= 32:
			tags = append(tags, m)
		case slices.Contains(nameKeys, key):
			names = append(names, m)
		case file.key == "" && isFile(m):
			file = m
		case hasFile && line.key == "" && slices.Contains(lineKeys, key):
			line = m
		default:
			rest = append(rest, m)
		}
	}
	if len(tags)+len(names) == 0 && file.key == "" {
		return rest
	}
	w.WriteString(`<p class="answer-head">`)
	for _, m := range tags {
		bad, text := "", plain(m.value)
		if badValue.MatchString(text) {
			bad = " is-bad"
		}
		fmt.Fprintf(w, `<span class="tag%s" title="%s">%s</span> `, bad, html.EscapeString(label(m.key)), html.EscapeString(strings.ReplaceAll(text, "_", " ")))
	}
	for _, m := range names {
		fmt.Fprintf(w, `<b>%s</b> `, w.short(m.value))
	}
	if file.key != "" {
		at := plain(file.value)
		if line.key != "" {
			at += ":" + plain(line.value)
		}
		fmt.Fprintf(w, `<code>%s</code>`, html.EscapeString(at))
	}
	w.WriteString("</p>")
	return rest
}

func isFile(m member) bool {
	_, isText := m.value.(string)
	return isText && isShort(m.value) && slices.Contains(fileKeys, strings.ToLower(m.key))
}

func (w *answerWriter) facts(facts []member) {
	w.WriteString(`<dl class="answer-facts">`)
	for _, m := range facts {
		fmt.Fprintf(w, `<div><dt>%s</dt><dd>%s</dd></div>`, html.EscapeString(label(m.key)), w.short(m.value))
	}
	w.WriteString(`</dl>`)
}

func (w *answerWriter) field(m member, depth int) {
	w.WriteString(`<section><h4>` + html.EscapeString(label(m.key)) + `</h4>`)
	w.value(m.value, depth+1)
	w.WriteString(`</section>`)
}

func (w *answerWriter) list(items []any, depth int) {
	if !slices.ContainsFunc(items, func(v any) bool { _, ok := v.(object); return ok }) {
		w.WriteString(`<ul>`)
		for _, v := range items {
			w.WriteString(`<li>`)
			if isShort(v) {
				w.WriteString(w.short(v))
			} else {
				w.value(v, depth+1)
			}
			w.WriteString(`</li>`)
		}
		w.WriteString(`</ul>`)
		return
	}
	fmt.Fprintf(w, `<ol class="answer-cards" data-more="%d">`, cardsAtOnce)
	for _, v := range items {
		w.WriteString(`<li>`)
		w.value(v, depth+1)
		w.WriteString(`</li>`)
	}
	w.WriteString(`</ol>`)
}

func (w *answerWriter) source(v any) {
	w.WriteString(`<pre><code>` + html.EscapeString(string(encode(v))) + `</code></pre>`)
}

// short writes a value that fits in a line.
func (w *answerWriter) short(v any) string {
	switch v := v.(type) {
	case bool:
		if v {
			return html.EscapeString(w.l.T("yes // the value of a field"))
		}
		return html.EscapeString(w.l.T("no // the value of a field"))
	case string:
		return inline(v)
	case []any:
		if len(v) > 0 {
			words := make([]string, len(v))
			for i, one := range v {
				words[i] = w.short(one)
			}
			return strings.Join(words, ", ")
		}
		return html.EscapeString(w.l.T("none // the value of a field without entries"))
	case object:
		return html.EscapeString(w.l.T("none // the value of a field without entries"))
	}
	return html.EscapeString(plain(v))
}

// isShort tells whether a value needs no more than a line.
func isShort(v any) bool {
	switch v := v.(type) {
	case string:
		return len([]rune(v)) <= shortValue && !strings.Contains(strings.TrimSpace(v), "\n")
	case object:
		return len(v) == 0
	case []any:
		return fitsInLine(v)
	}
	return true
}

// fitsInLine tells whether a list reads well as "a, b, c".
func fitsInLine(items []any) bool {
	size := 0
	for _, v := range items {
		text := plain(v)
		switch v := v.(type) {
		case object, []any:
			return false
		case string:
			if strings.ContainsAny(v, ",\n") {
				return false
			}
		}
		size += len([]rune(text)) + 2
	}
	return size <= shortValue
}

// inline renders one line of Markdown without its paragraph.
func inline(s string) string {
	s = strings.TrimSpace(s)
	out := strings.TrimSpace(string(Markdown(s)))
	if inner, ok := strings.CutPrefix(out, "<p>"); ok {
		if inner, ok = strings.CutSuffix(inner, "</p>"); ok && !strings.Contains(inner, "<p>") {
			return inner
		}
	}
	return html.EscapeString(s) // a line such as "# 5" is no heading here
}

func plain(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return fmt.Sprint(v)
}

var fieldName = regexp.MustCompile(`^[a-z][A-Za-z0-9]*(_[A-Za-z0-9]+)*$`)

// label writes risk_level and riskLevel as "Risk level". Other keys, such as
// the name of a file, stay as they are.
func label(key string) string {
	if !fieldName.MatchString(key) {
		return key
	}
	var out []rune
	word := []rune(key)
	for i, r := range word {
		switch {
		case r == '_':
			out = append(out, ' ')
		case i > 0 && unicode.IsUpper(r) && unicode.IsLower(word[i-1]):
			if i+1 < len(word) && unicode.IsLower(word[i+1]) {
				r = unicode.ToLower(r)
			}
			out = append(out, ' ', r)
		default:
			out = append(out, r)
		}
	}
	out[0] = unicode.ToUpper(out[0])
	return string(out)
}

// encode writes a value back as JSON, in its own order.
func encode(v any) []byte {
	var buf bytes.Buffer
	var write func(v any)
	write = func(v any) {
		switch v := v.(type) {
		case object:
			buf.WriteByte('{')
			for i, m := range v {
				if i > 0 {
					buf.WriteByte(',')
				}
				write(m.key)
				buf.WriteByte(':')
				write(m.value)
			}
			buf.WriteByte('}')
		case []any:
			buf.WriteByte('[')
			for i, one := range v {
				if i > 0 {
					buf.WriteByte(',')
				}
				write(one)
			}
			buf.WriteByte(']')
		default:
			b, _ := json.Marshal(v)
			buf.Write(b)
		}
	}
	write(v)
	var out bytes.Buffer
	if json.Indent(&out, buf.Bytes(), "", "  ") != nil {
		return buf.Bytes()
	}
	return out.Bytes()
}
