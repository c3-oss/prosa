package sessiontext

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseNotice(t *testing.T) {
	t.Parallel()
	task := func(status, summary, rest string) string {
		return "<task-notification>\n<task-id>b41</task-id>\n<status>" + status + "</status>\n<summary>" + summary + "</summary>\n" + rest + "\n</task-notification>"
	}
	instructions := "# AGENTS.md instructions for /work/app\n\n<INSTRUCTIONS>\nWrite </INSTRUCTIONS> at the end.\n</INSTRUCTIONS>"
	environment := "<environment_context>\n  <cwd>/work/app</cwd>\n</environment_context>"
	for name, tc := range map[string]struct {
		in   string
		want Notice
	}{
		"command": {
			task("completed", `Background command "Run the tests" completed (exit code 0)`, ""),
			Notice{Kind: NoticeCommand, Title: "Run the tests", State: NoticeDone},
		},
		"command that failed": {
			task("failed", `Background command "Run the tests" failed with exit code 2`, ""),
			Notice{Kind: NoticeCommand, Title: "Run the tests", State: NoticeFailed, Exit: "2"},
		},
		"stopped command": {
			task("killed", `Background command "Serve &quot;docs&quot;" was stopped`, ""),
			Notice{Kind: NoticeCommand, Title: `Serve "docs"`, State: NoticeHalted},
		},
		"agent with a report": {
			task("completed", `Agent "Read the "retry" code" finished`, "<note>n</note>\n<result>It ends in </result> here.</result>\n<usage></usage>"),
			Notice{Kind: NoticeAgent, Title: `Read the "retry" code`, State: NoticeDone, Text: "It ends in </result> here."},
		},
		"agent that failed": {
			task("failed", `Agent "Read" failed: no progress for 600s`, "<result>Half of it.</result>"),
			Notice{Kind: NoticeAgent, Title: "Read", State: NoticeFailed, Text: "no progress for 600s\n\nHalf of it."},
		},
		"agent that waits": {
			task("completed", `Agent "Read" is waiting on its own background work`, ""),
			Notice{Kind: NoticeAgent, Title: "Read", State: NoticeWaiting},
		},
		"monitor": {
			"<task-notification>\n<task-id>m1</task-id>\n<summary>Monitor event: \"CI\"</summary>\n<event>build passed</event>\nIf this matters, say so.\n</task-notification>",
			Notice{Kind: NoticeMonitor, Title: "CI", Text: "build passed"},
		},
		"unknown wording": {
			task("stopped", "No completion record was found.", ""),
			Notice{Kind: NoticeTask, Title: "No completion record was found.", State: NoticeHalted},
		},
		"codex subagent": {
			"<subagent_notification>\n{\"agent_path\":\"/root/review_api\",\"status\":{\"completed\":\"All good.\"}}\n</subagent_notification>",
			Notice{Kind: NoticeAgent, Title: "review_api", State: NoticeDone, Text: "All good."},
		},
		"codex subagent that failed": {
			`<subagent_notification>{"agent_id":"01","status":{"errored":"no credit"}}</subagent_notification>`,
			Notice{Kind: NoticeAgent, State: NoticeFailed, Text: "no credit"},
		},
		"codex subagent shut down": {
			`<subagent_notification>{"agent_path":"/root/a","status":"shutdown"}</subagent_notification>`,
			Notice{Kind: NoticeAgent, Title: "a", State: NoticeHalted},
		},
		"schedule": {
			cronOpening + ". Answer \"[SILENT]\" when there is nothing.]\n\nList the failed orders.\nBe brief.",
			Notice{Kind: NoticeSchedule, Title: "List the failed orders.", Text: cronOpening + ". Answer \"[SILENT]\" when there is nothing.]\n\nList the failed orders.\nBe brief."},
		},
		"schedule with a skill": {
			`[IMPORTANT: The user has invoked the "report" skill.]` + "\nHow to report.\n" + skillRequest + " " + cronOpening + ".]\n\nList the failed orders.",
			Notice{Kind: NoticeSchedule, Title: "List the failed orders.", Text: `[IMPORTANT: The user has invoked the "report" skill.]` + "\nHow to report.\n" + skillRequest + " " + cronOpening + ".]\n\nList the failed orders."},
		},
		"skill": {
			`[IMPORTANT: The user has invoked the "report" skill.]` + "\nHow to report.",
			Notice{Kind: NoticeSkill, Title: "report", Text: `[IMPORTANT: The user has invoked the "report" skill.]` + "\nHow to report."},
		},
		"summary with nothing below": {
			compactOpening + "\nGoal.\n--- END OF CONTEXT SUMMARY — " + compactEnding,
			Notice{Kind: NoticeSummary, Text: compactOpening + "\nGoal.\n--- END OF CONTEXT SUMMARY — " + compactEnding},
		},
		"codex subagent in a shape of its own": {
			`<subagent_notification>{"agent_path":"/root/a","status":{"completed":{"answer":"done"}}}</subagent_notification>`,
			Notice{Kind: NoticeAgent, Title: "a", Text: `{"agent_path":"/root/a","status":{"completed":{"answer":"done"}}}`},
		},
		"fork alone": {
			"<fork-boilerplate>You are a fork.</fork-boilerplate>",
			Notice{Kind: NoticeContext, Text: "<fork-boilerplate>You are a fork.</fork-boilerplate>"},
		},
		"interrupted":       {"[Request interrupted by user for tool use]", Notice{Kind: NoticeStopped}},
		"codex interrupted": {"<turn_aborted>\nThe user interrupted the previous turn.\n</turn_aborted>", Notice{Kind: NoticeStopped}},
		"hook":              {`<hook_prompt hook_run_id="1">Run the linter.</hook_prompt>`, Notice{Kind: NoticeHook, Text: "Run the linter."}},
		"command output":    {"<local-command-stdout>\x1b[1mSet model\x1b[22m</local-command-stdout>", Notice{Kind: NoticeOutput, Text: "Set model"}},
		"instructions":      {instructions + "\n" + environment, Notice{Kind: NoticeContext, Text: instructions + "\n" + environment}},
		"context of Cursor": {
			"<user_info>\nOS: linux\n</user_info>\n<mcp_instructions description=\"How to use them\">\nNone.\n</mcp_instructions>",
			Notice{Kind: NoticeContext, Text: "<user_info>\nOS: linux\n</user_info>\n<mcp_instructions description=\"How to use them\">\nNone.\n</mcp_instructions>"},
		},
		"cut instructions": {"# AGENTS.md instructions for /work\n\n<INSTRUCTIONS>\nWrite", Notice{Kind: NoticeContext, Text: "# AGENTS.md instructions for /work\n\n<INSTRUCTIONS>\nWrite"}},
	} {
		got, ok := ParseNotice(tc.in)
		require.True(t, ok, name)
		require.Equal(t, tc.want, got, name)
	}
	for _, opening := range []string{
		"This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion.",
		compactOpening + " Earlier turns were compacted.", "The following is the Codex agent history added since your last approval assessment.",
	} {
		got, ok := ParseNotice(opening)
		require.True(t, ok, opening)
		require.Equal(t, opening, got.Text)
	}
}

func TestWhatAPersonWroteIsNoNotice(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"", "Fix the retry.", "[Request interrupted by user] why did you stop?",
		"Why do I see this?\n<task-notification><summary>x</summary></task-notification>",
		"<task-notification><summary>x</summary></task-notification> what is this?",
		"<environment_context>\n<cwd>/a</cwd>\n</environment_context>\nFix the retry.",
		"<system-reminder>Today is Monday.</system-reminder>\nFix the retry.",
		"<command-name>/model</command-name>\n<local-command-stdout>Set model</local-command-stdout>",
		"<div>center this</div>", "<skill> is what tag?",
		"<turn_aborted>\n</turn_aborted>\nPlease retry\n<turn_aborted>\n</turn_aborted>",
		"<task-notification><summary>A</summary></task-notification>\nPlease retry\n<task-notification><summary>B</summary></task-notification>",
		"<INSTRUCTIONS>First</INSTRUCTIONS>\nFix the retry.\n<INSTRUCTIONS>Last</INSTRUCTIONS>",
		"This session is being continued from a previous conversation. Can you audit my patch?",
		"<system-reminder>Keep me</system-reminder>\n<local-command-stdout>ok</local-command-stdout>",
		"# AGENTS.md instructions are ignored, why?", "# AGENTS.md instructions\nPlease shorten them.",
		compactOpening + "\nGoal.\n--- END OF CONTEXT SUMMARY — " + compactEnding + "\n\nFix the retry.",
		compactOpening + "\nGoal.\n--- END OF CONTEXT SUMMARY — " + compactEnding + "\n\nWhy does it end with: " + compactEnding,
		"[CONTEXT COMPACTION BUG] Please fix the retry.",
		"<INSTRUCTIONS>First</INSTRUCTIONS>\nFix the retry.\n<INSTRUCTIONS>\nLast\n</INSTRUCTIONS>",
		"<rules is missing its bracket. Please fix it before </rules>",
		strings.Repeat("<INSTRUCTIONS>x</INSTRUCTIONS>", 10_000),
		`[IMPORTANT: The user has invoked the "report" skill.]` + "\nHow to report.\n" + skillRequest + " only for today",
	} {
		_, ok := ParseNotice(s)
		require.False(t, ok, s)
	}
}

func TestParseUserMessageTakesOutWhatToolsAdd(t *testing.T) {
	t.Parallel()
	m := ParseUserMessage("<fork-boilerplate>You are a fork.</fork-boilerplate>\nRead the docs.")
	require.Equal(t, "Read the docs.", m.Body)
	require.Equal(t, []string{"You are a fork."}, m.Reminders)
	m = ParseUserMessage(compactOpening + "\nGoal.\n--- END OF CONTEXT SUMMARY — " + compactEnding + "\n\nFix the <b>retry</b>.")
	require.Equal(t, "Fix the <b>retry</b>.", m.Body)
	require.Len(t, m.Reminders, 1)
	m = ParseUserMessage("<recommended_plugins>none</recommended_plugins>\n# AGENTS.md instructions for /work\n<INSTRUCTIONS>Be brief.</INSTRUCTIONS>\nRead the docs.")
	require.Equal(t, "Read the docs.", m.Body)
	require.Equal(t, "Be brief.", m.Instructions)
	m = ParseUserMessage("# AGENTS.md instructions need a rewrite\n<INSTRUCTIONS>Be brief.</INSTRUCTIONS>\nKeep examples.")
	require.Equal(t, "# AGENTS.md instructions need a rewrite\n\nKeep examples.", m.Body)
	for _, quoted := range []string{
		"Delete `<system_reminder>foo</system_reminder>` from the tests.",
		"<system_reminder>foo</system_reminder> is the exact input. Please parse it.",
	} {
		require.Equal(t, quoted, ParseUserMessage(quoted).Body)
	}
	m = ParseUserMessage("Keep this unchanged:\n# AGENTS.md instructions for /demo\n<INSTRUCTIONS>Be brief.</INSTRUCTIONS>")
	require.Equal(t, "Keep this unchanged:\n# AGENTS.md instructions for /demo", m.Body)
}
