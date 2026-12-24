package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/runner"
)

func newRunnerSkillsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Say which skills with scripts agents may bring here",
		Long: "A skill can have more than text in it, such as a script. Agents get such a skill on this\n" +
			"machine only after you looked at it and allowed it here. When somebody changes it, it has\n" +
			"to be allowed again. In Look and Edit, its scripts ask like any other command.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return listRunnerSkills(os.Stdout) },
	}
	cmd.AddCommand(newRunnerSkillsAllowCmd(), newRunnerSkillsDenyCmd())
	return cmd
}

type runnerSkill struct {
	Name    string     `json:"name"`
	Hash    string     `json:"hash"`
	Allowed bool       `json:"allowed"`
	Refused *time.Time `json:"refused_at,omitempty"`
}

// refusedSkills are the ones that stopped an agent here and are still not
// allowed, the newest first.
func refusedSkills(c runner.Config) ([]runnerSkill, error) {
	dir, err := runner.Dir()
	if err != nil {
		return nil, err
	}
	entries, err := runner.ReadLog(dir, 500)
	if err != nil {
		return nil, err
	}
	var out []runnerSkill
	for _, e := range entries {
		if e.Skill == nil || slices.Contains(c.Skills, *e.Skill) ||
			slices.ContainsFunc(out, func(s runnerSkill) bool { return s.Hash == e.Skill.Hash }) {
			continue
		}
		out = append(out, runnerSkill{Name: e.Skill.Name, Hash: e.Skill.Hash, Refused: &e.At})
	}
	return out, nil
}

func listRunnerSkills(w io.Writer) error {
	c, err := runner.LoadConfig()
	if err != nil {
		return err
	}
	refused, err := refusedSkills(c)
	if err != nil {
		return err
	}
	if g.JSON {
		enc := json.NewEncoder(w)
		for _, s := range c.Skills {
			if err := enc.Encode(runnerSkill{Name: s.Name, Hash: s.Hash, Allowed: true}); err != nil {
				return err
			}
		}
		for _, s := range refused {
			if err := enc.Encode(s); err != nil {
				return err
			}
		}
		return nil
	}
	if len(c.Skills) == 0 {
		fmt.Fprintln(w, "No skill with scripts is allowed on this machine. Skills with only text need no permission.")
	} else {
		fmt.Fprintln(w, "Allowed here")
		for _, s := range c.Skills {
			fmt.Fprintf(w, "  %s %s\n", s.Name, render.StyleMuted.Render(short(s.Hash)))
		}
	}
	if len(refused) > 0 {
		fmt.Fprintln(w, "\nRefused lately")
		for _, s := range refused {
			fmt.Fprintf(w, "  %s %s  %s\n", s.Name, render.StyleMuted.Render(short(s.Hash)), s.Refused.Local().Format("Jan 02 15:04"))
		}
		fmt.Fprintf(w, "\nLook at one and allow it: prosa runner skills allow %s\n", refused[0].Name)
	}
	return nil
}

func short(hash string) string { return hash[:min(12, len(hash))] }

func newRunnerSkillsAllowCmd() *cobra.Command {
	var (
		yes     bool
		version int32
	)
	cmd := &cobra.Command{
		Use:   "allow <name>",
		Short: "Look at a skill, and let agents bring it here",
		Long: "Shows what is in a skill and asks whether agents may bring it to this machine. When an\n" +
			"agent was refused because of an earlier version, it is about that one.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			crew, err := openCrew()
			if err != nil {
				return err
			}
			c, err := runner.LoadConfig()
			if err != nil {
				return err
			}
			refused, err := refusedSkills(c)
			if err != nil {
				return err
			}
			s, err := skillToAllow(rpc.ContextOrBackground(cmd.Context()), crew, args[0], version, refused)
			if err != nil {
				return err
			}
			// What counts is what came here, and not what the server says about it.
			is, err := boards.CheckSkill(s.Files)
			if err != nil {
				return err
			}
			if is.Name != s.Name {
				return fmt.Errorf("the server sent the skill %s instead of %s", is.Name, s.Name)
			}
			w := io.Writer(os.Stdout)
			if g.JSON {
				w = os.Stderr
			}
			if !is.Scripts {
				if g.JSON {
					return printRunJSON(s)
				}
				fmt.Fprintf(w, "%s has only text in it, so there is nothing to allow.\n", s.Name)
				return nil
			}
			describeSkill(w, s)
			fmt.Fprintf(w, "\nTo read one of them: prosa skills show %s --version %d --file %s\n", s.Name, s.Version, firstToRun(s))
			fmt.Fprintln(w, "\nAgents that have this skill can run these files here, as you. In Look and Edit they ask\nfirst, or stay in the sandbox of the agent. In Full nobody asks.")
			if !yes {
				if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
					return errors.New("nothing is allowed yet. Read the files, and then say --yes")
				}
				fmt.Fprintf(os.Stderr, "\nAllow version %d of %s on this machine? [y/N] ", s.Version, s.Name)
				answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
					return errors.New("nothing changed")
				}
			}
			if err := allowSkill(is); err != nil {
				return err
			}
			if g.JSON {
				return json.NewEncoder(os.Stdout).Encode(runnerSkill{Name: is.Name, Hash: is.Hash, Allowed: true})
			}
			fmt.Fprintf(w, "\nAllowed. An agent that was refused can start again.\n")
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "allow it without asking, after you read it")
	cmd.Flags().Int32Var(&version, "version", 0, "this version, and not the one that was refused or the newest")
	return cmd
}

func firstToRun(s *prosav1.Skill) string {
	if at := slices.IndexFunc(s.Files, canRun); at >= 0 {
		return s.Files[at].Path
	}
	return boards.SkillFile
}

// skillToAllow is the version that an agent was refused with last, or else the
// newest one.
func skillToAllow(ctx context.Context, crew prosav1connect.AgentsServiceClient, name string, version int32, refused []runnerSkill) (*prosav1.Skill, error) {
	s, err := getSkill(ctx, crew, name, version)
	if err != nil || version != 0 {
		return s, err
	}
	at := slices.IndexFunc(refused, func(r runnerSkill) bool { return r.Name == name })
	if at < 0 || refused[at].Hash == s.Hash {
		return s, nil
	}
	for v := s.Version - 1; v > 0 && v > s.Version-20; v-- {
		if old, err := getSkill(ctx, crew, name, v); err == nil && old.Hash == refused[at].Hash {
			fmt.Fprintf(os.Stderr, "An agent was refused with version %d. The newest is version %d, and needs --version %d.\n\n", v, s.Version, s.Version)
			return old, nil
		}
	}
	return s, nil
}

func newRunnerSkillsDenyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "deny <name>",
		Short: "Do not let agents bring a skill here any more",
		Long:  "Takes back what you allowed, for every version. An agent that is at work keeps it until its turn ends.",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := runner.LoadConfig()
			if err != nil {
				return err
			}
			had := len(c.Skills)
			c.Skills = slices.DeleteFunc(c.Skills, func(s runner.AllowedSkill) bool { return s.Name == args[0] })
			if len(c.Skills) == had {
				return fmt.Errorf("%s was not allowed here. See what is: prosa runner skills", args[0])
			}
			if err := c.Save(); err != nil {
				return err
			}
			if g.JSON {
				return listRunnerSkills(os.Stdout)
			}
			fmt.Fprintf(os.Stdout, "Agents cannot bring %s here any more.\n", args[0])
			return nil
		},
	}
}
