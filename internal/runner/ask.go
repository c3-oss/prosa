package runner

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

const maxDetail = 20 << 10

const unreviewable = "The request is too long or contains text that cannot be shown safely. Use a shorter command or a file, and ask again."

// question handles what Claude asks its host. The gate answers what it can,
// and the rest waits for a person.
func (l *live) question(raw json.RawMessage) {
	var m struct {
		ID      string `json:"request_id"`
		Request struct {
			Subtype string
			Tool    string `json:"tool_name"`
			Input   json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" {
		return
	}
	if m.Request.Subtype != "can_use_tool" {
		l.say(map[string]any{"type": "control_response", "response": map[string]string{
			"subtype": "error", "request_id": m.ID, "error": "not supported",
		}})
		return
	}
	r := request{id: m.ID, use: use{Tool: m.Request.Tool, Input: m.Request.Input}}
	if r.Tool == "AskUserQuestion" {
		r.q = choices(r.Input)
		if r.q == nil {
			l.reply(r.id, false, nil, "The question could not be shown. Go on with your best guess.")
			return
		}
	} else {
		v := judge(l.freedom, l.dir, r.use)
		if v == ask {
			r.q = l.permission(&r)
			if r.q == nil {
				l.reply(r.id, false, nil, unreviewable)
				return
			}
			for _, known := range l.t.rec.Rules {
				if known.covers(r.use, l.dir) {
					v = allow
				}
			}
		}
		if v != ask {
			l.reply(r.id, v == allow, r.Input, refusal(r.use))
			return
		}
	}
	l.asked++
	r.q.Id = fmt.Sprintf("%d-%d", l.t.rec.Message, l.asked)
	r.q.AskedAt = timestamppb.New(time.Now())
	l.asks = append(l.asks, r)
	l.show()
}

// show puts the first open question on the page.
func (l *live) show() {
	const held = "Waiting for its turn"
	l.t.park(len(l.asks) > 0)
	l.t.set(func(run *prosav1.Run) {
		switch {
		case l.given != nil:
			run.State, run.Question, run.Activity = runs.Running, nil, held
			return
		case len(l.asks) == 0:
			if run.State == runs.Waiting || run.Activity == held {
				run.State, run.Question, run.Activity = runs.Running, nil, "Thinking"
			}
			return
		}
		run.State, run.Question, run.Activity = runs.Waiting, l.asks[0].q, ""
	})
}

func (l *live) reply(id string, ok bool, input json.RawMessage, why string) {
	response := map[string]any{"behavior": "deny", "message": why}
	if ok {
		response = map[string]any{"behavior": "allow", "updatedInput": input}
	}
	l.say(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": id, "response": response,
	}})
}

// deliver passes on what a person answered, as soon as this machine has room
// for one more agent at work.
func (l *live) deliver() {
	if l.given == nil {
		return
	}
	if len(l.asks) == 0 || l.asks[0].q.Id != l.given.QuestionId {
		l.given = nil
		l.show()
		return
	}
	if l.t.r.resume(l.t) {
		if why := l.stopReason(); why != "" {
			select {
			case l.t.halt <- ending{state: runs.Stopped, why: why}:
			default:
			}
			return
		}
		a := l.given
		l.given = nil
		l.answered(a)
	}
}

// answered passes an answer on. Without one it refuses what is still open.
func (l *live) answered(a *prosav1.AnswerRunRequest) {
	if len(l.asks) == 0 {
		return
	}
	if a == nil {
		for _, r := range l.asks {
			l.reply(r.id, false, nil, "The person stopped this run.")
		}
		l.asks, l.given = nil, nil
		return
	}
	r := l.asks[0]
	if r.q.Id != a.QuestionId {
		return
	}
	l.asks = l.asks[1:]
	l.last = time.Now()
	event := "deny"
	switch {
	case !a.Allow && r.q.Kind == runs.Choice:
		l.reply(r.id, false, nil, strings.TrimSpace("The person did not choose. "+orElse(a.Note, "Go on with your best guess.")))
	case !a.Allow:
		l.reply(r.id, false, nil, strings.TrimSpace("The person said no. "+a.Note))
	case r.q.Kind == runs.Choice:
		event = "allow"
		l.reply(r.id, true, withAnswers(r.Input, r.q, a.Answers), "")
	default:
		event = "allow"
		if a.Always && r.q.Rule != "" {
			l.t.mu.Lock()
			l.t.rec.Rules = append(l.t.rec.Rules, r.rule)
			l.t.mu.Unlock()
			l.t.save()
		}
		l.reply(r.id, true, r.Input, "")
	}
	text := r.q.Detail
	if a.Always && a.Allow {
		text = r.q.Rule + ": " + text
	}
	l.t.r.disk.log(Entry{Event: event, Run: l.t.rec.Run.Id, By: a.AskedBy, Text: orElse(text, r.q.Title)})
	// The same rule may answer more of them.
	open := l.asks[:0]
	for _, more := range l.asks {
		if a.Always && a.Allow && r.q.Rule != "" && r.rule.covers(more.use, l.dir) {
			l.reply(more.id, true, more.Input, "")
			continue
		}
		open = append(open, more)
	}
	l.asks = open
	l.show()
}

func orElse(s, other string) string {
	if strings.TrimSpace(s) == "" {
		return other
	}
	return s
}

// permission describes what the agent wants to do so that a person can decide.
func (l *live) permission(r *request) *prosav1.RunQuestion {
	if len(r.Input) > maxDetail || utf8.RuneCountInString(r.Tool) > 80 || !reviewableText(r.Tool) || !reviewableInput(r.Input) {
		return nil
	}
	q := &prosav1.RunQuestion{Kind: runs.Permission, Tool: r.Tool}
	switch r.Tool {
	case "Bash":
		description := orElse(r.field("description"), "Run a command")
		if utf8.RuneCountInString(strings.Join(strings.Fields(description), " ")) > 200 {
			return nil
		}
		q.Title, q.Detail = clip(description, 200), r.field("command")
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		q.Title = "Change a file outside the project"
		path := orElse(r.field("file_path"), r.field("notebook_path"))
		if short := l.short(path); short != path {
			q.Title, path = "Change a protected file", short
		}
		q.Detail = path
		if text := orElse(r.field("new_string"), r.field("content")); text != "" {
			q.Detail += "\n\n" + text
		}
	case "Read", "Glob", "Grep":
		q.Title, q.Detail = "Read outside the project", orElse(orElse(r.field("file_path"), r.field("path")), r.field("pattern"))
	case "WebFetch":
		q.Title, q.Detail = "Read a page on the web", r.field("url")
	case "WebSearch":
		q.Title, q.Detail = "Search the web", r.field("query")
	default:
		q.Title = "Use " + clip(r.Tool, 80)
		var in any
		if json.Unmarshal(r.Input, &in) == nil {
			if body, err := json.MarshalIndent(in, "", "  "); err == nil {
				q.Detail = string(body)
			}
		}
	}
	if len(q.Detail) > maxDetail || !reviewableText(q.Title) || !reviewableText(q.Detail) {
		return nil
	}
	r.rule, q.Rule = ruleFor(r.use, l.dir)
	return q
}

func reviewableInput(raw json.RawMessage) bool {
	var value any
	if !utf8.Valid(raw) || json.Unmarshal(raw, &value) != nil {
		return false
	}
	return reviewableValue(value)
}

func reviewableValue(value any) bool {
	switch v := value.(type) {
	case string:
		return reviewableText(v)
	case []any:
		for _, one := range v {
			if !reviewableValue(one) {
				return false
			}
		}
	case map[string]any:
		for key, one := range v {
			if !reviewableText(key) || !reviewableValue(one) {
				return false
			}
		}
	}
	return true
}

func reviewableText(s string) bool {
	spaces, blank := 0, 0
	for line := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(line) == "" {
			blank++
			if blank > 32 {
				return false
			}
		} else {
			blank = 0
		}
	}
	for _, ch := range s {
		if (unicode.IsControl(ch) && ch != '\n' && ch != '\t') || unicode.Is(unicode.Cf, ch) {
			return false
		}
		if unicode.IsSpace(ch) {
			spaces++
			if spaces > 512 {
				return false
			}
		} else {
			spaces = 0
		}
	}
	return true
}

type wireChoice struct {
	Question    string `json:"question"`
	Header      string `json:"header"`
	MultiSelect bool   `json:"multiSelect"`
	Options     []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
}

func choices(input json.RawMessage) *prosav1.RunQuestion {
	var in struct{ Questions []wireChoice }
	if json.Unmarshal(input, &in) != nil || len(in.Questions) == 0 {
		return nil
	}
	q := &prosav1.RunQuestion{Kind: runs.Choice, Tool: "AskUserQuestion", Title: in.Questions[0].Question}
	for _, w := range in.Questions {
		c := &prosav1.RunChoice{Question: w.Question, Header: w.Header, Multiple: w.MultiSelect}
		for _, o := range w.Options {
			c.Options = append(c.Options, &prosav1.RunOption{Label: o.Label, Description: o.Description})
		}
		q.Choices = append(q.Choices, c)
	}
	return q
}

func withAnswers(input json.RawMessage, q *prosav1.RunQuestion, answers []string) json.RawMessage {
	var in map[string]any
	if json.Unmarshal(input, &in) != nil {
		return input
	}
	by := map[string]string{}
	for i, c := range q.Choices {
		if i < len(answers) && strings.TrimSpace(answers[i]) != "" {
			by[c.Question] = answers[i]
		} else {
			by[c.Question] = "No preference"
		}
	}
	in["answers"] = by
	body, err := json.Marshal(in)
	if err != nil {
		return input
	}
	return body
}
