package render

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/i18n"
)

func TestGroupTurnsEmpty(t *testing.T) {
	require.Empty(t, GroupTurns(i18n.English, nil))
	require.Empty(t, GroupTurns(i18n.English, []Turn{}))
}

func TestGroupTurnsAllSingles(t *testing.T) {
	in := []Turn{
		{Role: "user"},
		{Role: "assistant"},
		{Role: "user"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 3)
	for i, g := range got {
		require.Equal(t, "single", g.Kind, "row %d", i)
	}
}

func TestGroupTurnsAllToolsCoalesce(t *testing.T) {
	in := []Turn{
		{Role: "tool", ToolName: "Read"},
		{Role: "tool", ToolName: "Read"},
		{Role: "tool", ToolName: "Bash"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 1)
	require.Equal(t, "tool-group", got[0].Kind)
	require.Len(t, got[0].Tools, 3)
	require.Equal(t, "Read ×2 · Bash ×1", got[0].Summary)
}

func TestGroupTurnsSingleToolRunBecomesGroupOfOne(t *testing.T) {
	in := []Turn{{Role: "tool", ToolName: "WebFetch"}}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 1)
	require.Equal(t, "tool-group", got[0].Kind)
	require.Len(t, got[0].Tools, 1)
	require.Equal(t, "WebFetch ×1", got[0].Summary)
}

func TestGroupTurnsAlternating(t *testing.T) {
	in := []Turn{
		{Role: "user"},
		{Role: "assistant"},
		{Role: "tool", ToolName: "Read"},
		{Role: "tool", ToolName: "Read"},
		{Role: "assistant"},
		{Role: "tool", ToolName: "Bash"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 5)
	require.Equal(t, "single", got[0].Kind)
	require.Equal(t, "single", got[1].Kind)
	require.Equal(t, "tool-group", got[2].Kind)
	require.Len(t, got[2].Tools, 2)
	require.Equal(t, "Read ×2", got[2].Summary)
	require.Equal(t, "single", got[3].Kind)
	require.Equal(t, "tool-group", got[4].Kind)
	require.Len(t, got[4].Tools, 1)
}

func TestGroupTurnsSummaryOrdersByCountDescThenNameAsc(t *testing.T) {
	in := []Turn{
		{Role: "tool", ToolName: "Edit"},
		{Role: "tool", ToolName: "Bash"},
		{Role: "tool", ToolName: "Bash"},
		{Role: "tool", ToolName: "Bash"},
		{Role: "tool", ToolName: "Read"},
		{Role: "tool", ToolName: "Read"},
		{Role: "tool", ToolName: "Edit"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 1)
	// Counts: Bash 3, Read 2, Edit 2. Bash first by count, then
	// Edit/Read tied at 2 with Edit < Read alphabetically.
	require.Equal(t, "Bash ×3 · Edit ×2 · Read ×2", got[0].Summary)
}

func TestGroupTurnsHandlesEmptyToolName(t *testing.T) {
	in := []Turn{
		{Role: "tool", ToolName: ""},
		{Role: "tool", ToolName: ""},
		{Role: "tool", ToolName: "Read"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 1)
	require.Equal(t, "tool ×2 · Read ×1", got[0].Summary)
}

func TestGroupTurnsCoalescesThinking(t *testing.T) {
	in := []Turn{
		{Role: "user"},
		{Role: "assistant", Kind: "thinking", Body: "step 1"},
		{Role: "assistant", Kind: "thinking", Body: "step 2"},
		{Role: "assistant", Kind: "thinking", Body: "step 3"},
		{Role: "assistant", Kind: "message", Body: "the answer"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 3)
	require.Equal(t, "single", got[0].Kind)
	require.Equal(t, "thinking-group", got[1].Kind)
	require.Len(t, got[1].Tools, 3)
	require.Equal(t, "Processed (3 steps)", got[1].Summary)
	require.Equal(t, "single", got[2].Kind)
}

func TestGroupTurnsThinkingSingleStepCompactLabel(t *testing.T) {
	in := []Turn{
		{Role: "assistant", Kind: "thinking", Body: "one short thought"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 1)
	require.Equal(t, "thinking-group", got[0].Kind)
	require.Equal(t, "Processed", got[0].Summary)
}

func TestGroupTurnsSetsSubagentsApart(t *testing.T) {
	call := func(kind, failed string) Turn {
		return Turn{Role: "tool", ToolName: kind, Tool: &ToolCall{Kind: kind, Name: kind, Failed: failed}}
	}
	got := GroupTurns(i18n.English, []Turn{
		call(ToolRun, ""), call(ToolRun, "exit 1"), call(ToolEdit, ""), call(ToolRead, ""),
		call(ToolAgent, ""), call(ToolAgent, ""), call(ToolRun, ""),
	})
	require.Len(t, got, 3)
	require.Equal(t, "tool-group", got[0].Kind)
	require.Equal(t, "2 commands, 1 edit, 1 read", got[0].Counts)
	require.Equal(t, 1, got[0].Failed)
	require.False(t, got[0].Open)
	require.Equal(t, "agent-group", got[1].Kind)
	require.Len(t, got[1].Tools, 2)
	require.NotNil(t, got[1].Fleet)
	require.Equal(t, "1 command", got[2].Counts)
	require.True(t, got[2].Open, "a short run needs no opening")
}

func TestCallCountsNameAnUnknownTool(t *testing.T) {
	other := func(name string) Turn { return Turn{Tool: &ToolCall{Kind: ToolOther, Name: name}} }
	counts, _ := callCounts(i18n.English, []Turn{other("slack search"), other("slack search")})
	require.Equal(t, "2 slack search calls", counts)
	counts, _ = callCounts(i18n.English, []Turn{other("slack search"), other("notion fetch")})
	require.Equal(t, "2 other calls", counts)
}

func TestGroupTurnsThinkingDoesNotMergeWithTools(t *testing.T) {
	in := []Turn{
		{Role: "assistant", Kind: "thinking"},
		{Role: "tool", ToolName: "Read"},
		{Role: "assistant", Kind: "thinking"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 3, "thinking and tool runs must each get their own group")
	require.Equal(t, "thinking-group", got[0].Kind)
	require.Equal(t, "tool-group", got[1].Kind)
	require.Equal(t, "thinking-group", got[2].Kind)
}

func TestGroupTurnsInsertsDividerOnLongGap(t *testing.T) {
	base := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	in := []Turn{
		{Role: "user", Ts: base},
		{Role: "assistant", Ts: base.Add(2 * time.Second)},
		// 2-minute gap → divider expected.
		{Role: "assistant", Ts: base.Add(2 * time.Minute)},
		{Role: "assistant", Ts: base.Add(2*time.Minute + 5*time.Second)},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 5)
	require.Equal(t, "single", got[0].Kind)
	require.Equal(t, "single", got[1].Kind)
	require.Equal(t, "divider", got[2].Kind)
	require.Equal(t, "Worked for 1m 58s", got[2].Summary)
	require.Equal(t, "single", got[3].Kind)
	require.Equal(t, "single", got[4].Kind)
}

func TestGroupTurnsNoDividerBelowThreshold(t *testing.T) {
	base := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	in := []Turn{
		{Role: "user", Ts: base},
		{Role: "assistant", Ts: base.Add(5 * time.Second)},
		{Role: "user", Ts: base.Add(20 * time.Second)},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 3, "no divider when all gaps are below DividerThreshold")
	for _, g := range got {
		require.NotEqual(t, "divider", g.Kind)
	}
}

func TestGroupTurnsNoDividerForZeroTimestamps(t *testing.T) {
	// Test inputs without Ts (the fixtures used by the older tests in
	// this file) must not synthesize dividers — the gap is undefined.
	in := []Turn{{Role: "user"}, {Role: "assistant"}, {Role: "user"}}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 3)
	for _, g := range got {
		require.NotEqual(t, "divider", g.Kind)
	}
}

func TestGroupTurnsDividerSitsAfterPendingGroups(t *testing.T) {
	base := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	in := []Turn{
		{Role: "tool", ToolName: "Read", Ts: base},
		{Role: "tool", ToolName: "Read", Ts: base.Add(time.Second)},
		// 90s gap → divider must appear AFTER the tool-group, not
		// inside it.
		{Role: "assistant", Ts: base.Add(90 * time.Second)},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 3)
	require.Equal(t, "tool-group", got[0].Kind)
	require.Equal(t, "divider", got[1].Kind)
	require.Equal(t, "single", got[2].Kind)
}

func TestGroupTurnsTellsWorkFromWaitingForThePerson(t *testing.T) {
	base := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	after := func(gap time.Duration, next Turn) string {
		next.Ts = base.Add(gap)
		for _, g := range GroupTurns(i18n.English, []Turn{{Role: "assistant", Ts: base}, next}) {
			if g.Kind == "divider" {
				return g.Summary
			}
		}
		return ""
	}
	person := Turn{Role: "user"}
	require.Empty(t, after(9*time.Minute, person))
	require.Equal(t, "3h 5m later", after(3*time.Hour+5*time.Minute, person))
	require.Equal(t, "3h 5m later", after(3*time.Hour+5*time.Minute, Turn{Role: "tool", Tool: &ToolCall{Kind: ToolAsk}}), "the answer to a question")
	require.Empty(t, after(time.Minute, Turn{Role: "tool", ToolName: "ExitPlanMode", Tool: &ToolCall{Kind: ToolPlan}}))
	require.Equal(t, "2h later", after(2*time.Hour, Turn{Role: "user", Notice: &Notice{WithPrompt: true}}))
	require.Equal(t, "Worked for 2h", after(2*time.Hour, Turn{Role: "user", Notice: &Notice{}}), "background work that ended")
	require.Equal(t, "Worked for 40s", after(40*time.Second, Turn{Role: "tool", Tool: &ToolCall{Kind: ToolRun}}))
}

func TestGroupTurnsFoldsNotices(t *testing.T) {
	notice := Turn{Role: "user", Notice: &Notice{Name: "Subagent"}}
	got := GroupTurns(i18n.English, []Turn{{Role: "tool", ToolName: "Read"}, notice, notice, {Role: "assistant"}, notice, notice, notice, notice, {Role: "user"}})
	require.Len(t, got, 5)
	require.Equal(t, "notice-group", got[1].Kind)
	require.Len(t, got[1].Tools, 2)
	require.True(t, got[1].Open)
	require.Equal(t, "notice-group", got[3].Kind)
	require.Equal(t, "4 automatic messages", got[3].Summary)
	require.False(t, got[3].Open)
	require.Equal(t, "single", got[4].Kind)
}

func TestGroupTurnsPreservesOrderWithinTools(t *testing.T) {
	in := []Turn{
		{Role: "tool", ToolName: "Read", Body: "a"},
		{Role: "tool", ToolName: "Read", Body: "b"},
		{Role: "tool", ToolName: "Read", Body: "c"},
	}
	got := GroupTurns(i18n.English, in)
	require.Len(t, got, 1)
	require.Equal(t, "a", string(got[0].Tools[0].Body))
	require.Equal(t, "b", string(got[0].Tools[1].Body))
	require.Equal(t, "c", string(got[0].Tools[2].Body))
}
