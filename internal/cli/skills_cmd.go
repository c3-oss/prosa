package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/runner"
)

func newSkillsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "See and add what your agents know how to do",
		Long: "A skill is a folder with a SKILL.md, in the open format that Claude Code and Codex read.\n" +
			"Agents get theirs when they work on a card.\n\n" +
			"  prosa skills                the skills that you have\n" +
			"  prosa skills show <name>    read one\n" +
			"  prosa skills add <folder>   add one, or a new version of it\n\n" +
			"To give a skill to an agent: prosa crew edit <agent> --skill <name>",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			crew, err := openCrew()
			if err != nil {
				return err
			}
			res, err := crew.ListSkills(rpc.ContextOrBackground(cmd.Context()), connect.NewRequest(&prosav1.ListSkillsRequest{}))
			if err != nil {
				return said(err)
			}
			return listSkills(os.Stdout, res.Msg.Skills)
		},
	}
	cmd.AddCommand(newSkillsShowCmd(), newSkillsAddCmd(), newSkillsRemoveCmd())
	return cmd
}

func openCrew() (prosav1connect.AgentsServiceClient, error) {
	a, err := loggedIn()
	if err != nil {
		return nil, err
	}
	return rpc.Agents(a.Server, a.Token), nil
}

func listSkills(w io.Writer, list []*prosav1.Skill) error {
	if g.JSON {
		for _, s := range list {
			if err := printRunJSON(s); err != nil {
				return err
			}
		}
		return nil
	}
	if len(list) == 0 && IsInteractive() {
		fmt.Fprintln(w, "There are no skills yet. Add one: prosa skills add <folder>")
		return nil
	}
	room := TerminalWidth()
	rows := make([][]render.TableCell, 0, len(list))
	for _, s := range list {
		has := "text"
		if s.Scripts {
			has = "scripts"
		}
		about := s.Description
		if IsInteractive() {
			about = oneLine(about, max(20, room-60))
		}
		rows = append(rows, []render.TableCell{
			{Text: s.Name, Style: render.StyleAccent},
			render.Cell(fmt.Sprint(s.Version)), render.Cell(has),
			{Text: strings.Join(s.Agents, ", "), Style: render.StyleAgent},
			render.Cell(inLine(about)),
		})
	}
	return render.Table(w, []render.TableColumn{{Header: "skill"}, {Header: "version", Right: true}, {Header: "has"}, {Header: "agents"}, {Header: "when to use it"}}, rows, IsInteractive())
}

func inLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func newSkillsShowCmd() *cobra.Command {
	var (
		file    string
		version int32
	)
	cmd := &cobra.Command{
		Use:     "show <name>",
		Short:   "Read a skill, or one of its files",
		Example: "  prosa skills show release-notes\n  prosa skills show release-notes --file scripts/list.sh",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			crew, err := openCrew()
			if err != nil {
				return err
			}
			s, err := getSkill(rpc.ContextOrBackground(cmd.Context()), crew, args[0], version)
			if err != nil {
				return err
			}
			if file == "" && g.JSON {
				return printRunJSON(s)
			}
			show := orWords(file, boards.SkillFile)
			at := slices.IndexFunc(s.Files, func(f *prosav1.SkillFile) bool { return f.Path == show })
			if at < 0 {
				return fmt.Errorf("%s has no file %s. Its files are listed by: prosa skills show %s", s.Name, show, s.Name)
			}
			body := string(s.Files[at].Content)
			if g.JSON {
				return printRunJSON(s.Files[at])
			}
			if IsInteractive() {
				body = visible(body)
			}
			if file != "" {
				_, err := io.WriteString(os.Stdout, body)
				return err
			}
			describeSkill(os.Stdout, s)
			fmt.Fprintf(os.Stdout, "\n%s\n", strings.TrimSpace(body))
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "show only this file of it")
	cmd.Flags().Int32Var(&version, "version", 0, "an earlier version")
	return cmd
}

func getSkill(ctx context.Context, crew prosav1connect.AgentsServiceClient, name string, version int32) (*prosav1.Skill, error) {
	res, err := crew.GetSkill(ctx, connect.NewRequest(&prosav1.GetSkillRequest{Name: name, Version: version}))
	if err != nil {
		return nil, said(err)
	}
	return res.Msg.Skill, nil
}

// visible shows what a terminal would otherwise act on, so that no text can hide
// a part of itself.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != '\n' && r != '\t' && !unicode.IsPrint(r) {
			fmt.Fprintf(&b, "<U+%04X>", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func describeSkill(w io.Writer, s *prosav1.Skill) {
	fmt.Fprintf(w, "%s %s\n", render.StyleHeader.Render(s.Name), render.StyleMuted.Render(fmt.Sprintf("version %d", s.Version)))
	fmt.Fprintf(w, "  %s\n", visible(inLine(s.Description)))
	fmt.Fprintf(w, "  saved by %s, %s, %s\n", visible(s.MadeBy), s.MadeVia, s.CreatedAt.AsTime().Local().Format("Jan 02 15:04"))
	if len(s.Agents) > 0 {
		fmt.Fprintf(w, "  %s has it\n", strings.Join(s.Agents, ", "))
	}
	fmt.Fprintln(w, "\nFiles")
	tab := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, f := range s.Files {
		kind := "text"
		if canRun(f) {
			kind = "can run"
		}
		fmt.Fprintf(tab, "  %s\t%s\t%s\n", visible(f.Path), bytesOf(int64(len(f.Content))), kind)
	}
	_ = tab.Flush()
}

// canRun says whether this file makes a skill need the word of a machine's owner.
func canRun(f *prosav1.SkillFile) bool {
	main := boards.WriteSkill("x", "x", "x")
	files := []*prosav1.SkillFile{main}
	if f.Path == boards.SkillFile {
		files[0] = f
	} else {
		files = append(files, f)
	}
	s, err := boards.CheckSkill(files)
	return err != nil || s.Scripts
}

func bytesOf(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func newSkillsAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <folder>",
		Short: "Add a skill from a folder, or a new version of it",
		Long: "Sends a folder with a SKILL.md to your prosa server, for all your agents.\n\n" +
			"A skill with more than text in it, such as a script, only runs on machines whose owner\n" +
			"allowed it. This machine allows it with this command, because it comes from here. On the\n" +
			"others, run: prosa runner skills allow <name>",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			files, err := readSkillFolder(args[0])
			if err != nil {
				return err
			}
			is, err := boards.CheckSkill(files)
			if err != nil {
				return err
			}
			crew, err := openCrew()
			if err != nil {
				return err
			}
			ctx := rpc.ContextOrBackground(cmd.Context())
			req := &prosav1.SaveSkillRequest{Files: files}
			had, err := crew.GetSkill(ctx, connect.NewRequest(&prosav1.GetSkillRequest{Name: is.Name}))
			if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
				return said(err)
			}
			if err == nil {
				req.Version = had.Msg.Skill.Version
			}
			res, err := crew.SaveSkill(ctx, connect.NewRequest(req))
			if err != nil {
				return said(err)
			}
			s := res.Msg.Skill
			if s.Hash != is.Hash {
				return errors.New("the server has something else than what was sent, so this machine does not allow it")
			}
			if is.Scripts {
				if err := allowSkill(is); err != nil {
					return err
				}
			}
			if g.JSON {
				return printRunJSON(s)
			}
			switch {
			case req.Version == s.Version:
				fmt.Fprintf(os.Stdout, "%s is as it was, version %d.\n", s.Name, s.Version)
			case s.Version > 1:
				fmt.Fprintf(os.Stdout, "Changed %s. This is version %d. Conversations that go on keep the version they began with.\n", s.Name, s.Version)
			default:
				fmt.Fprintf(os.Stdout, "Added %s.\n", s.Name)
			}
			if is.Scripts {
				fmt.Fprintf(os.Stdout, "It has files that can run. This machine allows them now, because they come from here.\nOn your other machines, run: prosa runner skills allow %s\n", s.Name)
			}
			if len(s.Agents) == 0 {
				fmt.Fprintf(os.Stdout, "Give it to an agent: prosa crew edit <agent> --skill %s\n", s.Name)
			}
			return nil
		},
	}
}

// readSkillFolder reads all files of a skill. It takes nothing that is somewhere
// else, and nothing that somebody would not see.
func readSkillFolder(dir string) ([]*prosav1.SkillFile, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("there is no folder %s", dir)
	}
	if _, err := os.Stat(filepath.Join(root, boards.SkillFile)); err != nil {
		return nil, fmt.Errorf("%s has no SKILL.md in it, so it is not a skill", dir)
	}
	const most = 1 << 20
	var (
		files []*prosav1.SkillFile
		size  int64
	)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return err
		}
		switch {
		case strings.HasPrefix(d.Name(), "."):
			return fmt.Errorf("%s is hidden. A skill has no hidden files, so take it out first", rel)
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("%s is a link or something else that is not a file. Put the file itself there", rel)
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		if size += st.Size(); size > most {
			return errors.New("a skill has up to 1 MB, and this folder is larger")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, &prosav1.SkillFile{Path: filepath.ToSlash(rel), Content: body, Executable: st.Mode()&0o111 != 0})
		return nil
	})
	return files, err
}

// allowSkill lets agents bring exactly this content to this machine.
func allowSkill(s *prosav1.Skill) error {
	c, err := runner.LoadConfig()
	if err != nil {
		return err
	}
	one := runner.AllowedSkill{Name: s.Name, Hash: s.Hash}
	if slices.Contains(c.Skills, one) {
		return nil
	}
	c.Skills = append(c.Skills, one)
	return c.Save()
}

func newSkillsRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a skill that no agent has",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			crew, err := openCrew()
			if err != nil {
				return err
			}
			if _, err := crew.RemoveSkill(rpc.ContextOrBackground(cmd.Context()), connect.NewRequest(&prosav1.RemoveSkillRequest{Name: args[0]})); err != nil {
				return said(err)
			}
			if !g.JSON {
				fmt.Fprintf(os.Stdout, "Removed %s.\n", args[0])
			}
			return nil
		},
	}
}
