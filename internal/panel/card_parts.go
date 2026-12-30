package panel

import (
	"regexp"
	"strconv"
	"strings"
)

// Part of a message on a card comes from an agent: it asked or answered another
// one, or it made the card. The server quotes what an agent said and names it.
var (
	agentSays  = regexp.MustCompile(`(?s)(?:^|\n\n)([^\n>][^\n]*) (?:asks|answered) you on this card:\n\n(>.*)$`)
	agentMade  = regexp.MustCompile(`^This is card \S+, ("(?:[^"\\]|\\.)*")\.\n([^\n]+), an agent, wrote its description\.`)
	agentCard  = regexp.MustCompile(`(?s)^([^\n]+), an agent, made this card\. Its title and description are quoted below:\n\n<agent-card>\n(>.*?)\n</agent-card>(?:\n\n(.*))?$`)
	quoteMarks = regexp.MustCompile(`(?m)^> ?`)
)

type cardPart struct{ from, text string }

// cardParts tells apart who wrote a message. There is always one part.
func cardParts(body, card string) []cardPart {
	var out []cardPart
	said := agentSays.FindStringSubmatchIndex(body)
	if said != nil {
		out = append(out, cardPart{body[said[2]:said[3]], quoteMarks.ReplaceAllString(body[said[4]:said[5]], "")})
		body = body[:said[0]]
	}
	if body == "" && said != nil {
		return out
	}
	if made, m := agentMade.FindStringSubmatch(card), agentCard.FindStringSubmatch(body); m != nil && made != nil && m[1] == made[2] {
		parts := []cardPart{{from: m[1], text: quoteMarks.ReplaceAllString(m[2], "")}}
		if m[3] != "" {
			parts = append(parts, cardPart{text: m[3]})
		}
		return append(parts, out...)
	}
	first := cardPart{text: body}
	if m := agentMade.FindStringSubmatch(card); m != nil {
		if title, err := strconv.Unquote(m[1]); err == nil && strings.HasPrefix(body, strings.TrimSpace(title)) {
			first.from = m[2]
		}
	}
	return append([]cardPart{first}, out...)
}
