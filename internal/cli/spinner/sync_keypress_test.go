package spinner

import (
	"io"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"
)

// Non-quit keystrokes must not freeze channel consumption — a frozen read
// would cause Run to hang indefinitely. See issue #83.
func TestSpinnerKeepsConsumingAfterKeyPress(t *testing.T) {
	ch := make(chan Update, 16)
	m := newModel([]Item{{Agent: "claude-code", Path: "/x.jsonl"}}, ch, Options{})

	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(io.Discard))

	type result struct {
		m   tea.Model
		err error
	}
	done := make(chan result, 1)
	go func() {
		fm, err := p.Run()
		done <- result{fm, err}
	}()

	key := func() { p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}}) }

	key()
	ch <- Update{Phase: PhaseLocal, Begin: true, Total: 1, Verb: "importing"}
	key()
	ch <- Update{Phase: PhaseLocal, Index: 0, Started: true}
	key()
	ch <- Update{Phase: PhaseLocal, Index: 0} // per-item done
	key()
	ch <- Update{Phase: PhaseLocal, Done: true, Verb: "imported"}

	select {
	case r := <-done:
		require.NoError(t, syncResult(r.m, r.err))
		fm := r.m.(model)
		require.Equal(t, 1, fm.local.done, "import update after keypress must be consumed")
		require.True(t, fm.local.finished)
	case <-time.After(5 * time.Second):
		p.Kill()
		t.Fatal("spinner froze after a keypress: channel updates were not consumed")
	}
}

func TestExternalQuitCancelsAnUnfinishedSync(t *testing.T) {
	ch := make(chan Update)
	defer close(ch)
	m := newModel(nil, ch, Options{RemoteEnabled: true})
	local, _ := m.Update(Update{Phase: PhaseLocal, Done: true})
	p := tea.NewProgram(local, tea.WithInput(nil), tea.WithOutput(io.Discard))
	go p.Quit() // SIGTERM also delivers QuitMsg while waiting for the server.
	require.ErrorIs(t, syncResult(p.Run()), ErrCanceled)
}
