package panel

import (
	"encoding/json"
	"html"
	"html/template"
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
	"github.com/c3-oss/prosa/internal/sessiontext"
)

// noticeLooks has the icon and the name of each kind. withPrompt marks those
// that came along with something the person sent, and written those whose text
// is Markdown.
var noticeLooks = map[sessiontext.NoticeKind]struct {
	icon, name          string
	withPrompt, written bool
}{
	sessiontext.NoticeAgent:    {icon: render.ToolAgent, name: i18n.Msg("Subagent"), written: true},
	sessiontext.NoticeCommand:  {icon: render.ToolRun, name: i18n.Msg("Background command")},
	sessiontext.NoticeMonitor:  {icon: render.ToolWait, name: i18n.Msg("Monitor // a tool that watches something")},
	sessiontext.NoticeWorkflow: {icon: render.ToolAgent, name: i18n.Msg("Workflow // several agents run by a script"), written: true},
	sessiontext.NoticeTask:     {icon: render.ToolWait, name: i18n.Msg("Background task"), written: true},
	sessiontext.NoticeStopped:  {icon: render.ToolMessage, name: i18n.Msg("You interrupted the agent")},
	sessiontext.NoticeSummary:  {icon: render.ToolPlan, name: i18n.Msg("Summary so far // of the conversation"), written: true},
	sessiontext.NoticeApproval: {icon: render.ToolAsk, name: i18n.Msg("Approval request")},
	sessiontext.NoticeHook:     {icon: render.ToolRun, name: i18n.Msg("Hook // a command that runs at a certain moment")},
	sessiontext.NoticeSkill:    {icon: render.ToolRead, name: i18n.Msg("Skill // instructions for a task"), withPrompt: true},
	sessiontext.NoticeSchedule: {icon: render.ToolWait, name: i18n.Msg("Scheduled task"), withPrompt: true},
	sessiontext.NoticeOutput:   {icon: render.ToolRun, name: i18n.Msg("Command output"), withPrompt: true},
	sessiontext.NoticeContext:  {icon: render.ToolRead, name: i18n.Msg("Agent context // instructions and environment"), withPrompt: true},
}

// describeNotice turns a message that nobody typed into a line.
func describeNotice(l *i18n.Locale, t *render.Turn, n sessiontext.Notice) {
	look := noticeLooks[n.Kind]
	t.Notice = &render.Notice{Icon: look.icon, Name: l.T(look.name), Detail: firstLine(n.Title), Written: look.written, WithPrompt: look.withPrompt}
	switch n.State {
	case sessiontext.NoticeDone:
		t.Notice.Note = l.T("finished // work in the background")
	case sessiontext.NoticeWaiting:
		t.Notice.Note = l.T("waiting // work in the background")
	case sessiontext.NoticeAgain:
		t.Notice.Note = l.T("working again // work in the background")
	case sessiontext.NoticeHalted:
		t.Notice.Note = l.T("stopped // work in the background")
	case sessiontext.NoticeFailed:
		t.Notice.Failed = l.T("failed // a tool call")
	}
	if n.Exit != "" {
		t.Notice.Note, t.Notice.Failed = "", l.T("exit {code}", "code", n.Exit)
	}
	if n.Kind == sessiontext.NoticeOutput || n.Kind == sessiontext.NoticeHook || n.Kind == sessiontext.NoticeMonitor && n.Title == "" {
		t.Notice.Detail = firstLine(n.Text)
		if t.Notice.Detail == strings.TrimSpace(n.Text) {
			return
		}
	}
	if look.written {
		t.Body, t.Source = render.Answer(l, n.Text)
	} else {
		t.Body = render.PlainText(n.Text)
	}
	if n.Title != "" && t.Notice.Detail != strings.TrimSpace(n.Title) {
		t.Body = "<p>" + render.PlainText(n.Title) + "</p>" + t.Body
	}
}

// questionReplies reads the answers to questions that Codex sends as JSON.
func questionReplies(raw string) (template.HTML, bool) {
	inner, ok := strings.CutPrefix(strings.TrimSpace(raw), "<send_user_message_question_reply>")
	if !ok {
		return "", false
	}
	inner, ok = strings.CutSuffix(inner, "</send_user_message_question_reply>")
	var replies []struct{ Question, Answer string }
	if !ok || json.Unmarshal([]byte(inner), &replies) != nil || len(replies) == 0 {
		return "", false
	}
	var out strings.Builder
	for _, r := range replies {
		if r.Answer == "" {
			return "", false
		}
		if r.Question != "" {
			out.WriteString(`<span class="asked">` + html.EscapeString(sessiontext.SanitizeForDisplay(r.Question)) + `</span>`)
		}
		out.WriteString(`<span class="answered">` + html.EscapeString(sessiontext.SanitizeForDisplay(r.Answer)) + `</span>`)
	}
	return template.HTML(out.String()), true
}
