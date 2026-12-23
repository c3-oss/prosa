package i18n

import "strings"

// Pseudo is English with accents, a third longer and between brackets. It shows
// at a glance what was not translated and what has no room to grow. The panel
// offers it only with the dev login.
var Pseudo = pseudo()

func pseudo() *Locale {
	l := *enUS
	l.Tag, l.Name, l.Words = "en-XA", "⟦Þšéûðö one⟧", nil
	return &l
}

var accents = strings.NewReplacer(
	"a", "å", "b", "ƀ", "c", "ç", "d", "ð", "e", "é", "f", "ƒ", "g", "ĝ", "h", "ĥ", "i", "î", "j", "ĵ", "k", "ķ", "l", "ļ", "n", "ñ",
	"o", "ö", "p", "þ", "r", "ŕ", "s", "š", "t", "ţ", "u", "û", "w", "ŵ", "y", "ý", "z", "ž",
	"A", "Å", "C", "Ç", "D", "Ð", "E", "É", "I", "Î", "L", "Ļ", "N", "Ñ", "O", "Ö", "S", "Š", "T", "Ţ", "U", "Û",
)

var padding = strings.Fields("one two three four five six seven eight nine ten eleven twelve")

// stretch leaves placeholders and code as they are.
func stretch(msg string) string {
	forms := strings.Split(msg, "|")
	for i, form := range forms {
		var out strings.Builder
		for rest := form; rest != ""; {
			at := strings.IndexAny(rest, "{`")
			if at < 0 {
				out.WriteString(accents.Replace(rest))
				break
			}
			out.WriteString(accents.Replace(rest[:at]))
			end := strings.IndexByte(rest[at+1:], map[byte]byte{'{': '}', '`': '`'}[rest[at]])
			if end < 0 {
				out.WriteString(rest[at:])
				break
			}
			out.WriteString(rest[at : at+end+2])
			rest = rest[at+end+2:]
		}
		for n, word := len(form)*2/5, 0; n > 0; word++ {
			out.WriteString(" " + padding[word%len(padding)])
			n -= len(padding[word%len(padding)]) + 1
		}
		forms[i] = "⟦" + out.String() + "⟧"
	}
	return strings.Join(forms, "|")
}
