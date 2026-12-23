package panel

import "testing"

func TestDisplayAgent(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"claude-code", "Claude Code"},
		{"codex", "Codex"},
		{"gemini", "Gemini"},
		{"antigravity", "Antigravity"},
		{"hermes", "Hermes"},
		{"cursor", "Cursor"},
		{"grok-build", "Grok Build"},
		{"opencode", "OpenCode"},
		{"", ""},
	}
	for _, c := range cases {
		if got := displayAgent(c.raw); got != c.want {
			t.Errorf("displayAgent(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestDisplayModel(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"claude-opus-4-8", "Opus 4.8"},
		{"claude-opus-4-7", "Opus 4.7"},
		{"claude-sonnet-4-6", "Sonnet 4.6"},
		{"claude-haiku-4-5-20251001", "Haiku 4.5"}, // trailing date stamp dropped
		{"claude-3-5-sonnet", "Sonnet 3.5"},        // older number-first ordering
		{"claude-fable-5", "Fable 5"},
		{"claude-fable-5-1", "Fable 5.1"},
		{"claude-mythos-5-1", "Mythos 5.1"},
		{"claude-3-5-sonnet-20241022", "Sonnet 3.5"},
		{"gpt-5.5", "GPT-5.5"},
		{"gpt-5.4", "GPT-5.4"},
		{"gpt-5.3-codex", "GPT-5.3 Codex"},
		{"gpt-5-chat-latest", "GPT-5 Chat"}, // trailing "latest" dropped
		{"gpt-daybreak-blue", "GPT-Daybreak Blue"},
		{"gpt-daybreak-blue-latest", "GPT-Daybreak Blue"},
		{"gemini-2.5-pro", "Gemini 2.5 Pro"},
		{"gemini-2.0-flash", "Gemini 2.0 Flash"},
		{"gpt-6-astra", "GPT-6 Astra"},
		{"gpt-6.2-astra", "GPT-6.2 Astra"},
		{"gpt-6.2-sol", "GPT-6.2 Sol"},
		{"claude-fable-5-2", "Fable 5.2"},
		{"gemini-4-carbon", "Gemini 4 Carbon"},
		{"grok-4.7-build-fast", "Grok 4.7 Build Fast"},
		{"grok-4.6", "Grok 4.6"},            // unknown vendor → title-cased fallback
		{"  claude-opus-4-8  ", "Opus 4.8"}, // trimmed
		{"", "Unknown model"},
		{"(none)", "Unknown model"},
		{"cursor-small", "Cursor Small"}, // unknown vendor → title-cased fallback
	}
	for _, c := range cases {
		if got := displayModel(en, c.raw); got != c.want {
			t.Errorf("displayModel(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}
