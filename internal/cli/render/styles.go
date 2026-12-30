package render

import "github.com/charmbracelet/lipgloss"

// Tokens of docs/cli/rendering-contract.md. Each one has a value for light and one for
// dark terminals, taken from the panel's two themes. Lipgloss picks the nearest of 256
// colors when the terminal has no truecolor.
var (
	ColorMuted   = lipgloss.AdaptiveColor{Light: "#4b676d", Dark: "#8fa5a8"}
	ColorSoft    = lipgloss.AdaptiveColor{Light: "#39585e", Dark: "#aabdc0"}
	ColorRail    = lipgloss.AdaptiveColor{Light: "#b4c6ca", Dark: "#3d555d"}
	ColorAccent  = lipgloss.AdaptiveColor{Light: "#005e66", Dark: "#82cdcd"}
	ColorSuccess = lipgloss.AdaptiveColor{Light: "#2e663c", Dark: "#8ac596"}
	ColorWarning = lipgloss.AdaptiveColor{Light: "#8d5d1c", Dark: "#e0b771"}
	ColorError   = lipgloss.AdaptiveColor{Light: "#a63a2d", Dark: "#ec8d7a"}
)

var (
	StyleMuted   = lipgloss.NewStyle().Foreground(ColorMuted)
	StyleSoft    = lipgloss.NewStyle().Foreground(ColorSoft)
	StyleRail    = lipgloss.NewStyle().Foreground(ColorRail)
	StyleAccent  = lipgloss.NewStyle().Foreground(ColorAccent)
	StyleActive  = lipgloss.NewStyle().Foreground(ColorSuccess).Bold(true)
	StyleMatch   = lipgloss.NewStyle().Foreground(ColorWarning).Bold(true).Underline(true)
	StyleSuccess = lipgloss.NewStyle().Foreground(ColorSuccess)
	StyleWarning = lipgloss.NewStyle().Foreground(ColorWarning)
	StyleError   = lipgloss.NewStyle().Foreground(ColorError)
	StyleHeader  = lipgloss.NewStyle().Bold(true)
)

// projectHues identify projects. Every pair stays apart for the common kinds of color
// blindness, and each one is readable as text on its background.
var projectHues = []lipgloss.AdaptiveColor{
	{Light: "#124686", Dark: "#5ed5fe"},
	{Light: "#a2591a", Dark: "#cb8741"},
	{Light: "#2b7867", Dark: "#40a690"},
	{Light: "#7e5ba7", Dark: "#958cde"},
	{Light: "#4a4400", Dark: "#c7dd81"},
	{Light: "#6b2152", Dark: "#faa9c1"},
}

// heatRamp goes from few to many in one hue, away from the background.
var heatRamp = []lipgloss.AdaptiveColor{
	{Light: "#86bcbe", Dark: "#2f6b70"},
	{Light: "#4e989b", Dark: "#44979a"},
	{Light: "#1f7075", Dark: "#6fc0c0"},
	{Light: "#08434a", Dark: "#b5efec"},
}
