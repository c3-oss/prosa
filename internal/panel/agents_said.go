package panel

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// The server and the machines speak English, and what they say is stored that
// way. The panel knows their own sentences and says them in the language of the
// reader. What an agent, git or the system said stays as it is.

// said is a list of sentences with placeholders. Of these, {usd} is a sum, {n}
// a number, {doing} what a run does, {freedom} what it may do, {what} a part of a
// form, and {files} are names or what git says instead. A command or a reason at
// the end of a sentence goes without the period that the machine puts after it.
type said func() []saying

type saying struct {
	msg   string
	form  *regexp.Regexp
	names []string
}

var saidPlace = regexp.MustCompile(`\{(\w+)\}`)

func sayings(msgs ...string) said {
	return sync.OnceValue(func() []saying {
		out := make([]saying, 0, len(msgs))
		for _, msg := range msgs {
			whole := i18n.Plain(msg)
			text, form, at, end := strings.TrimSuffix(whole, "."), "(?s)^", 0, "$"
			if text != whole || strings.HasSuffix(text, "{command}") || strings.HasSuffix(text, "{why}") {
				end = `\.?$`
			}
			one := saying{msg: msg}
			for _, m := range saidPlace.FindAllStringSubmatchIndex(text, -1) {
				name := text[m[2]:m[3]]
				form += regexp.QuoteMeta(text[at:m[0]])
				switch name {
				case "usd":
					form += `\$(\d+(?:\.\d+)?)`
				case "n":
					form += `(\d+)`
				default:
					form += `(.+?)`
				}
				one.names, at = append(one.names, name), m[1]
			}
			one.form = regexp.MustCompile(form + regexp.QuoteMeta(text[at:]) + end)
			out = append(out, one)
		}
		return out
	})
}

// in finds text in the list.
func (s said) in(l *i18n.Locale, text string) (string, bool) {
	for _, one := range s() {
		found := one.form.FindStringSubmatch(text)
		if found == nil {
			continue
		}
		args := make([]any, 0, 2*len(one.names))
		for i, name := range one.names {
			var value any = found[i+1]
			switch name {
			case "usd":
				v, _ := strconv.ParseFloat(found[i+1], 64)
				value = l.USD(v)
			case "doing":
				value = activities.within(l, found[i+1])
			case "refusal":
				value = problems.within(l, found[i+1])
			case "what":
				value = fields.within(l, found[i+1])
			case "freedom":
				value = freedomName(l, found[i+1])
			case "files":
				value = conflicts.within(l, found[i+1])
			}
			args = append(args, name, value)
		}
		return l.T(one.msg, args...), true
	}
	return "", false
}

// within says a sentence of the list that stands inside another one.
func (s said) within(l *i18n.Locale, text string) string {
	first, _ := utf8.DecodeRuneInString(text)
	if words, ok := s.in(l, i18n.Upper(text)); ok {
		if unicode.IsLower(first) {
			first, size := utf8.DecodeRuneInString(words)
			words = string(unicode.ToLower(first)) + words[size:]
		}
		return words
	}
	return text
}

func (s said) or(l *i18n.Locale, text string) string {
	if l == i18n.English || text == "" {
		return text
	}
	if words, ok := s.in(l, text); ok {
		return words
	}
	return text
}

var activities = sayings(
	i18n.Msg("{doing} · quiet for {n} min"),
	i18n.Msg("Getting ready"),
	i18n.Msg("Starting {agent}"),
	i18n.Msg("Making a copy of the project"),
	i18n.Msg("Thinking"),
	i18n.Msg("Writing"),
	i18n.Msg("Planning"),
	i18n.Msg("Working // a run"),
	i18n.Msg("Running {line}"),
	i18n.Msg("Changing files"),
	i18n.Msg("Changing {file}"),
	i18n.Msg("Reading {file}"),
	i18n.Msg("Searching for {pattern}"),
	i18n.Msg("Searching the web"),
	i18n.Msg("Searching the web {query}"),
	i18n.Msg("Asking a helper agent:"),
	i18n.Msg("Asking a helper agent: {task}"),
	i18n.Msg("Using {tool}"),
	i18n.Msg("The service is busy, trying again"),
	i18n.Msg("Waiting for its turn"),
	i18n.Msg("Stopping"),
	i18n.Msg("Saving the conversation"),
	i18n.Msg("Bringing the changes into the project"),
	i18n.Msg("Putting the changes on a branch"),
	i18n.Msg("Throwing the changes away"),
)

// problems are why something did not start, did not end well or was refused.
var problems = sayings(
	// how a run ended
	i18n.Msg("Stopped at its limit of {usd}. Reply to let it go on for as much again."),
	i18n.Msg("Stopped, because this machine has spent its {usd} for today."),
	i18n.Msg("The runner on this machine was turned off. What was said is saved, and you can go on from here."),
	i18n.Msg("The runner on this machine stopped in the middle. What was said is saved, and you can go on from here."),
	i18n.Msg("{agent} is not signed in on this machine. Run there: {command}. Then reply here to go on."),
	i18n.Msg("{agent} ended without an answer."),
	i18n.Msg("{agent} did not start: {why}"),
	i18n.Msg("Prosa could not start the agent: {why}"),
	i18n.Msg("The session could not be read: {why}"),
	i18n.Msg("{agent} answered with something prosa does not understand, so it was stopped. What it did until then is saved."),
	i18n.Msg("Your last message was not sent, because the run was stopped."),
	i18n.Msg("Your last message was not sent, because the run ended before it."),
	i18n.Msg("Your last message was not sent, because it waited for its machine for more than 12 hours."),
	i18n.Msg("This waited for its machine for more than 12 hours, so it did not start by itself."),
	i18n.Msg("The machine that this waited for was taken off the list, so it did not start."),
	i18n.Msg("The machine with these changes was taken off the list before it did this."),
	i18n.Msg("Its machine is not on the list any more, so nobody knows how this ended."),
	i18n.Msg("Your last message was not sent, because its machine was taken off the list."),
	i18n.Msg("This was on its way when its machine was taken off the list. It may have started there, so look there before you ask for it again."),
	i18n.Msg("This was sent more than 12 hours ago, and its machine did not say that it has it. It may have started there, so look there before you ask for it again."),
	i18n.Msg("It did not work, and nobody said why."),
	// what a machine has and allows
	i18n.Msg("{agent} is here but does not start. Run there: {command}"),
	i18n.Msg("{agent} is not signed in on this machine. Run there: {command}"),
	i18n.Msg("{agent} is not installed on this machine any more."),
	i18n.Msg("{agent} does not have this conversation on this machine any more, so it cannot go on with it. Start a new run that knows what was said: open the session and choose Continue."),
	i18n.Msg("Somebody is using this session on that machine right now. Close it there first."),
	i18n.Msg("This session took place in a folder that is not open to prosa on this machine."),
	i18n.Msg("{folder} is not open to prosa on this machine any more. To change that, run there: {command}"),
	i18n.Msg("{folder} is not open to prosa on this machine. Run there: {command}"),
	i18n.Msg("{folder} is not open to prosa on {machine}. Run there: {command}"),
	i18n.Msg("{folder} is not on this machine any more."),
	i18n.Msg("This machine lets agents only look now, so nothing changes here. To change that, run there: {command}"),
	i18n.Msg("This machine does not allow the agent {agent}."),
	i18n.Msg(`This machine allows no more freedom than "{freedom}". To change that, run there: {command}`),
	i18n.Msg("This machine has spent its {usd} for today. To change that, run there: {command}"),
	i18n.Msg("This machine does not take runs. Run there: {command}"),
	i18n.Msg("{machine} does not offer this agent."),
	i18n.Msg(`This agent has no effort called "{effort}".`),
	i18n.Msg(`{agent} has no effort called "{effort}".`),
	i18n.Msg(`This agent has no profile called "{profile}".`),
	i18n.Msg("{agent} has no profile called {profile} on this machine."),
	i18n.Msg("This does not look like the name of a model."),
	i18n.Msg(`"{model}" does not look like the name of a model.`),
	i18n.Msg("{machine} allows up to {usd} per run."),
	i18n.Msg("{machine} does not allow this much freedom. To change that, run there: {command}"),
	i18n.Msg("{machine} does not allow what {agent} may do on this card. Choose {freedom}, or run there: {command}"),
	// copies and branches
	i18n.Msg("This project has no commit yet, so there is nothing to make a copy of. Commit something first, or work in the folder itself."),
	i18n.Msg("{folder} is not in the last commit, so it is not in a copy. Commit it first, or work in the folder itself."),
	i18n.Msg("Git cannot open the project of {folder}, so there is no copy to work in. See what it says there: {command}"),
	i18n.Msg("Git could not make a copy of the project: {why}"),
	i18n.Msg("Git could not show the branch {branch}: {why}"),
	i18n.Msg("The git settings of {project} changed during the run, and they can start programs. So prosa does not touch it. Look at .git/config there."),
	i18n.Msg("The git settings of {project} start programs, so a run that only looks cannot open the branch {branch}. Reply with Edit instead."),
	i18n.Msg("The folder {folder} is a git project of its own, and its work is only in this copy. Ask the agent to make plain files of it, or take it out of {copy} yourself."),
	i18n.Msg("The changes do not fit the project, and git could not undo the try: {why}"),
	i18n.Msg("The project is not on a branch right now. Leave the changes as a branch instead."),
	i18n.Msg("The project is in the middle of a merge. Finish that first."),
	i18n.Msg("The project is on {now} now, and you chose to merge into {branch}, so nothing was merged. Decide again."),
	i18n.Msg("The project was on {branch} when this began, and that is not where it is now, so nothing was brought in. Decide again."),
	i18n.Msg("Prosa could not write down what it was about to do, so nothing was brought in: {why}"),
	i18n.Msg("The project has its own {file}, which is not in git, and these changes bring theirs. Move yours away first, or leave this as a branch."),
	i18n.Msg("The project changed in the same places since this work began ({files}). Ask the agent to bring its work up to date with {branch}, or keep it on a branch."),
	i18n.Msg("The project has changes that are not committed in the same files. Commit them first, or leave this as a branch."),
	i18n.Msg("The agent left its branch {branch} and went on somewhere else. Ask it to bring its work back to that branch."),
	// what the server refuses
	i18n.Msg("Write what the agent should do."),
	i18n.Msg("This text is too long. Put it in a file and name the file."),
	i18n.Msg("This text has characters that cannot be sent."),
	i18n.Msg("This session belongs to run {run}. Reply there."),
	i18n.Msg("The session to continue is not here."),
	i18n.Msg("The session to hand over is not here."),
	i18n.Msg("This session is on another machine. Hand it over as text instead."),
	i18n.Msg("A limit is an amount of dollars."),
	i18n.Msg("{model} is a model of another agent. Choose one of this agent."),
	i18n.Msg("This run has not started yet."),
	i18n.Msg("This run has started already."),
	i18n.Msg("Somebody changed this run in the meantime. Look at it before you save yours over it."),
	i18n.Msg("This run was sent to its machine, so it stays in the record."),
	i18n.Msg("This run is not working."),
	i18n.Msg("This question has been answered already."),
	i18n.Msg("What you wrote only goes along when you don't allow it. Take it away to allow this, or refuse."),
	i18n.Msg("Choose an answer, write your own, or let the agent decide."),
	i18n.Msg("The agent asks {n} things. Answer each, or let the agent decide."),
	i18n.Msg("This was decided already: {doing}."),
	i18n.Msg("There are no changes to settle."),
	i18n.Msg("Wait until the agent is done, or stop it first."),
	// what it refuses about cards
	i18n.Msg("The changes of this card are being put away. Try again in a moment."),
	i18n.Msg("Choose where the agents of this project work: a machine and a folder."),
	i18n.Msg("{agent} has the skill {skill}, which is not there any more. Take it away from the agent first."),
	i18n.Msg("{agent} is at work on this card. Stop it first."),
	i18n.Msg("Agents are at work on this card already."),
	i18n.Msg("{agent} is still at work on the machine that this board had before. Stop it and wait for its end, or ask another agent."),
	i18n.Msg("The changes of this card are on the machine that this board had before. Decide about them when it is back, or make a new card."),
	i18n.Msg("{machine}, which worked on this card before, has changes too, on the branch {branch}. They are not among the ones here."),
	i18n.Msg("This card was deleted while nobody knew if an agent had started on it. It had, so the card is back."),
	i18n.Msg("Somebody deleted the skill {name} in the meantime. If you still want it, make a new one."),
	i18n.Msg("Agents are at work on this card. Stop them first."),
	i18n.Msg("The changes of this card wait for a decision. Merge them or discard them first."),
	i18n.Msg("Agents are at work on this board. Stop them first."),
	i18n.Msg("Changes on this board wait for a decision. Merge them or discard them first."),
	i18n.Msg("Assign an agent to this card first."),
	i18n.Msg("The card has used its {n} turns. Allow more to let it go on."),
	i18n.Msg("The card has used its {usd}. Allow more to let it go on."),
	i18n.Msg("{agent} is not on this card."),
	i18n.Msg("A card has 1 to {n} turns."),
	i18n.Msg("The card stopped before this began."),
	i18n.Msg("Nobody is at work on this card."),
	i18n.Msg("The board of this card works somewhere else by now. Ask {agent} in a comment on the card."),
	// what a machine says about a card and its agents
	i18n.Msg("Stopped at its limit of {usd}."),
	i18n.Msg("The changes of this card are of another folder, {folder}. Decide about them first."),
	i18n.Msg("What this machine wrote down about the card {card} cannot be read: {why}"),
	i18n.Msg("This machine cannot tell which card this is for."),
	i18n.Msg("The skill {skill} brings files that can run, and nobody allowed them on this machine yet. Look at them and allow them there: {command}"),
	i18n.Msg("The skill {skill} is not what the server says it is, so it was refused."),
	i18n.Msg("A skill of this agent was refused: {refusal}"),
	i18n.Msg("The prompt of this agent is longer than prosa takes."),
	i18n.Msg("The files of this agent could not be written: {why}"),
	i18n.Msg("{agent} may only do {freedom} on this card. Choose that, or change it on the card."),
	i18n.Msg("Full lasts for the work that you start with it. Choose it when you start the card."),
	i18n.Msg("{card} has agents at work, or changes to decide about. Finish that before the board works somewhere else."),
	i18n.Msg("Wait until the agents are done, or stop them first."),
	i18n.Msg("{agent} has a newer conversation on {card}. Go on there."),
	i18n.Msg("This project has a board already: {board}."),
	i18n.Msg("This card is not there any more."),
	i18n.Msg("Somebody changed this card in the meantime. Look at it again before you save."),
	i18n.Msg("A card needs a limit of money, between $0.01 and $1000."),
	i18n.Msg("A card has room for {n} agents."),
	i18n.Msg("Choose at least one agent that starts now."),
	i18n.Msg("Write something first."),
	// what it refuses about agents and skills
	i18n.Msg("This agent is not there any more."),
	i18n.Msg("There is no agent called {name}."),
	i18n.Msg("There is no skill called {name}."),
	i18n.Msg("Somebody changed this agent in the meantime. Look at it again before you save."),
	i18n.Msg("Somebody changed this skill in the meantime. Look at it again before you save."),
	i18n.Msg("The effort or the profile has characters that cannot be used."),
	i18n.Msg("A skill cannot have the hidden file {file}."),
	i18n.Msg("{what} is missing."),
	i18n.Msg("{what} has up to {n} characters."),
	i18n.Msg("{what} is too long. It has room for {n} KB."),
	i18n.Msg("{what} has characters that cannot be shown."),
	i18n.Msg("{what} has characters that cannot be stored."),
	i18n.Msg("An agent cannot be called {name}."),
	i18n.Msg("There is an agent called {name} already."),
	i18n.Msg("An agent has up to 20 skills."),
	i18n.Msg("One of these skills is not there: {names}."),
	i18n.Msg("This agent is at work on a card. Stop it there first."),
	i18n.Msg("There is a skill called {name} already. Change that one, or use another name."),
	i18n.Msg("{names} has this skill. Take it away there first."),
	i18n.Msg("A skill has up to 1 MB."),
	i18n.Msg("A skill has up to {most} files, and this one has {n}."),
	i18n.Msg("A skill needs a file SKILL.md in its folder."),
	i18n.Msg("A skill cannot have a file called {file}."),
	i18n.Msg("The skill has two files called {file}."),
	i18n.Msg("{file} is a file and a folder in this skill."),
	i18n.Msg("A SKILL.md begins with --- and has its name and description before the next ---."),
	i18n.Msg("The name of a skill has small letters, digits and hyphens, such as release-notes."),
	i18n.Msg("The skill needs a description, which tells an agent when to use it."),
	i18n.Msg("The description of a skill has up to {n} characters."),
	i18n.Msg("The skill has a name and a description and says nothing else."),
)

// fields are what the server calls the parts of a form.
var fields = sayings(
	i18n.Msg("The name"),
	i18n.Msg("What it is for"),
	i18n.Msg("The prompt"),
)

// conflicts are the files that two sides changed.
var conflicts = sayings(
	i18n.Msg("Git could not merge them"),
	i18n.Msg("{names}, {n} more // files"),
)

// asks are what a machine calls the things an agent wants to do.
var asks = sayings(
	i18n.Msg("Run a command"),
	i18n.Msg("Change a file outside the project"),
	i18n.Msg("Change a protected file"),
	i18n.Msg("Read outside the project"),
	i18n.Msg("Read a page on the web"),
	i18n.Msg("Search the web"),
)

// otherTools is apart, because an agent may describe a command like this too.
var otherTools = sayings(i18n.Msg("Use {tool}"))

// grants are what "Always allow" covers.
var grants = sayings(
	i18n.Msg("commands that begin with {words}"),
	i18n.Msg("this exact command"),
	i18n.Msg("pages of {site}"),
	i18n.Msg("searches on the web"),
)

var moreDetail = i18n.Msg("(There is more. It is too long to show here.)")

// questionIn is q as the reader's language says it.
func questionIn(l *i18n.Locale, q *prosav1.RunQuestion) *prosav1.RunQuestion {
	if l == i18n.English {
		return q
	}
	q = proto.CloneOf(q)
	if q.Title = asks.or(l, q.Title); q.Tool != "Bash" {
		q.Title = otherTools.or(l, q.Title)
	}
	q.Rule = grants.or(l, q.Rule)
	if text, cut := strings.CutSuffix(q.Detail, moreDetail); cut {
		q.Detail = text + l.T(moreDetail)
	}
	return q
}

// refusal is what the server says when a request makes no sense, which is for
// the person who asked and not for the log.
func refusal(err error) (string, bool) {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return "", false
	}
	switch ce.Code() {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodePermissionDenied, connect.CodeAlreadyExists,
		connect.CodeAborted, connect.CodeResourceExhausted:
		return inWords(ce.Message()), true
	}
	return "", false
}

// refusalIn is a refusal in one sentence. One that the panel does not know is
// quoted.
func refusalIn(l *i18n.Locale, said string) string {
	if words, ok := knownRefusal(l, said); ok {
		return words
	}
	if said == "" {
		return l.T("That did not work")
	}
	return l.T("That did not work. The server says: {words}", "words", said)
}

func knownRefusal(l *i18n.Locale, said string) (string, bool) {
	if l == i18n.English && said != "" {
		return said, true
	}
	return problems.in(l, said)
}

// inWords makes a sentence of an error. A command at its end gets no period.
func inWords(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = i18n.Upper(s)
	if last := s[len(s)-1]; last != '.' && last != '?' && !strings.Contains(s[strings.LastIndexByte(s, '.')+1:], ": prosa ") {
		s += "."
	}
	return s
}
