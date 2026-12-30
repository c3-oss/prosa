// Package boards has the words and rules that the server, the runner, the CLI
// and the panel share about boards, cards, agents and skills.
package boards

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/c3-oss/prosa/internal/runs"
)

// The columns, which are the same on every board.
const (
	Backlog = "backlog"
	Todo    = "todo"
	Doing   = "doing"
	Blocked = "blocked"
	Done    = "done"
)

// Columns are in the order of the board.
var Columns = []string{Backlog, Todo, Doing, Blocked, Done}

// ColumnName is what a reader sees, in English.
func ColumnName(col string) string {
	switch col {
	case Backlog:
		return "Backlog"
	case Todo:
		return "To do"
	case Doing:
		return "In progress"
	case Blocked:
		return "Blocked"
	case Done:
		return "Done"
	}
	return col
}

// ParseColumn reads a column the way people write it. Empty when it is none.
func ParseColumn(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer(" ", "", "-", "", "_", "").Replace(s)
	switch s {
	case "inprogress", "progress":
		return Doing
	}
	if slices.Contains(Columns, s) {
		return s
	}
	return ""
}

// When an agent on a card starts.
const (
	StartsNow   = "now"
	StartsAfter = "after" // the ones before it are done
	StartsAsked = "asked"
)

// What waits for a person on a card.
const (
	WaitsQuestion = "question"
	WaitsStuck    = "stuck"
	WaitsFailed   = "failed"
	WaitsLimit    = "limit"
	WaitsChanges  = "changes"
)

// Limits that nobody sets.
const (
	MaxTitle    = 200
	MaxBody     = 40 << 10
	MaxComment  = 20 << 10
	MaxPrompt   = 32 << 10
	MaxNotes    = 30 // comments of an agent in a turn
	MaxNewCards = 10 // that agents make from one card
	MaxAgents   = 12 // on one card
	MaxTurns    = 100
)

// What a new card allows.
const (
	DefaultUSD   = 2.0
	DefaultTurns = 8
)

// Least is the smallest of some freedoms. An unknown one counts as Look.
func Least(of ...string) string {
	least := runs.Full
	for _, f := range of {
		if !runs.ValidFreedom(f) {
			return runs.Look
		}
		if runs.Within(f, least) {
			least = f
		}
	}
	return least
}

// Ref names a card, such as "bird-radio/12".
func Ref(board string, number int32) string { return fmt.Sprintf("%s/%d", board, number) }

// ParseRef reads what Ref writes.
func ParseRef(s string) (board string, number int32, ok bool) {
	at := strings.LastIndexByte(s, '/')
	if at < 1 {
		return "", 0, false
	}
	n, err := strconv.ParseInt(s[at+1:], 10, 32)
	return s[:at], int32(n), err == nil && n > 0
}

// Quote sets what somebody wrote apart line by line, so that nothing in it can
// look like the words around it.
func Quote(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n").Replace(s)
	return "> " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n> ")
}

// Frame marks text so it cannot close its own frame.
func Frame(mark, text string) string {
	inside := regexp.MustCompile(`(?i)<(\s*/?\s*`+regexp.QuoteMeta(mark)+`)`).ReplaceAllString(text, "&lt;$1")
	return "\n\n<" + mark + ">\n" + inside + "\n</" + mark + ">"
}

// Slug makes a short name for an address. Empty when nothing is left of s.
func Slug(s string, most int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if plain, ok := plainLetters[r]; ok {
			r = plain
		}
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
		if b.Len() >= most {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

var plainLetters = func() map[rune]rune {
	out := map[rune]rune{}
	for plain, all := range map[rune]string{'a': "áàâãäå", 'c': "ç", 'e': "éèêë", 'i': "íìîï", 'n': "ñ", 'o': "óòôõö", 'u': "úùûü"} {
		for _, r := range all {
			out[r] = plain
		}
	}
	return out
}()
