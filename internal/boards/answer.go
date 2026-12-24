package boards

import (
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

// Answer is one part of a question, and what a person answered.
type Answer struct{ Question, Answer string }

// Answers are the parts of the question in a note of the kind "asked".
func Answers(n *prosav1.CardNote) []Answer {
	q := n.Question
	if q.GetKind() != runs.Choice {
		return []Answer{{Question: strings.TrimSpace(q.GetTitle() + "\n" + q.GetDetail())}}
	}
	out := make([]Answer, 0, len(q.Choices))
	for i, c := range q.Choices {
		one := Answer{Question: c.Question}
		if i < len(n.Answers) {
			one.Answer = n.Answers[i]
		}
		out = append(out, one)
	}
	return out
}

// Answered says in a few words what the person did.
func Answered(n *prosav1.CardNote) string {
	who := strings.Join(n.Names, ", ")
	switch {
	case n.Question.GetKind() != runs.Choice:
		return "did not allow " + who + " this"
	case len(n.Answers) == 0:
		return "let " + who + " decide"
	}
	return "answered " + who
}

// AnswerText is the question and the answer for an agent to read.
func AnswerText(n *prosav1.CardNote) string {
	var out []string
	for _, a := range Answers(n) {
		out = append(out, Quote(a.Question))
		if a.Answer != "" {
			out = append(out, "The answer:", Quote(a.Answer))
		}
	}
	if n.Body != "" {
		out = append(out, "And in words:", Quote(n.Body))
	}
	return strings.Join(out, "\n")
}
