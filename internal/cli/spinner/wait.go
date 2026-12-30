package spinner

import (
	"errors"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

// Waiting is one animated line for a step that somebody else has to finish.
type Waiting struct {
	program *tea.Program
	ended   chan struct{}
}

type waitModel struct {
	spin  spinner.Model
	label string
	text  string
	gone  bool
}

type stopMsg struct{}

func (m waitModel) Init() tea.Cmd { return m.spin.Tick }

func (m waitModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case stopMsg:
		m.gone = true
		return m, tea.Quit
	case tea.KeyMsg:
		if v.String() == "ctrl+c" {
			m.gone = true
			return m, tea.Interrupt
		}
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(v)
		return m, cmd
	}
	return m, nil
}

func (m waitModel) View() string {
	if m.gone {
		return ""
	}
	return styleActive.Render(m.spin.View()) + " " + styleMuted.Render(m.label) + m.text + styleMuted.Render(" · ctrl+c cancels")
}

// Wait shows the line until Stop. An interrupt or SIGTERM cancels the pending operation.
func Wait(label, text string, cancel func(), opts ...tea.ProgramOption) *Waiting {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	w := &Waiting{
		program: tea.NewProgram(waitModel{spin: sp, label: label, text: text}, opts...),
		ended:   make(chan struct{}),
	}
	go func() {
		defer close(w.ended)
		// SIGTERM produces a normal QuitMsg without going through Stop.
		final, err := w.program.Run()
		if errors.Is(err, tea.ErrInterrupted) || (err == nil && !final.(waitModel).gone) {
			cancel()
		}
	}()
	return w
}

// Stop takes the line away and gives the terminal back.
func (w *Waiting) Stop() {
	if w == nil {
		return
	}
	w.program.Send(stopMsg{})
	<-w.ended
}
