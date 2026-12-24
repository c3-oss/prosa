package boards

import (
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

func TestAStartGoesOnWhereTheCardEnded(t *testing.T) {
	seat := func(name, starts, state string) *prosav1.CardAgent {
		a := &prosav1.CardAgent{AgentId: name, Name: name, Starts: starts, State: state}
		if state != "" {
			a.RunId = name + "-run"
		}
		return a
	}
	for name, c := range map[string]struct {
		stuck  string
		agents []*prosav1.CardAgent
		want   []string
		goesOn bool
	}{
		"nobody has begun":              {"", []*prosav1.CardAgent{seat("Mason", StartsNow, ""), seat("Rook", StartsAfter, ""), seat("Ines", StartsAsked, "")}, []string{"Mason", "Rook"}, false},
		"one is new":                    {"", []*prosav1.CardAgent{seat("Mason", StartsNow, runs.Done), seat("Rook", StartsAfter, "")}, []string{"Rook"}, false},
		"the first asked for help":      {"Mason", []*prosav1.CardAgent{seat("Mason", StartsNow, runs.Done), seat("Rook", StartsAfter, "")}, []string{"Mason", "Rook"}, true},
		"the first was stopped":         {"", []*prosav1.CardAgent{seat("Mason", StartsNow, runs.Stopped), seat("Rook", StartsAfter, "")}, []string{"Mason", "Rook"}, true},
		"the second failed":             {"Rook", []*prosav1.CardAgent{seat("Mason", StartsNow, runs.Done), seat("Rook", StartsAfter, runs.Failed)}, []string{"Rook"}, true},
		"all are done":                  {"", []*prosav1.CardAgent{seat("Mason", StartsNow, runs.Done), seat("Rook", StartsAfter, runs.Done), seat("Ines", StartsAsked, runs.Done)}, []string{"Mason", "Rook"}, false},
		"one that is asked was stopped": {"", []*prosav1.CardAgent{seat("Mason", StartsNow, runs.Done), seat("Ines", StartsAsked, runs.Stopped)}, []string{"Mason"}, false},
		"the first was deleted":         {"Mason", []*prosav1.CardAgent{{AgentId: "Mason", Name: "Mason", Starts: StartsNow, State: runs.Failed, RunId: "1", Removed: true}, seat("Rook", StartsAfter, "")}, []string{"Rook"}, false},
		"all start only when asked":     {"", []*prosav1.CardAgent{seat("Ines", StartsAsked, "")}, []string{"Ines"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			list, goesOn := Next(&prosav1.Card{WaitsAgentId: c.stuck, Agents: c.agents})
			var got []string
			for _, a := range list {
				got = append(got, a.Name)
			}
			require.Equal(t, c.want, got)
			require.Equal(t, c.goesOn, goesOn)
		})
	}
}
