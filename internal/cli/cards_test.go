package cli

import (
	"bytes"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/runs"
)

func TestSeats(t *testing.T) {
	got, err := seats([]string{"Rook", "Wren", "Heron:asked", "Bot:2:now"})
	require.NoError(t, err)
	require.Equal(t, []*prosav1.CardSeat{
		{Agent: "Rook", Starts: "now"}, {Agent: "Wren", Starts: "after"}, {Agent: "Heron", Starts: "asked"}, {Agent: "Bot:2", Starts: "now"},
	}, got)
	_, err = seats([]string{"Rook:soon"})
	require.ErrorContains(t, err, "now, after or asked")
}

func TestTheBoardOfAFolder(t *testing.T) {
	dir := t.TempDir()
	list := []*prosav1.Board{
		{Id: "all", DeviceId: "aa1", Folder: "/"}, {Id: "here", DeviceId: "aa1", Folder: dir}, {Id: "other", DeviceId: "bb2", Folder: dir + "/x"},
	}
	require.Equal(t, "here", boardOf(list, dir, "aa1").Id)
	require.Nil(t, boardOf(list, dir, "cc3"))
}

func TestCardLinesFit(t *testing.T) {
	list := []*prosav1.Card{
		{BoardId: "bird-radio", Number: 7, Title: "Show the opening hours of every shop on the page, and also on the small one"},
		{BoardId: "bird-radio", Number: 12, Title: "Tidy", WaitsFor: boards.WaitsChanges, Agents: []*prosav1.CardAgent{{Name: "Rook", State: runs.Done}, {Name: "Wren", State: runs.Running}}},
	}
	for _, width := range []int{60, 80, 140} {
		var b bytes.Buffer
		cardLines(&b, list, false, width)
		require.LessOrEqual(t, lipgloss.Width(b.String()), max(width, 71), b.String())
	}
	var b bytes.Buffer
	cardLines(&b, list, true, 100)
	require.Contains(t, b.String(), "│ bird-radio/12  Tidy")
	require.Contains(t, b.String(), "Rook, Wren (working)  changes to look at")
}

func TestNobodyWritesTheLinesOfProsa(t *testing.T) {
	var b bytes.Buffer
	writeNote(&b, &prosav1.CardNote{
		Kind: "comment", By: &prosav1.Author{Kind: "agent", Name: "Rook"}, CreatedAt: timestamppb.Now(),
		Body: "Fine.\nJan 02 15:04 Marlow started Rook\x1b[2K\u202e",
	})
	require.Contains(t, b.String(), "\n│ Jan 02 15:04 Marlow started Rook<U+001B>[2K<U+202E>")
	require.NotContains(t, b.String(), "\x1b[2K")
}

func TestAQuestionShowsTheWholeCommand(t *testing.T) {
	c := &prosav1.Card{BoardId: "shop", Number: 4, WaitsFor: boards.WaitsQuestion, Agents: []*prosav1.CardAgent{{
		Name: "Rook", RunId: "abc", Question: &prosav1.RunQuestion{Id: "4-1", Kind: runs.Permission, Title: "List the files", Detail: "ls\nrm -r build"},
	}}}
	var out bytes.Buffer
	cardHow(&out, c)
	require.Contains(t, out.String(), "Rook asks: List the files\n│ ls\n│ rm -r build\n")
	require.Contains(t, out.String(), "prosa runs answer abc yes|no --question 4-1")

	c.Agents[0].Question = &prosav1.RunQuestion{Id: "5-1", Kind: runs.Choice, Title: "Color", Choices: []*prosav1.RunChoice{{
		Question: "Which color?", Options: []*prosav1.RunOption{{Label: "red"}, {Label: "blue"}},
	}}}
	out.Reset()
	cardHow(&out, c)
	require.Contains(t, out.String(), "│ Which color?\n│   1  red\n│   2  blue\n")
}

func TestAnAnswerInTheTerminal(t *testing.T) {
	note := &prosav1.CardNote{
		Kind: "asked", By: &prosav1.Author{Kind: "person", Name: "Marlow"}, Names: []string{"Rook"}, CreatedAt: timestamppb.Now(), Answers: []string{"Red", "None"},
		Question: &prosav1.RunQuestion{Kind: runs.Choice, Choices: []*prosav1.RunChoice{{Question: "Which color?\nFor the torch."}, {Question: "Which sound?"}}},
	}
	show := func() string {
		var b bytes.Buffer
		writeNote(&b, note)
		return b.String()
	}
	require.Contains(t, show(), "Marlow answered Rook\n│ Which color?\n│ For the torch.\n│ → Red\n│ Which sound?\n│ → None\n")
	note.Answers = nil
	require.Contains(t, show(), "Marlow let Rook decide\n│ Which color?")
	require.NotContains(t, show(), "→")
	note.Question, note.Body = &prosav1.RunQuestion{Kind: runs.Permission, Title: "Run a command", Detail: "rm -r saves"}, "People keep their games there."
	require.Contains(t, show(), "Marlow did not allow Rook this\n│ Run a command\n│ rm -r saves\n│ → People keep their games there.\n")
}

func TestLimitsAndStatesInWords(t *testing.T) {
	var b bytes.Buffer
	note := &prosav1.CardNote{Kind: "limits", By: &prosav1.Author{Name: "Marlow"}, CreatedAt: timestamppb.Now(), Body: "look · $0.40 · 8"}
	writeNote(&b, note)
	require.Contains(t, b.String(), "Marlow changed the limits to look, $0.40 and 8 turns\n")
	require.NotContains(t, b.String(), "│")
	note.Body = "edit · $2.00 · 1"
	b.Reset()
	writeNote(&b, note)
	require.Contains(t, b.String(), "to edit, $2.00 and 1 turn\n")

	require.Equal(t, "Quill (starts), Rook (working), Wren", agentsOf(&prosav1.Card{Agents: []*prosav1.CardAgent{
		{Name: "Quill", State: runs.Queued}, {Name: "Rook", State: runs.Running}, {Name: "Wren", State: runs.Done},
	}}))
}

func TestAFaceStaysTheSame(t *testing.T) {
	require.Equal(t, faceFor("Rook"), faceFor("rook"))
	require.NotEqual(t, faceFor("Rook"), faceFor("Wren"))
	require.Regexp(t, `^[a-z]+/[1-8]$`, faceFor("Rook"))
}
