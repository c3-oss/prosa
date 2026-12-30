package render

import "github.com/c3-oss/prosa/internal/sessiontext"

// NoPromptPlaceholder is the muted token rendered in place of a
// boilerplate first_prompt so the column is never empty but the
// reader instantly knows the absence of real user content is
// intentional.
const NoPromptPlaceholder = "(no prompt)"

// CleanFirstPrompt classifies the raw first_prompt. Returns the
// best-effort human portion (stripping known wrapper blocks when one
// surrounds a real prompt) and a boolean reporting whether the result
// is real user content. The renderer uses (_, false) → NoPromptPlaceholder.
//
// Patterns and wrapper logic live in internal/sessiontext so importers,
// the SQL denoise mirror, and this renderer all agree.
func CleanFirstPrompt(s string) (string, bool) {
	cleaned := sessiontext.CleanPrompt(s)
	if sessiontext.IsBoilerplatePrompt(cleaned) {
		return s, false
	}
	return cleaned, true
}

// RenderFirstPrompt returns the styled first prompt, or NoPromptPlaceholder
// (muted) when the content is boilerplate.
func RenderFirstPrompt(s string) string {
	clean, ok := CleanFirstPrompt(s)
	if !ok {
		return StyleMuted.Render(NoPromptPlaceholder)
	}
	return clean
}
