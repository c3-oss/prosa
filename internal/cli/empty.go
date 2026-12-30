package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/store"
)

const day = 24 * time.Hour

// emptyNote says what found nothing, where it looked, and how to look further. Without a
// terminal no other line names the scope, and "nothing" would read as "it never happened".
// s is nil when the server was asked.
func emptyNote(ctx context.Context, s *store.Store, what string, w Window, scope ProjectScope, searched int) string {
	if scope.Project != "" && s != nil {
		known, err := s.ListSessionSummaries(ctx, store.SessionFilter{Until: time.Now().AddDate(100, 0, 0), ProjectMatch: &scope.Project, Limit: 1})
		if err == nil && len(known) == 0 {
			return fmt.Sprintf("no project matches %q; `prosa analytics projects --all --last 3650d` lists them", scope.Project)
		}
	}

	note := "no " + what + " " + WindowDescriptor(w)
	var wider []string
	switch {
	case scope.Label == "":
		note += " in any project"
	case scope.Project == "":
		wider = append(wider, "`--all` looks in every project")
		fallthrough
	default:
		note += " in " + scope.Label
	}
	switch {
	case searched == 1:
		note += " (1 session)"
	case searched > 1:
		note += fmt.Sprintf(" (%d sessions)", searched)
	}
	switch reach := w.Until.Sub(w.Since); {
	case w.HeatmapLabel != "" || reach >= 3650*day:
	case w.LastLabel == "":
		wider = append(wider, "an earlier `--since` looks further back")
	case reach >= 90*day:
		wider = append(wider, "`--last 3650d` goes back to the start")
	default:
		wider = append(wider, "`--last 90d` looks further back")
	}
	if len(wider) > 0 {
		note += "; " + strings.Join(wider, ", ")
	}
	return note
}

// noMatchNote is the emptyNote of a search. It says how many sessions had no match, and
// how the words of the query count.
func noMatchNote(ctx context.Context, s *store.Store, query string, w Window, scope ProjectScope, filter store.SessionFilter) string {
	what, searched := fmt.Sprintf("matches for %q", query), 0
	if s == nil {
		what += " on the server"
	} else if count, err := s.CountSessions(ctx, filter); err == nil {
		searched = count
	}
	note := emptyNote(ctx, s, what, w, scope, searched)
	if len(strings.Fields(query)) > 1 {
		if s == nil {
			note += "; the server looks for all words in one turn, try searching for each word separately"
		} else if !strings.ContainsAny(query, `"()`) && !strings.Contains(query, " OR ") {
			note += "; the words must all be in one turn, `OR` between them asks for any"
		}
	}
	return note
}
