package cli

import (
	"html"

	"github.com/c3-oss/prosa/internal/i18n"
)

// loginDone is what the browser shows once the panel approved the device. The
// CLI still has to get its token then, so only the terminal tells the end. It
// speaks the language of the browser, as the login page before it did.
func loginDone(accepts string) string {
	l := i18n.Match(accepts)
	text := html.EscapeString(l.T("This device is approved. You can close this tab and go back to the terminal."))
	return `<!doctype html><html lang="` + l.Tag + `"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>prosa</title><p>` + text + `</p></html>`
}
