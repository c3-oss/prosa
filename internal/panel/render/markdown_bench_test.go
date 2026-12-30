package render

import (
	"strings"
	"testing"
)

func BenchmarkMarkdownBracketNesting(b *testing.B) {
	input := strings.Repeat("[", 1<<19) + "x" + strings.Repeat("]", 1<<19)
	b.SetBytes(int64(len(input)))
	for b.Loop() {
		Markdown(input)
	}
}

func BenchmarkMarkdownLongAnswer(b *testing.B) {
	input := strings.Repeat("# Heading\n\nThis is **bold**, a [link](https://example.com), and a list:\n- one\n- two\n\n", 1<<13)
	b.SetBytes(int64(len(input)))
	for b.Loop() {
		Markdown(input)
	}
}
