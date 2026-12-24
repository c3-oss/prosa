package panel

import (
	"fmt"
	"hash/fnv"
	"html/template"
	"strconv"
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
)

// faceColors is how many colors a face can have, one for each --chart token.
const faceColors = 8

// faceDrawing is a face on a field of 32 by 32. Its body takes the color of the
// face. The classes are the tones that go with it: face-l is light, face-d is
// dark and face-s is a paler body.
type faceDrawing struct{ id, name, svg string }

var drawings = []faceDrawing{
	{"owl", i18n.Msg("Owl"), `<path d="M5.5 4 11 7.6c3.2-1 6.8-1 10 0L26.5 4c1.3 5 2 9.5 2 15.5V32h-25V19.5C3.5 13.5 4.2 9 5.5 4Z"/><g class="face-l"><circle cx="10.7" cy="15" r="5.6"/><circle cx="21.3" cy="15" r="5.6"/></g><g class="face-d"><circle cx="11.5" cy="15" r="2.7"/><circle cx="20.5" cy="15" r="2.7"/><path d="m16 18.4 2.3 2.8L16 24.6l-2.3-3.4Z"/></g><path class="face-s" d="M9.5 32c0-3 2.5-5 6.5-5s6.5 2 6.5 5Z"/>`},
	{"fox", i18n.Msg("Fox"), `<path d="M3.5 3.5 12 9.2h8l8.5-5.7c1 5.5 1.1 10-.5 14.5C26 23 20.5 28 16 30 11.5 28 6 23 4 18c-1.6-4.5-1.5-9-.5-14.5Z"/><path class="face-l" d="M4 18c4.5-1.2 9.5 1.5 12 9 2.5-7.5 7.5-10.2 12-9-2 5-7.5 10-12 12-4.5-2-10-7-12-12Z"/><g class="face-d"><circle cx="10.8" cy="15.5" r="2"/><circle cx="21.2" cy="15.5" r="2"/><circle cx="16" cy="27.2" r="2.7"/></g>`},
	{"cat", i18n.Msg("Cat"), `<path d="M5.5 3.5 12 8.4c2.6-.6 5.4-.6 8 0l6.5-4.9c1.3 4 2 8 2 13C28.5 24 23.5 29 16 29S3.5 24 3.5 16.5c0-5 .7-9 2-13Z"/><g class="face-l"><ellipse cx="10.5" cy="16.5" rx="3.7" ry="4"/><ellipse cx="21.5" cy="16.5" rx="3.7" ry="4"/></g><g class="face-d"><ellipse cx="10.5" cy="16.5" rx="1.3" ry="3.5"/><ellipse cx="21.5" cy="16.5" rx="1.3" ry="3.5"/><path d="M14 21.5h4l-2 2.2Z"/></g><path class="face-line" d="M12.8 25c1.5.8 2.7.3 3.2-1.3.5 1.6 1.7 2.1 3.2 1.3"/>`},
	{"bear", i18n.Msg("Bear"), `<circle cx="7.5" cy="8.5" r="5"/><circle cx="24.5" cy="8.5" r="5"/><circle cx="16" cy="17.5" r="12.5"/><g class="face-s"><circle cx="7.5" cy="8.5" r="2.2"/><circle cx="24.5" cy="8.5" r="2.2"/></g><ellipse class="face-l" cx="16" cy="22.2" rx="6.5" ry="5.3"/><g class="face-d"><circle cx="10.5" cy="14.8" r="1.9"/><circle cx="21.5" cy="14.8" r="1.9"/><ellipse cx="16" cy="20.2" rx="2.9" ry="2"/></g><path class="face-line" d="M16 21v2.7m-2.5 1c1.5.9 3.5.9 5 0"/>`},
	{"frog", i18n.Msg("Frog"), `<circle cx="8.5" cy="9.5" r="6"/><circle cx="23.5" cy="9.5" r="6"/><ellipse cx="16" cy="19.5" rx="14" ry="10"/><g class="face-l"><circle cx="8.5" cy="9.3" r="4"/><circle cx="23.5" cy="9.3" r="4"/></g><g class="face-d"><circle cx="9" cy="9.5" r="2.2"/><circle cx="23" cy="9.5" r="2.2"/></g><path class="face-line" d="M7 20c4 5 14 5 18 0"/>`},
	{"rabbit", i18n.Msg("Rabbit"), `<ellipse cx="10.7" cy="9" rx="3.9" ry="8"/><ellipse cx="21.3" cy="9" rx="3.9" ry="8"/><circle cx="16" cy="21" r="10.5"/><g class="face-s"><ellipse cx="10.7" cy="8.5" rx="1.7" ry="5.3"/><ellipse cx="21.3" cy="8.5" rx="1.7" ry="5.3"/></g><path class="face-l" d="M13.6 25h4.8v3a1 1 0 0 1-1 1h-2.8a1 1 0 0 1-1-1Z"/><g class="face-d"><circle cx="11.3" cy="19.3" r="1.9"/><circle cx="20.7" cy="19.3" r="1.9"/><path d="M13.8 22.3h4.4L16 25Z"/></g>`},
	{"penguin", i18n.Msg("Penguin"), `<path d="M16 2.5c8 0 11.5 6 11.5 14V32h-23V16.5c0-8 3.5-14 11.5-14Z"/><path class="face-l" d="M16 11c2-3.5 8.5-3 8.5 3 0 2.5-1 4-1 6.5V32h-15V20.5c0-2.5-1-4-1-6.5 0-6 6.5-6.5 8.5-3Z"/><g class="face-d"><circle cx="11.7" cy="14.5" r="1.9"/><circle cx="20.3" cy="14.5" r="1.9"/></g><path class="face-beak" d="M12 18.5c2.5-1.8 5.5-1.8 8 0L16 23Z"/>`},
	{"octopus", i18n.Msg("Octopus"), `<path d="M16 2.5c7 0 11 5 11 11 0 4-1.5 6-1.5 8 0 2.5 1 3.2 2.3 3.2.8 0 1.7.6 1.7 1.8 0 1.5-1.3 2.3-2.8 2.3-2.2 0-3.7-1-4.7-2.8-.4 1.8-1.3 3-3 3s-2.7-1.2-3-3c-.3 1.8-1.3 3-3 3s-2.6-1.2-3-3c-1 1.8-2.5 2.8-4.7 2.8-1.5 0-2.8-.8-2.8-2.3 0-1.2.9-1.8 1.7-1.8 1.3 0 2.3-.7 2.3-3.2 0-2-1.5-4-1.5-8 0-6 4-11 11-11Z"/><g class="face-l"><circle cx="11.2" cy="13.8" r="3.5"/><circle cx="20.8" cy="13.8" r="3.5"/></g><g class="face-d"><circle cx="11.8" cy="14" r="1.9"/><circle cx="20.2" cy="14" r="1.9"/></g><path class="face-line" d="M13.5 19.5c1.5 1.3 3.5 1.3 5 0"/>`},
	{"whale", i18n.Msg("Whale"), `<path d="M2 20c0-6.5 5-10.5 11.5-10.5 6 0 9.5 3.5 10.5 7.5 1.5-.7 2-2 1.8-3.5-2.3-.5-3.8-2.5-3.8-5 2 0 3.7.7 4.7 2.2.9-1.5 2.3-2.3 4.3-2.2 0 3-1.2 5-3 6 .5 8.5-4.5 13.5-14.5 13.5C6 28 2 25 2 20Z"/><path class="face-s" d="M2.3 21.5c5 2 13.5 2.5 20.7.5-2.5 4-5.5 6-10.5 6-5.5 0-9.3-2.3-10.2-6.5Z"/><circle class="face-l" cx="8.7" cy="17" r="2.8"/><circle class="face-d" cx="8.3" cy="17" r="1.7"/><path class="face-spout" d="M13 7c0-2.5-1.2-4-3.5-4M13 7c0-2.5 1.2-4 3.5-4"/>`},
	{"robot", i18n.Msg("Robot"), `<path d="M14.8 5h2.4v5h-2.4ZM1.5 15.5h4v7h-4ZM26.5 15.5h4v7h-4Z"/><circle cx="16" cy="4.3" r="2.8"/><rect x="4" y="8.5" width="24" height="20.5" rx="5"/><rect class="face-d" x="7.5" y="12.5" width="17" height="8.5" rx="4.2"/><g class="face-l"><circle cx="12" cy="16.7" r="2.2"/><circle cx="20" cy="16.7" r="2.2"/></g><path class="face-line" d="M12.5 25h7"/>`},
	{"bee", i18n.Msg("Bee"), `<path class="face-spout" d="M12.5 8c0-2.5-1-4-3-4.5M19.5 8c0-2.5 1-4 3-4.5"/><g class="face-s"><ellipse cx="5.5" cy="16" rx="4.7" ry="6" transform="rotate(-20 5.5 16)"/><ellipse cx="26.5" cy="16" rx="4.7" ry="6" transform="rotate(20 26.5 16)"/></g><ellipse cx="16" cy="18.5" rx="9.5" ry="11.5"/><g class="face-d"><path d="M7 21.5c5.5 1.5 12.5 1.5 18 0a13 13 0 0 1-1.3 3.3c-4.7 1.2-10.7 1.2-15.4 0A13 13 0 0 1 7 21.5Z"/><path d="M10.7 28c3.2.7 7.4.7 10.6 0-3 2.7-7.6 2.7-10.6 0Z"/></g><g class="face-l"><circle cx="12" cy="14.8" r="3.2"/><circle cx="20" cy="14.8" r="3.2"/></g><g class="face-d"><circle cx="12.4" cy="14.8" r="1.8"/><circle cx="19.6" cy="14.8" r="1.8"/></g>`},
	{"hedgehog", i18n.Msg("Hedgehog"), `<path d="m16 2 2.8 3.7L23 3.6l.8 4.5 4.7-.2-1.3 4.5 4.3 1.9-3.3 3.3 3 3.7-4.5 1.4.8 4.6-4.6-.6L21 31H11l-1.9-4.3-4.6.6.8-4.6-4.5-1.4 3-3.7L.5 14.3l4.3-1.9-1.3-4.5 4.7.2.8-4.5 4.2 2.1Z"/><path class="face-l" d="M16 13c2-2.5 9-2 9 5 0 6-4.5 11.5-9 11.5S7 24 7 18c0-7 7-7.5 9-5Z"/><g class="face-d"><circle cx="11.7" cy="18.5" r="1.9"/><circle cx="20.3" cy="18.5" r="1.9"/><ellipse cx="16" cy="23" rx="2.5" ry="1.9"/></g>`},
}

// faceOf draws the face of an agent, such as "owl/3", with the mark of what it
// runs on. The name of the agent stands beside it, so it says nothing itself.
// CSS sets its size with --face, or with the size of the text.
func faceOf(face, runsOn string) template.HTML {
	kind, color := readFace(face)
	svg := strangeFace(kind)
	for _, d := range drawings {
		if d.id == kind {
			svg = d.svg
		}
	}
	mark := template.HTML("")
	if runsOn != "" {
		mark = `<span class="face-mark">` + agentMark(runsOn) + `</span>`
	}
	return template.HTML(fmt.Sprintf(`<span class="face" aria-hidden="true"><svg class="face-art" viewBox="0 0 32 32" preserveAspectRatio="xMidYMax" style="color:var(--chart-%d)">%s</svg>%s</span>`, color, svg, mark)) // #nosec G203 -- drawn here, without a word of the reader's
}

// readFace takes a face apart. One without a color gets the same one each time.
func readFace(face string) (kind string, color int) {
	kind, number, _ := strings.Cut(face, "/")
	n, err := strconv.Atoi(number)
	if err != nil || n < 1 {
		n = int(faceHash(face)%faceColors) + 1
	}
	return kind, (n-1)%faceColors + 1
}

func faceHash(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return h.Sum32()
}

// strangeFace is a creature for a drawing that this panel does not have. The
// same text always gives the same one.
func strangeFace(kind string) string {
	h := faceHash(kind)
	tops := []string{
		`<path d="M9 3.5 14 11H7ZM23 3.5 18 11h7Z"/>`,
		`<path d="M14.8 4h2.4v7h-2.4Z"/><circle cx="16" cy="4.2" r="2.9"/>`,
		`<path class="face-spout" d="M11.5 10c0-3-1.5-5-4-6M20.5 10c0-3 1.5-5 4-6"/>`,
		`<path d="M16 2.5c3 2 4 4.5 4 8h-8c0-3.5 1-6 4-8Z"/>`,
	}
	bodies := []string{
		`<path d="M16 7.5c8 0 12 6 12 13.5V32H4V21C4 13.5 8 7.5 16 7.5Z"/>`,
		`<rect x="4" y="8" width="24" height="21.5" rx="7"/>`,
		`<circle cx="16" cy="19" r="11.5"/>`,
	}
	eyes := []string{
		`<circle class="face-l" cx="16" cy="17" r="5.5"/><circle class="face-d" cx="16" cy="17" r="2.9"/>`,
		`<g class="face-l"><circle cx="11.3" cy="17" r="3.6"/><circle cx="20.7" cy="17" r="3.6"/></g><g class="face-d"><circle cx="11.8" cy="17" r="1.9"/><circle cx="20.2" cy="17" r="1.9"/></g>`,
		`<g class="face-l"><circle cx="9.5" cy="18" r="2.9"/><circle cx="16" cy="15" r="2.9"/><circle cx="22.5" cy="18" r="2.9"/></g><g class="face-d"><circle cx="9.5" cy="18" r="1.5"/><circle cx="16" cy="15" r="1.5"/><circle cx="22.5" cy="18" r="1.5"/></g>`,
	}
	return tops[h%4] + bodies[h/4%3] + eyes[h/12%3] + `<path class="face-line" d="M12.5 25c2 1.5 5 1.5 7 0"/>`
}
