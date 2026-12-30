package panel

import (
	"log/slog"
	"net/http"
	"net/url"

	"connectrpc.com/connect"
)

// smallForm is a dialog of Settings: a few fields and one button.
type smallForm struct {
	Title, Text string
	Problem     trouble // what the server has against all of it
	Fields      []formField
	Ticks       []ticks
	Hidden      map[string]string
	Post        string
	Action      string // on the button
	Back        string // the page it is on
	Danger      bool
}

// ticks are a few things to choose from, one of them or several.
type ticks struct {
	Name, Label string
	Many        bool
	Choices     []choice // Title says what one means
}

// Long lists have a field to find one in.
func (t ticks) Long() bool { return len(t.Choices) > 8 }

// blame puts what the server says where it belongs: at the field for something that
// was typed, otherwise above the form.
func (f *smallForm) blame(err error, text string) {
	switch code := connect.CodeOf(err); {
	case len(f.Fields) > 0 && (code == connect.CodeInvalidArgument || code == connect.CodeAlreadyExists):
		f.Fields[0].Problem = text
	default:
		f.Problem.Text = text
	}
}

type (
	rosterPage func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster)
	// buildForm draws a form with what was sent, or as things are now when that is
	// nil. It is nil for a thing that is gone.
	buildForm func(p *Panel, r *http.Request, o *roster, sent url.Values) *smallForm
	// doForm does what a form says, and returns the page to go on with, or "" when
	// it has drawn one itself.
	doForm func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) (next string, err error)
)

// withRoster loads the organization for a page of Settings.
func withRoster(page rosterPage) settingsPage {
	return func(p *Panel, w http.ResponseWriter, r *http.Request) {
		o, err := p.loadRoster(r.Context(), langOf(r))
		if err != nil {
			slog.Error("organization failed", "err", err)
			p.unavailable(w, r, err)
			return
		}
		page(p, w, r, o)
	}
}

// byManagers keeps a page that changes something from those who may not.
func byManagers(page settingsPage) settingsPage {
	return func(p *Panel, w http.ResponseWriter, r *http.Request) {
		if !viewerFrom(r.Context()).manages() {
			p.missing(w, r)
			return
		}
		page(p, w, r)
	}
}

// formPage draws a form and does what it says. When the server refuses, the form
// comes back with the reason and what was typed. When somebody else was faster, it
// comes back as things are now.
func formPage(entry string, build buildForm, do doForm) settingsPage {
	return withRoster(func(p *Panel, w http.ResponseWriter, r *http.Request, o *roster) {
		if r.Method != http.MethodPost {
			if f := build(p, r, o, nil); f != nil {
				p.drawForm(w, r, entry, f)
			} else {
				p.missing(w, r)
			}
			return
		}
		next, err := do(p, w, r, o)
		text, refused := refusal(langOf(r), err)
		switch {
		case err == nil:
			if next != "" {
				http.Redirect(w, r, next, http.StatusSeeOther)
			}
			return
		case !refused:
			slog.Error("organization change failed", "path", r.URL.Path, "err", err)
			p.unavailable(w, r, err)
			return
		}
		sent := r.PostForm
		if connect.CodeOf(err) == connect.CodeAborted {
			sent = nil
			if fresh, err := p.loadRoster(r.Context(), langOf(r)); err == nil {
				o = fresh
			}
		}
		f := build(p, r, o, sent)
		if f == nil {
			f = &smallForm{Title: text, Back: "/settings/" + entry}
		} else {
			f.blame(err, text)
		}
		p.status(w, r, http.StatusUnprocessableEntity)
		p.drawForm(w, r, entry, f)
	})
}

func (p *Panel) drawForm(w http.ResponseWriter, r *http.Request, entry string, f *smallForm) {
	p.drawSettings(w, r, entry, "form", map[string]any{"Title": f.Title, "Form": f})
}

// action does one thing from a menu or a button. A refusal draws page with the reason.
func action(page func(p *Panel, w http.ResponseWriter, r *http.Request, wrong trouble), do func(p *Panel, r *http.Request) (next string, err error)) settingsPage {
	return func(p *Panel, w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			p.missing(w, r)
			return
		}
		next, err := do(p, r)
		if text, refused := refusal(langOf(r), err); refused {
			if r.Header.Get("HX-Request") == "" { // HTMX swaps only what is all right
				p.status(w, r, http.StatusUnprocessableEntity)
			}
			page(p, w, r, trouble{Text: text})
			return
		}
		if err != nil {
			slog.Error("organization change failed", "path", r.URL.Path, "err", err)
			p.unavailable(w, r, err)
			return
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
	}
}
