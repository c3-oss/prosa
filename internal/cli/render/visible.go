package render

import (
	"strings"

	"github.com/c3-oss/prosa/pkg/session"
)

// Visible replaces control characters with signs, so that text from a session cannot
// steer the terminal. Line breaks and tabs stay.
func Visible(s string) string {
	var b strings.Builder
	for _, r := range strings.ReplaceAll(s, "\r\n", "\n") {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r < 0x20:
			b.WriteRune('␀' + r)
		case r == 0x7f:
			b.WriteRune('␡')
		case r >= 0x80 && r <= 0x9f:
			// A C1 control is short for ESC and the character 0x40 below it.
			b.WriteRune('␛')
			b.WriteRune(r - 0x40)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// visibleSession makes the texts of s safe to print. FirstPrompt is left to the caller,
// because the views treat its line breaks differently.
func visibleSession(s session.Session) session.Session {
	for _, text := range []*string{&s.ID, &s.Agent, &s.DeviceID, &s.RawPath} {
		*text = Visible(*text)
	}
	for _, text := range []**string{&s.ProjectPath, &s.ProjectRemote, &s.ProjectMarker, &s.Model} {
		if *text != nil {
			safe := Visible(**text)
			*text = &safe
		}
	}
	return s
}
