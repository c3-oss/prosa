// Package runs has the words that the server, the runner, the CLI and the
// panel share about runs.
package runs

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// How much freedom an agent gets.
const (
	Look = "look" // reads and answers
	Edit = "edit" // changes files and asks before commands
	Full = "full" // never asks
)

// How a run stands.
const (
	Saved       = "saved"
	Queued      = "queued"
	Running     = "running"
	Waiting     = "waiting" // for an answer
	Done        = "done"
	Failed      = "failed"
	Stopped     = "stopped"
	Interrupted = "interrupted" // the runner or its machine went away
)

// What became of the changes a run made in a copy of its own.
const (
	ReviewOpen      = "open"
	ReviewKept      = "kept"
	ReviewBranched  = "branched"
	ReviewDiscarded = "discarded"
)

// Orders for a machine.
const (
	OrderStart   = "start"
	OrderStop    = "stop"
	OrderAnswer  = "answer"
	OrderKeep    = "keep"
	OrderBranch  = "branch"
	OrderDiscard = "discard"
)

const (
	Permission = "permission"
	Choice     = "choice"
)

// StartWaits is how long a start may wait for a machine that is away. An old
// request should not start by itself when a laptop opens days later.
const StartWaits = 12 * time.Hour

var freedoms = []string{Look, Edit, Full}

// ValidFreedom reports whether f is a freedom.
func ValidFreedom(f string) bool { return slices.Contains(freedoms, f) }

// Within reports whether want is no more freedom than most. An unknown word on
// either side is never within.
func Within(want, most string) bool {
	w, m := slices.Index(freedoms, want), slices.Index(freedoms, most)
	return w >= 0 && m >= 0 && w <= m
}

// Ended reports whether nothing more happens in this state by itself.
func Ended(state string) bool {
	switch state {
	case Done, Failed, Stopped, Interrupted:
		return true
	}
	return false
}

// NeedsYou reports whether a run waits for an answer, or for a decision about
// what it changed.
func NeedsYou(state, review string) bool {
	return state == Waiting || review == ReviewOpen && Ended(state)
}

// Title is the first line of a prompt, cut at a word.
func Title(prompt string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	line = strings.Join(strings.Fields(line), " ")
	const most = 120
	r := []rune(line)
	if len(r) <= most {
		return line
	}
	cut := string(r[:most])
	if i := strings.LastIndexByte(cut, ' '); i > most/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

// Below reports whether path is dir or inside it. Both are clean and absolute.
func Below(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

var model = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99})?$`)

// ValidModel reports whether name can be the name of a model. An empty one
// leaves the choice to the agent.
func ValidModel(name string) bool { return model.MatchString(name) }
