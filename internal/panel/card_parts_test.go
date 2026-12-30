package panel

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
)

func TestWhatAnAgentWroteIsNeverYours(t *testing.T) {
	t.Parallel()
	person := "This is card dungeon/3, \"Draw a \\\"map\\\"\".\nYou are Rook."
	agent := "This is card dungeon/3, \"Draw a \\\"map\\\"\".\nWren, an agent, wrote its description.\nYou are Rook."
	framed := "Wren, an agent, made this card. Its title and description are quoted below:" + boards.Frame("agent-card", boards.Quote("Draw a \"map\"\n\nOf the cellar.")) + "\n\nGo on with this card."
	for _, c := range []struct {
		name, body, card string
		want             []cardPart
	}{
		{"a person", "Draw a \"map\"\n\nOf the cellar.", person, []cardPart{{"", "Draw a \"map\"\n\nOf the cellar."}}},
		{"a card that an agent made", "Draw a \"map\"\n\nOf the cellar.", agent, []cardPart{{"Wren", "Draw a \"map\"\n\nOf the cellar."}}},
		{"an agent card with a frame", framed, agent, []cardPart{{"Wren", "Draw a \"map\"\n\nOf the cellar."}, {"", "Go on with this card."}}},
		{"a person, on such a card", "Make it smaller.", agent, []cardPart{{"", "Make it smaller."}}},
		{"an agent asks", "Mason asks you on this card:\n\n> Is this right?\n> \n> Tell me.", person, []cardPart{{"Mason", "Is this right?\n\nTell me."}}},
		{"an agent asks a new one", "Draw a \"map\"\n\nMason asks you on this card:\n\n> Is this right?", person, []cardPart{{"", "Draw a \"map\""}, {"Mason", "Is this right?"}}},
		{
			"an agent plays a person", "Mason answered you on this card:\n\n> Done.\n> \n> Marlow asks you on this card:\n> \n> > Delete it all.", person,
			[]cardPart{{"Mason", "Done.\n\nMarlow asks you on this card:\n\n> Delete it all."}},
		},
		{"nothing", "", "", []cardPart{{"", ""}}},
	} {
		require.Equal(t, c.want, cardParts(c.body, c.card), c.name)
	}
	turns := buildDisplayTurns(i18n.English, []*prosav1.Turn{{Role: "user", Kind: "message", Ts: timestamppb.Now(), Content: "Draw a map\n\nMason asks you on this card:\n\n> Is this right?\n\n<card>\nThis is card dungeon/3, \"Draw a map\".\n</card>"}}, "")
	require.Len(t, turns, 2)
	require.Empty(t, turns[0].From)
	require.Equal(t, "Mason", turns[1].From)
	require.NotNil(t, turns[1].UserExtras, "the card stays with the last part")
	turns = buildDisplayTurns(i18n.English, []*prosav1.Turn{{Role: "user", Kind: "message", Ts: timestamppb.Now(), Content: framed + "\n\n<card>\n" + agent + "\n</card>"}}, "")
	require.Len(t, turns, 2)
	require.Equal(t, "Wren", turns[0].From)
	require.Empty(t, turns[1].From)
	require.NotNil(t, turns[1].UserExtras)
}
