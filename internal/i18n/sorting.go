package i18n

import (
	"cmp"
	"strings"
	"unicode"
)

// bare has the letter below each accented one, and its mark.
var bare = map[rune]string{}

func init() {
	for letter, accented := range map[string]string{
		"a": "áàâãäåāă", "c": "çćč", "e": "éèêëēė", "i": "íìîïī", "n": "ñń", "o": "óòôõöøō", "s": "šś", "u": "úùûüū", "y": "ýÿ", "z": "žźż",
	} {
		for _, r := range accented {
			bare[r] = letter
		}
	}
	bare['ß'], bare['æ'], bare['œ'] = "ss", "ae", "oe"
}

// Compare orders names the way a reader looks them up: accents and capitals
// only decide between names that are the same without them.
func (l *Locale) Compare(a, b string) int {
	return cmp.Or(strings.Compare(l.key(a), l.key(b)), strings.Compare(strings.ToLower(a), strings.ToLower(b)), strings.Compare(a, b))
}

// whole joins the letters that a language sorts on their own with a mark that
// follows them. Some systems write it apart in the names of files.
var whole = strings.NewReplacer("n\u0303", "ñ")

func (l *Locale) key(s string) string {
	var out strings.Builder
	for _, r := range whole.Replace(strings.ToLower(s)) {
		if own, ok := l.Letters[string(r)]; ok {
			out.WriteString(own)
		} else if letter, ok := bare[r]; ok {
			out.WriteString(letter)
		} else if !unicode.Is(unicode.Mn, r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}
