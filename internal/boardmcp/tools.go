package boardmcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/runs"
)

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      schema          `json:"inputSchema"`
	Annotations map[string]bool `json:"annotations"`

	call func(ctx context.Context, s *server, args json.RawMessage, request string) (string, error)
}

type schema struct {
	Type       string           `json:"type"`
	Properties map[string]field `json:"properties"`
	Required   []string         `json:"required,omitempty"`
	More       bool             `json:"additionalProperties"`
}

type field struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Enum        []string `json:"enum,omitempty"`
	Default     any      `json:"default,omitempty"`
}

func takes(required []string, fields map[string]field) schema {
	return schema{Type: "object", Properties: fields, Required: required}
}

func reads() map[string]bool { return map[string]bool{"readOnlyHint": true, "openWorldHint": false} }

func writes() map[string]bool {
	return map[string]bool{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false}
}

const which = `A card of your board, such as "12". Leave it out for the card that you work on.`

var tools = []tool{
	{
		Name:        "read_board",
		Description: "See all cards of your board, in their columns.",
		Schema:      takes(nil, map[string]field{}), Annotations: reads(), call: readBoard,
	},
	{
		Name:        "read_card",
		Description: "Read a card: its description, who is on it, what was changed, and everything that was said and done there.",
		Schema:      takes(nil, map[string]field{"card": {Type: "string", Description: which}}), Annotations: reads(), call: readCard,
	},
	{
		Name:        "comment",
		Description: "Write a comment on a card. People and the other agents of the card read it. It wakes nobody, whatever names are in it.",
		Schema: takes([]string{"text"}, map[string]field{
			"text": {Type: "string", Description: "What to say, in Markdown. Short is better."},
			"card": {Type: "string", Description: which},
		}), Annotations: writes(), call: comment,
	},
	{
		Name: "ask_agent",
		Description: "Ask another agent of your card to do something or to answer a question. It starts and works on it. " +
			"The answer does not come here: finish your turn after asking, and you are started again with it.",
		Schema: takes([]string{"agent", "question"}, map[string]field{
			"agent":     {Type: "string", Description: "The name of an agent that is on this card."},
			"question":  {Type: "string", Description: "What you want from it, with all that it has to know. It becomes a comment on the card."},
			"come_back": {Type: "boolean", Description: "Whether you want to be started again with the answer.", Default: true},
		}), Annotations: writes(), call: askAgent,
	},
	{
		Name: "move_card",
		Description: "Move your card to another column. When you cannot go on without a person, move your card to blocked and say why. " +
			"You do not have to move it when you are done.",
		Schema: takes([]string{"column"}, map[string]field{
			"column": {Type: "string", Description: "Where to.", Enum: boards.Columns},
			"reason": {Type: "string", Description: "Why, in a sentence. Needed for blocked, where a person reads it."},
			"card":   {Type: "string", Description: which},
		}), Annotations: writes(), call: moveCard,
	},
	{
		Name:        "create_card",
		Description: "Make a new card for work that does not belong to yours. It waits in Backlog until a person starts it.",
		Schema: takes([]string{"title", "description"}, map[string]field{
			"title":       {Type: "string", Description: "The task in a few words."},
			"description": {Type: "string", Description: "All that somebody needs who has not seen your work."},
			"for_agent":   {Type: "string", Description: "The name of an agent of your card who should do it."},
		}), Annotations: writes(), call: createCard,
	},
}

// loose is a text that some models send as a number.
type loose string

func (l *loose) UnmarshalJSON(body []byte) error {
	var n json.Number
	if json.Unmarshal(body, &n) == nil && !bytes.HasPrefix(body, []byte(`"`)) {
		*l = loose(n)
		return nil
	}
	return json.Unmarshal(body, (*string)(l))
}

// read fills in what a tool was called with, and says what is wrong with it.
func read(args json.RawMessage, into any) error {
	if len(args) == 0 || string(args) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("the arguments do not fit: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

// ref reads the name of a card. Nothing is the card of the agent itself.
func ref(card loose) (*prosav1.CardRef, error) {
	s := strings.Trim(string(card), " #")
	if s == "" {
		return nil, nil //nolint:nilnil // the server knows which one that is
	}
	if n, err := strconv.ParseInt(s, 10, 32); err == nil && n > 0 {
		return &prosav1.CardRef{Number: int32(n)}, nil
	}
	board, number, ok := boards.ParseRef(s)
	if !ok {
		return nil, fmt.Errorf("%q does not name a card. Use its number, such as 12", s)
	}
	return &prosav1.CardRef{BoardId: board, Number: number}, nil
}

// again tries once more when the server was not there. The ID of the request
// keeps it from doing the same thing twice.
func again[Q, A any](ctx context.Context, call func(context.Context, *connect.Request[Q]) (*connect.Response[A], error), msg *Q) (*A, error) {
	res, err := call(ctx, connect.NewRequest(msg))
	if connect.CodeOf(err) == connect.CodeUnavailable {
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
		res, err = call(ctx, connect.NewRequest(msg))
	}
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func readBoard(ctx context.Context, s *server, args json.RawMessage, _ string) (string, error) {
	if err := read(args, &struct{}{}); err != nil {
		return "", err
	}
	got, err := again(ctx, s.boards.GetBoard, &prosav1.GetBoardRequest{DoneLimit: 10})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The board %s (%s).\n", got.Board.Name, got.Board.Id)
	for i, col := range boards.Columns {
		n := 0
		if i < len(got.Board.Counts) {
			n = int(got.Board.Counts[i])
		}
		fmt.Fprintf(&b, "\n%s, %d\n", boards.ColumnName(col), n)
		shown := 0
		for _, c := range got.Cards {
			if c.Column == col {
				fmt.Fprintf(&b, "- %s\n", line(c))
				shown++
			}
		}
		if n > shown {
			fmt.Fprintf(&b, "- and %d more\n", n-shown)
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// line is a card in a list.
func line(c *prosav1.Card) string {
	parts := []string{fmt.Sprintf("%d %q", c.Number, c.Title)}
	if names := onIt(c); names != "" {
		parts = append(parts, names)
	}
	if c.WaitsFor != "" {
		parts = append(parts, "waits for a person")
	}
	return strings.Join(parts, " · ")
}

func onIt(c *prosav1.Card) string {
	var out []string
	for _, a := range c.Agents {
		state := ""
		switch {
		case a.State == runs.Running || a.State == runs.Waiting || a.State == runs.Queued:
			state = " (at work)"
		case a.Waits:
			state = " (comes later)"
		}
		out = append(out, a.Name+state)
	}
	return strings.Join(out, ", ")
}

func readCard(ctx context.Context, s *server, args json.RawMessage, _ string) (string, error) {
	var in struct{ Card loose }
	if err := read(args, &in); err != nil {
		return "", err
	}
	at, err := ref(in.Card)
	if err != nil {
		return "", err
	}
	got, err := again(ctx, s.boards.GetCard, &prosav1.GetCardRequest{Card: at})
	if err != nil {
		return "", err
	}
	c := got.Card
	var b strings.Builder
	fmt.Fprintf(&b, "Card %s, %q\n", boards.Ref(c.BoardId, c.Number), c.Title)
	fmt.Fprintf(&b, "Column: %s\n", boards.ColumnName(c.Column))
	if names := onIt(c); names != "" {
		fmt.Fprintf(&b, "On it: %s\n", names)
	}
	if c.Limits != nil && c.Live {
		fmt.Fprintf(&b, "Used: %d of %d turns, $%.2f of $%.2f\n", c.Turns, c.Limits.MaxTurns, c.SpentUsd, c.Limits.MaxUsd)
	}
	if c.FilesChanged > 0 {
		fmt.Fprintf(&b, "Changed: %d files, +%d -%d\n", c.FilesChanged, c.LinesAdded, c.LinesRemoved)
	}
	if c.WaitsFor != "" {
		fmt.Fprintf(&b, "Waits for a person: %s\n", cmp.Or(inLine(c.WaitsText), c.WaitsFor))
	}
	for _, m := range got.Made {
		fmt.Fprintf(&b, "Made from it: %s\n", line(m))
	}
	fmt.Fprintf(&b, "\nDescription, by %s:\n%s\n", author(c.MadeBy), boards.Quote(cmp.Or(strings.TrimSpace(c.Body), "(none)")))
	happened := &strings.Builder{}
	for _, n := range got.Notes {
		happened.WriteString(event(n))
	}
	if happened.Len() > 0 {
		b.WriteString("\nWhat happened, the oldest first:\n" + last(happened.String(), 60<<10))
	}
	return strings.TrimSpace(b.String()), nil
}

// last keeps the end of a long text, from the beginning of a line.
func last(s string, most int) string {
	if len(s) <= most {
		return s
	}
	_, s, _ = strings.Cut(s[len(s)-most:], "\n")
	return "(the beginning is left out)\n" + s
}

func author(a *prosav1.Author) string {
	switch a.GetKind() {
	case "agent":
		return a.Name + ", an agent"
	case "prosa":
		return "prosa"
	}
	return cmp.Or(a.GetName(), "somebody") + ", a person"
}

func inLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func event(n *prosav1.CardNote) string {
	head := fmt.Sprintf("\n%s, on %s, ", author(n.By), n.CreatedAt.AsTime().UTC().Format("Jan 2 15:04"))
	names := strings.Join(n.Names, ", ")
	what := ""
	switch n.Kind {
	case "comment":
		what = "wrote"
		if names != "" {
			what = "asked " + names
		}
	case "made":
		what = "made this card"
	case "moved":
		what = fmt.Sprintf("moved it from %s to %s", boards.ColumnName(n.From), boards.ColumnName(n.To))
	case "edited":
		what = "changed the title or the description"
	case "started":
		what = strings.TrimSpace("started " + names)
	case "ended":
		what = "ended: " + n.To
	case "stopped":
		what = "stopped the card"
	case "asked":
		return head + boards.Answered(n) + ":\n" + boards.AnswerText(n) + "\n"
	case "halted":
		if what = "stopped the card: " + n.To; n.To == boards.WaitsStuck {
			what = "could not go on"
		}
	case "settled":
		what = "decided about the changes: " + n.To
	default:
		return "" // nothing that an agent has to know
	}
	if n.Body == "" {
		return head + what + ".\n"
	}
	return head + what + ":\n" + boards.Quote(n.Body) + "\n"
}

func comment(ctx context.Context, s *server, args json.RawMessage, request string) (string, error) {
	var in struct {
		Text string
		Card loose
	}
	if err := read(args, &in); err != nil {
		return "", err
	}
	at, err := ref(in.Card)
	if err != nil {
		return "", err
	}
	got, err := again(ctx, s.boards.CommentCard, &prosav1.CommentCardRequest{Card: at, Body: in.Text, RequestId: request})
	if err != nil {
		return "", err
	}
	return with("Your comment is on card "+boards.Ref(got.Card.BoardId, got.Card.Number)+".", got.Note), nil
}

func with(s, note string) string { return strings.TrimSpace(s + " " + note) }

func askAgent(ctx context.Context, s *server, args json.RawMessage, request string) (string, error) {
	in := struct {
		Agent    string
		Question string
		ComeBack *bool `json:"come_back"`
	}{}
	if err := read(args, &in); err != nil {
		return "", err
	}
	if strings.TrimSpace(in.Agent) == "" {
		return "", errors.New("say in agent whom you want to ask")
	}
	got, err := again(ctx, s.boards.CommentCard, &prosav1.CommentCardRequest{
		Body: in.Question, Ask: in.Agent, ComesBack: in.ComeBack == nil || *in.ComeBack, RequestId: request,
	})
	if err != nil {
		return "", err
	}
	return with("Your question is on the card.", got.Note), nil
}

func moveCard(ctx context.Context, s *server, args json.RawMessage, _ string) (string, error) {
	var in struct {
		Column, Reason string
		Card           loose
	}
	if err := read(args, &in); err != nil {
		return "", err
	}
	at, err := ref(in.Card)
	if err != nil {
		return "", err
	}
	col := boards.ParseColumn(in.Column)
	if col == "" {
		return "", fmt.Errorf("there is no column %q. The columns are %s", in.Column, strings.Join(boards.Columns, ", "))
	}
	got, err := again(ctx, s.boards.MoveCard, &prosav1.MoveCardRequest{Card: at, Column: col, Reason: in.Reason})
	if err != nil {
		return "", err
	}
	if got.Note != "" { // it says why the card is where it is
		return got.Note, nil
	}
	return fmt.Sprintf("Card %s is in %s.", boards.Ref(got.Card.BoardId, got.Card.Number), boards.ColumnName(got.Card.Column)), nil
}

func createCard(ctx context.Context, s *server, args json.RawMessage, request string) (string, error) {
	var in struct {
		Title, Description string
		ForAgent           string `json:"for_agent"`
	}
	if err := read(args, &in); err != nil {
		return "", err
	}
	got, err := again(ctx, s.boards.CreateCard, &prosav1.CreateCardRequest{Title: in.Title, Body: in.Description, ForAgent: in.ForAgent, RequestId: request})
	if err != nil {
		return "", err
	}
	return with(fmt.Sprintf("Made card %s.", boards.Ref(got.Card.BoardId, got.Card.Number)), got.Note), nil
}

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "It did not work, and nobody said why."
	}
	r := []rune(s)
	s = strings.ToUpper(string(r[0])) + string(r[1:])
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}
