package cli

import "github.com/spf13/cobra"

// newAgentsTopic is a page of help and not a command: `prosa help agents`.
func newAgentsTopic() *cobra.Command {
	return &cobra.Command{
		Use:   "agents",
		Short: "How scripts and AI agents find and read sessions",
		Long: `prosa keeps the sessions of the AI coding agents on this computer. Use it to learn what was
done before, why, and what came of it, whichever agent did it.

Find a session, then read it. The first characters of an id are enough:

  prosa search <words>                  sessions with all the words in one turn, best match first
  prosa --last 30d                      the sessions of this project, newest first
  prosa show <id> --text                the whole conversation, with numbered turns
  prosa show <id> --text --turns 12-20  a part of it, such as around the turn of a hit
  prosa show <id> --text --turns -3     how it ended
  prosa show <id> --around 87           the turn_id from search --json and its neighbors
  prosa show <id> --raw                 the original file, with the commands that tools ran
  prosa analytics usage                 totals; prosa analytics --help lists the reports

Nothing found? A listing covers this project and the last 7 days until you say otherwise:

  --all          every project
  --last 90d     further back; also --since and --between
  --project api  the projects with api in their name, path or git remote
  --agent codex  only one agent
  --branch main  sessions recorded on this branch
  --pr org/repo#7  sessions linked to a pull request
  --t3           sessions used by T3 Code on this computer
  --limit 50     more hits than the best 20 of a search, or fewer sessions

Without a terminal, a listing has one line per session, with a tab between the columns:

  prosa            started in UTC, device, agent, path, duration, prompt, id
  prosa search     id, agent, path, started in local time, role, text, turn
  prosa analytics  the first line names the columns
  prosa show <id>  the original file, which can be large; --text is easier to read

Use --turns with the local turn number. Use --around with turn_id from search --json.
For a remote hit, use --remote on both search and show.

Keep the output small and exact:

  --text --max-output-lines 8  show cuts every turn after 8 lines and says so
  --json                       data, one object per line; show prints one object
  2>/dev/null                  notes and errors go there, results never do

A failure exits with 1 and one line that begins with error:. Finding nothing exits with 0.
prosa never changes the files of an agent, and these commands only read.`,
	}
}
