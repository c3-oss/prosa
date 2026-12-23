package panel

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
)

var (
	promptTag    = regexp.MustCompile(`^</?[A-Za-z][\w-]*[^<>]*>\s*`)
	promptEndTag = regexp.MustCompile(`\s*</[A-Za-z][\w-]*>$`)
	promptURL    = regexp.MustCompile(`https?://[^\s)\]"'<>]+`)
	promptImage  = regexp.MustCompile(`^(\[Image #\d+\]\s*)+`)
	promptAnswer = regexp.MustCompile(`^\[\{"answer":"((?:[^"\\]|\\.)+)"`)
	promptSkill  = regexp.MustCompile(`^\[IMPORTANT: The user has invoked the "([^"]+)" skill`)
)

// promptTitle turns a session's first prompt into a line that can be read in
// a list. plain is false when the prompt holds only text added by a tool.
func promptTitle(l *i18n.Locale, raw string) (title string, plain bool) {
	s := strings.Join(strings.Fields(raw), " ")
	switch {
	case s == "":
		return l.T("(no prompt)"), false
	case strings.HasPrefix(s, "# AGENTS.md instructions"), strings.HasPrefix(s, "<INSTRUCTIONS>"):
		return l.T("Started from project instructions"), false
	case strings.HasPrefix(s, "<task-notification>"):
		return l.T("Background task report"), false
	case strings.HasPrefix(s, "<fork-boilerplate>"):
		return l.T("Forked worker"), false
	case strings.HasPrefix(s, "[IMPORTANT: You are running as a scheduled"):
		return l.T("Scheduled job"), false
	case strings.HasPrefix(s, "[Workflow harness"):
		if strings.Contains(s[:min(len(s), 60)], "user request") {
			return l.T("Workflow run from a user request"), false
		}
		return l.T("Workflow task"), false
	}
	if m := promptSkill.FindStringSubmatch(s); m != nil {
		return l.T("Skill: {name}", "name", m[1]), false
	}
	for {
		cut := promptEndTag.ReplaceAllString(promptTag.ReplaceAllString(s, ""), "")
		if cut == s || cut == "" {
			break
		}
		s = cut
	}
	if m := promptAnswer.FindStringSubmatch(s); m != nil {
		s = strings.NewReplacer(`\"`, `"`, `\n`, " ", `\\`, `\`).Replace(m[1])
	}
	if text := promptImage.ReplaceAllString(s, ""); text != "" {
		s = text
	}
	s = strings.TrimLeft(s, "# ")
	s = promptURL.ReplaceAllStringFunc(s, shortURL)
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "**", "")
	if s == "" {
		return l.T("(no prompt)"), false
	}
	return s, true
}

func shortURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) <= 48 {
		return strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	last := []rune(parts[len(parts)-1])
	if len(last) > 28 {
		last = append(last[:27], '…')
	}
	if len(parts) < 2 {
		return host + "/" + string(last)
	}
	return host + "/…/" + string(last)
}
