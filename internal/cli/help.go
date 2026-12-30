package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/c3-oss/prosa/internal/cli/render"
)

const helpMaxWidth = 100

// flagGroups order the global flags by the question they answer.
var flagGroups = []struct {
	title string
	names []string
}{
	{"When", []string{"last", "since", "between"}},
	{"Which sessions", []string{"project", "all", "agent", "profile", "device", "branch", "pr", "t3", "limit", "remote"}},
	{"Output", []string{"json", "no-color", "version", "help"}},
}

// flagValues name the value of a flag better than its type does.
var flagValues = map[string]string{
	"last": "window", "since": "date", "between": "date..date", "project": "text", "agent": "name", "profile": "name",
	"device": "name", "limit": "n", "server": "url", "interval": "duration", "older-than": "window", "legacy-bundle": "path",
	"max-output-lines": "n", "turns": "n-m", "around": "turn-id", "branch": "name", "pr": "owner/repo#n",
}

// styleHelp gives the help of every command a layout for terminals. Elsewhere the help
// stays as cobra writes it.
func styleHelp(root *cobra.Command) {
	plain := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if cmd.OutOrStdout() != io.Writer(os.Stdout) || !IsInteractive() {
			plain(cmd, args)
			return
		}
		applyGlobalFlags()
		helpTTY(os.Stdout, cmd, min(TerminalWidth(), helpMaxWidth))
	})
}

func helpTTY(w io.Writer, cmd *cobra.Command, width int) {
	between := "  "
	if len(cmd.CommandPath())+2+lipgloss.Width(cmd.Short) > width {
		between = "\n"
	}
	short := strings.Join(render.WrapText(cmd.Short, lipgloss.NewStyle(), width), "\n")
	fmt.Fprintln(w, render.StyleHeader.Render(cmd.CommandPath())+between+short)
	if cmd.Long != "" {
		fmt.Fprintln(w)
		helpText(w, cmd.Long, width)
	}

	if cmd.IsAdditionalHelpTopicCommand() {
		return
	}
	helpTitle(w, "Usage")
	if cmd.Runnable() {
		helpUsage(w, cmd.UseLine())
	}
	if cmd.HasAvailableSubCommands() {
		helpUsage(w, cmd.CommandPath()+" <command>")
	}

	if cmd.Example != "" {
		helpTitle(w, "Examples")
		helpText(w, cmd.Example, width)
	}

	groups := append(slices.Clone(cmd.Groups()), &cobra.Group{Title: "Other commands"})
	if len(groups) == 1 {
		groups[0].Title = "Commands"
	}
	column := 0
	for _, sub := range cmd.Commands() {
		column = max(column, len(sub.Name()))
	}
	for _, group := range groups {
		first := true
		for _, sub := range cmd.Commands() {
			if sub.GroupID != group.ID || !sub.IsAvailableCommand() && sub.Name() != "help" {
				continue
			}
			if first {
				helpTitle(w, strings.TrimSuffix(group.Title, ":"))
				first = false
			}
			helpRow(w, render.StyleAccent.Render(sub.Name()), len(sub.Name()), column, sub.Short, width)
		}
	}

	first := true
	for _, sub := range cmd.Commands() {
		if sub.IsAdditionalHelpTopicCommand() && sub.Name() != "help" {
			if first {
				helpTitle(w, "Topics")
				first = false
			}
			helpRow(w, render.StyleAccent.Render(sub.Name()), len(sub.Name()), column, sub.Short, width)
		}
	}

	helpFlags(w, cmd, width)
	if cmd.HasAvailableSubCommands() {
		fmt.Fprintf(w, "\n%s\n", render.Hint("`"+cmd.CommandPath()+" <command> --help` says more about a command"))
	}
}

func helpFlags(w io.Writer, cmd *cobra.Command, width int) {
	type group struct {
		title string
		flags []*pflag.Flag
	}
	flags := map[string]*pflag.Flag{}
	own := group{title: "Options"}
	column := 0
	add := func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		flags[f.Name] = f
		column = max(column, lipgloss.Width(flagName(f)))
		if cmd.HasParent() && f.Name != "help" {
			own.flags = append(own.flags, f)
		}
	}
	cmd.LocalFlags().VisitAll(add)
	cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) {
		if !f.Hidden && usesGlobalFlag(cmd, f.Name) {
			flags[f.Name] = f
			column = max(column, lipgloss.Width(flagName(f)))
		}
	})

	groups := []group{own}
	for _, g := range flagGroups {
		out := group{title: g.title}
		for _, name := range g.names {
			if f := flags[name]; f != nil && !slices.Contains(own.flags, f) {
				out.flags = append(out.flags, f)
			}
		}
		groups = append(groups, out)
	}
	for _, g := range groups {
		if len(g.flags) == 0 {
			continue
		}
		helpTitle(w, g.title)
		for _, f := range g.flags {
			usage := f.Usage
			if f.DefValue != "" && f.DefValue != "0" && f.DefValue != "false" {
				usage += " (default " + f.DefValue + ")"
			}
			name := flagName(f)
			head, value, takesValue := strings.Cut(name, " <")
			styled := render.StyleAccent.Render(head)
			if takesValue {
				styled += render.StyleMuted.Render(" <" + value)
			}
			helpRow(w, styled, lipgloss.Width(name), column, usage, width)
		}
	}
}

// Cobra inherits every persistent flag, including filters some commands reject.
func usesGlobalFlag(cmd *cobra.Command, name string) bool {
	if !cmd.HasParent() || name == "no-color" {
		return true
	}
	switch cmd.Name() {
	case "search", "analytics":
		return true
	case "prune":
		return name == "project" || name == "agent" || name == "profile" || name == "json"
	case "show", "sync":
		return name == "json"
	}
	if name != "json" {
		return false
	}
	switch cmd.Parent().Name() {
	case "profiles":
		return true
	case "devices":
		return cmd.Name() == "list"
	case "schedule":
		return cmd.Name() == "status"
	}
	return false
}

func flagName(f *pflag.Flag) string {
	name := "--" + f.Name
	if f.Shorthand != "" {
		name += ", -" + f.Shorthand
	}
	if f.Value.Type() == "bool" {
		return name
	}
	value := flagValues[f.Name]
	if value == "" {
		value = f.Value.Type()
	}
	return name + " <" + value + ">"
}

func helpTitle(w io.Writer, title string) {
	fmt.Fprintf(w, "\n%s\n", render.StyleHeader.Render(title))
}

func helpUsage(w io.Writer, line string) {
	name, rest, _ := strings.Cut(line, " ")
	fmt.Fprintf(w, "  %s %s\n", render.StyleAccent.Render(name), rest)
}

// helpRow sets text in its own column, and below the name when the column would be too
// narrow to read.
func helpRow(w io.Writer, name string, used, column int, text string, width int) {
	indent := 2 + column + 2
	lead := "  " + name + strings.Repeat(" ", column-used+2)
	if width-indent < 24 {
		indent = 6
		lead = "  " + name + "\n" + strings.Repeat(" ", indent)
	}
	lines := render.WrapText(text, lipgloss.NewStyle(), max(width-indent, 20))
	fmt.Fprintln(w, lead+strings.Join(lines, "\n"+strings.Repeat(" ", indent)))
}

// helpText refills the paragraphs of a long description and keeps its indented lists.
func helpText(w io.Writer, text string, width int) {
	var paragraph []string
	flush := func() {
		if len(paragraph) > 0 {
			fmt.Fprintln(w, strings.Join(render.WrapText(strings.Join(paragraph, " "), render.StyleSoft, width), "\n"))
			paragraph = nil
		}
	}
	for line := range strings.SplitSeq(strings.Trim(text, "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			paragraph = append(paragraph, trimmed)
			continue
		}
		flush()
		name, rest, found := strings.Cut(trimmed, "  ")
		if !found {
			fmt.Fprintln(w, line)
			continue
		}
		column := len(trimmed) - len(strings.TrimLeft(rest, " ")) - 2
		helpRow(w, render.StyleAccent.Render(name), len(name), column, strings.TrimSpace(rest), width)
	}
	flush()
}
