package render

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func TestShowText(t *testing.T) {
	at := time.Date(2026, 5, 30, 14, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	require.NoError(t, ShowText(&b, SessionDetail{
		Session: session.Session{
			ID: "s1", Agent: "codex", DeviceID: "d1", StartedAt: at, LastActivityAt: at.Add(time.Hour), Model: strp("made-up"),
			ProjectPath: strp("/work/prosa"), ProjectRemote: strp("git@github.com:c3-oss/prosa.git"), Profile: "work",
			Usage: &session.TokenUsage{TotalTokens: 10, InputTokens: 7, OutputTokens: 3},
		},
		Tools:        []session.ToolUsage{{Name: "Bash", Count: 2}, {Name: "Read", Count: 1}},
		DeviceLabels: map[string]string{"d1": "laptop"},
		FirstTurn:    4, TurnCount: 12, MaxOutputLines: 2,
		Turns: []session.Turn{
			{Role: "user", Timestamp: at, Content: "<system-reminder>be brief</system-reminder>fix the `build`"},
			{Role: "tool", Kind: session.KindToolResult, ToolName: "Bash", Timestamp: at, Content: "one\ntwo\nthree\nfour\n"},
			{Role: "assistant", Kind: session.KindThinking, Content: "hm"},
			{Role: "assistant", Content: "  # Done\r\n**all** of it"},
			{Role: "user", Content: "<command-name>/review</command-name><command-args>the store</command-args>"},
			{Role: "user", Content: "[Request interrupted by user]"},
		},
	}))
	require.Equal(t, `id: s1
agent: codex
project: c3-oss/prosa
path: /work/prosa
device: laptop
started: 2026-05-30T14:00:00Z
ended: 2026-05-30T15:00:00Z
model: made-up
tokens: 10 (input 7, output 3)
tools: Bash 2, Read 1
profile: work
turns: 12 (here 4-9)

[4] user 2026-05-30T14:00:00Z
fix the `+"`build`"+`
(reminder)
… 1 more line

[5] tool Bash 2026-05-30T14:00:00Z
one
two
… 2 more lines

[6] assistant thinking
hm

[7] assistant
# Done
**all** of it

[8] user
/review the store

[9] user
(interrupted)
`, b.String())
}
