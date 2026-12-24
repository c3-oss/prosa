package boards

import (
	"slices"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

// Next are the agents who go to work when a person starts a card, in their order:
// whoever began and did not get to the end, then those who have not begun, or
// everybody when all are done. goesOn says that the first one began before.
func Next(c *prosav1.Card) (list []*prosav1.CardAgent, goesOn bool) {
	add := func(is func(*prosav1.CardAgent) bool) {
		for _, a := range c.Agents {
			if is(a) && !slices.Contains(list, a) {
				list = append(list, a)
			}
		}
	}
	inTurn := func(a *prosav1.CardAgent) bool { return a.Starts != StartsAsked }
	add(func(a *prosav1.CardAgent) bool { return a.Name == c.WaitsAgent })
	add(func(a *prosav1.CardAgent) bool {
		return inTurn(a) && slices.Contains([]string{runs.Failed, runs.Interrupted, runs.Stopped}, a.State)
	})
	goesOn = len(list) > 0
	add(func(a *prosav1.CardAgent) bool { return a.Waits || a.RunId == "" && inTurn(a) })
	if len(list) == 0 {
		add(inTurn)
	}
	if len(list) == 0 {
		list = c.Agents
	}
	return list, goesOn
}
