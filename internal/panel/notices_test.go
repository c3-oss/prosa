package panel

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
	"github.com/c3-oss/prosa/internal/sessiontext"
)

func displayed(role, content string) render.Turn {
	return buildDisplayTurns(context.Background(), en, []*prosav1.Turn{{Role: role, Content: content}}, "")[0]
}

func TestMessagesNobodyTypedBecomeLines(t *testing.T) {
	t.Parallel()
	got := displayed("user", "<task-notification>\n<status>completed</status>\n<summary>Agent \"Read the docs\" finished</summary>\n<result>All **clear**.</result>\n</task-notification>")
	require.Equal(t, &render.Notice{Icon: render.ToolAgent, Name: "Subagent", Detail: "Read the docs", Note: "finished", Written: true}, got.Notice)
	require.Equal(t, "<p>All <strong>clear</strong>.</p>\n", string(got.Body))

	got = displayed("user", "<task-notification>\n<status>failed</status>\n<summary>Background command \"Run the tests\" failed with exit code 2</summary>\n</task-notification>")
	require.Equal(t, &render.Notice{Icon: render.ToolRun, Name: "Background command", Detail: "Run the tests", Failed: "exit 2"}, got.Notice)
	require.Empty(t, got.Body, "the line says all of it")

	got = displayed("user", `<subagent_notification>{"agent_path":"/root/review","status":{"completed":"{\"verdict\":\"approve\"}"}}</subagent_notification>`)
	require.Contains(t, string(got.Body), `<span class="tag" title="Verdict">approve</span>`)
	require.NotEmpty(t, got.Source)

	got = displayed("user", "<local-command-stdout>Set model to Opus</local-command-stdout>")
	require.Equal(t, "Set model to Opus", got.Notice.Detail)
	require.Empty(t, got.Body)
	got = displayed("user", "<local-command-stdout>one\ntwo <b></local-command-stdout>")
	require.Equal(t, "one", got.Notice.Detail)
	require.Equal(t, "one<br>\ntwo &lt;b&gt;", string(got.Body))

	require.Nil(t, displayed("user", "Fix the retry.").Notice)
	require.Nil(t, displayed("assistant", "[Request interrupted by user]").Notice)
}

func TestEveryNoticeHasALook(t *testing.T) {
	t.Parallel()
	for _, kind := range []sessiontext.NoticeKind{
		sessiontext.NoticeAgent, sessiontext.NoticeCommand, sessiontext.NoticeMonitor, sessiontext.NoticeWorkflow, sessiontext.NoticeTask,
		sessiontext.NoticeStopped, sessiontext.NoticeSummary, sessiontext.NoticeApproval, sessiontext.NoticeHook, sessiontext.NoticeSkill,
		sessiontext.NoticeSchedule, sessiontext.NoticeOutput, sessiontext.NoticeContext,
	} {
		turn := render.Turn{}
		describeNotice(i18n.English, &turn, sessiontext.Notice{Kind: kind})
		require.NotEmpty(t, turn.Notice.Name, kind)
		require.NotEmpty(t, turn.Notice.Icon, kind)
	}
	require.Len(t, noticeLooks, 13)
}

func TestAnswersToQuestionsReadAsText(t *testing.T) {
	t.Parallel()
	got := displayed("user", `<send_user_message_question_reply>[{"question":"Which <one>?","answer":"The first","questionItemId":"q1"}]</send_user_message_question_reply>`)
	require.Nil(t, got.Notice, "the person wrote it")
	require.Equal(t, `<span class="asked">Which &lt;one&gt;?</span><span class="answered">The first</span>`, string(got.Body))
	got = displayed("user", `<send_user_message_question_reply>nothing to read</send_user_message_question_reply>`)
	require.Contains(t, string(got.Body), "nothing to read")
}

func TestAReportInJSONReadsAsFields(t *testing.T) {
	t.Parallel()
	got := buildDisplayTurns(t.Context(), en, []*prosav1.Turn{{Role: "tool", ToolName: "Agent", Content: `{"status":"failed","reason":"no access"}`}}, "")[0]
	require.Contains(t, string(got.Body), `<span class="tag is-bad" title="Status">failed</span>`)
	require.NotEmpty(t, got.Source)
}

func TestALongTitleOpensWhole(t *testing.T) {
	t.Parallel()
	got := displayed("user", "<task-notification><summary>Agent \"Review\n[the]: https://example.org/part\" finished</summary><status>completed</status><result>{\"verdict\":\"approve\"}</result></task-notification>")
	require.Equal(t, "Review", got.Notice.Detail)
	require.Contains(t, string(got.Body), "[the]: https://example.org/part</p>")
	require.Contains(t, string(got.Body), `title="Verdict"`)
	require.NotEmpty(t, got.Source)
}

func TestThoughtsAreNoAnswers(t *testing.T) {
	t.Parallel()
	got := buildDisplayTurns(t.Context(), en, []*prosav1.Turn{{Role: "assistant", Kind: "thinking", Content: `{"note":"check the store"}`}}, "")[0]
	require.Empty(t, got.Source, "a thought has no place for it")
	require.Contains(t, string(got.Body), "note")
}
