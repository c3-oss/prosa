package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

const (
	gitPatience   = 2 * time.Minute
	maxFilePatch  = 200 << 10
	maxAllPatches = 2 << 20
	maxFiles      = 500
)

// git runs one git command in a folder. An agent may have written there, so
// nothing the repository configures gets to run: no hooks, no monitor, no
// external diff.
func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitPatience)
	defer cancel()
	safe := []string{
		"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "commit.gpgSign=false",
		"-c", "core.quotePath=false", "-c", "protocol.allow=never", "-c", "advice.detachedHead=false",
	}
	cmd := exec.CommandContext(ctx, "git", append(safe, args...)...)
	cmd.Env = append(append(cleanEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_EDITOR=true", "LC_ALL=C"), env...)
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		if said := strings.TrimSpace(problem.String()); said != "" {
			return out.String(), errors.New(said)
		}
		return out.String(), fmt.Errorf("git %s: %w", args[0], err)
	}
	return out.String(), nil
}

func gitLine(ctx context.Context, dir string, args ...string) string {
	out, err := git(ctx, dir, nil, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// workspace is where a run works, and what is needed to say what it changed.
type workspace struct {
	Repo   string `json:"repo,omitempty"`   // the project's own checkout, empty without git
	Dir    string `json:"dir"`              // where the agent starts
	Copy   string `json:"copy,omitempty"`   // the worktree of the run, when it has one
	Branch string `json:"branch,omitempty"` // of the worktree
	Base   string `json:"base,omitempty"`   // the tree or commit before the run
}

// openWorkspace prepares the folder of a run: a worktree on a new branch, or
// the folder itself with a note of how it was.
func openWorkspace(ctx context.Context, folder, own, title, id string) (workspace, error) {
	w := workspace{Dir: folder}
	top := gitLine(ctx, folder, "rev-parse", "--show-toplevel")
	if top == "" {
		if own != "" {
			return w, fmt.Errorf("%s is not a git project, so there is nothing to make a copy of", filepath.Base(folder))
		}
		return w, nil
	}
	w.Repo = top
	if own == "" {
		var err error
		w.Base, err = snapshot(ctx, top)
		return w, err
	}
	base := gitLine(ctx, top, "rev-parse", "--verify", "HEAD^{commit}")
	if base == "" {
		return w, errors.New("this project has no commit yet, so there is nothing to make a copy of. Commit something first, or work in the folder itself")
	}
	rel, err := filepath.Rel(top, folder)
	if err != nil {
		return w, err
	}
	w.Copy = filepath.Join(own, slug(filepath.Base(top), 30)+"-"+id)
	w.Dir = filepath.Join(w.Copy, rel)
	w.Branch = "prosa/" + slug(title, 28) + "-" + id
	w.Base = base
	if err := os.MkdirAll(own, 0o700); err != nil {
		return w, err
	}
	// What an earlier try or an earlier message left.
	_, _ = git(ctx, top, nil, "worktree", "prune")
	if _, err := git(ctx, top, nil, "worktree", "add", "--quiet", "-B", w.Branch, w.Copy, base); err != nil {
		return w, fmt.Errorf("git could not make a copy of the project: %w", err)
	}
	if _, err := os.Stat(w.Dir); err != nil {
		_ = w.remove(ctx, true)
		return w, fmt.Errorf("%s is not in the last commit, so it is not in a copy. Commit it first, or work in the folder itself", rel)
	}
	return w, nil
}

// slug makes a name safe for a branch and a folder.
func slug(s string, most int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
		if b.Len() >= most {
			break
		}
	}
	if out := strings.Trim(b.String(), "-"); out != "" {
		return out
	}
	return "run"
}

// snapshot writes the files as they are now as a tree, without touching the
// index of the project.
func snapshot(ctx context.Context, dir string) (string, error) {
	tmp, err := os.MkdirTemp("", "prosa-index-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	index := filepath.Join(tmp, "index")
	// Starting from the real index saves reading every file again.
	if own := gitLine(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "index"); own != "" {
		if body, err := os.ReadFile(own); err == nil {
			_ = os.WriteFile(index, body, 0o600)
		}
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err := git(ctx, dir, env, "add", "--all", "."); err != nil {
		return "", err
	}
	tree, err := git(ctx, dir, env, "write-tree")
	return strings.TrimSpace(tree), err
}

// changes is what is different from before the run.
func (w workspace) changes(ctx context.Context) ([]*prosav1.RunChange, error) {
	if w.Repo == "" || w.Base == "" {
		return nil, nil
	}
	dir, base := w.Repo, w.Base
	if w.Copy != "" {
		dir = w.Copy
		// An agent that brought its branch up to date did not write those changes.
		if on := gitLine(ctx, w.Repo, "rev-parse", "HEAD"); on != "" {
			if common := gitLine(ctx, dir, "merge-base", "HEAD", on); common != "" {
				base = common
			}
		}
	}
	now, err := snapshot(ctx, dir)
	if err != nil {
		return nil, err
	}
	diff := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--find-renames"}
	stat, err := git(ctx, dir, nil, append(diff, "--numstat", "-z", base, now)...)
	if err != nil {
		return nil, err
	}
	var out []*prosav1.RunChange
	fields := strings.Split(strings.TrimSuffix(stat, "\x00"), "\x00")
	for i := 0; i < len(fields); i++ {
		added, rest, ok := strings.Cut(fields[i], "\t")
		removed, name, ok2 := strings.Cut(rest, "\t")
		if !ok || !ok2 {
			continue
		}
		c := &prosav1.RunChange{Path: name, Kind: "changed"}
		if name == "" && i+2 < len(fields) { // a rename has its two names after it
			c.OldPath, c.Path, c.Kind = fields[i+1], fields[i+2], "renamed"
			i += 2
		}
		if added == "-" {
			c.LeftOut = "binary"
		}
		c.Added, c.Removed = atoi32(added), atoi32(removed)
		out = append(out, c)
	}
	kinds, err := git(ctx, dir, nil, append(diff, "--name-status", "--no-renames", "-z", base, now)...)
	if err != nil {
		return nil, err
	}
	kind := map[string]string{}
	parts := strings.Split(kinds, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		kind[parts[i+1]] = map[string]string{"A": "added", "D": "removed"}[parts[i]]
	}
	total := 0
	for i, c := range out {
		if k := kind[c.Path]; k != "" && c.Kind != "renamed" {
			c.Kind = k
		}
		if c.LeftOut != "" {
			continue
		}
		if i >= maxFiles || total > maxAllPatches {
			c.LeftOut = "large"
			continue
		}
		names := []string{c.Path}
		if c.OldPath != "" {
			names = append(names, c.OldPath)
		}
		patch, err := git(ctx, dir, []string{"GIT_LITERAL_PATHSPECS=1"}, append(append(diff, base, now, "--"), names...)...)
		if err != nil {
			return nil, err
		}
		if len(patch) > maxFilePatch {
			c.LeftOut = "large"
			continue
		}
		total += len(patch)
		c.Patch = strings.ToValidUTF8(hunks(patch), "\uFFFD")
	}
	return out, nil
}

// hunks drops the header of a patch, which the page says in its own way.
func hunks(patch string) string {
	if strings.HasPrefix(patch, "@@") {
		return patch
	}
	if i := strings.Index(patch, "\n@@"); i >= 0 {
		return patch[i+1:]
	}
	return ""
}

func atoi32(s string) int32 {
	n, _ := strconv.ParseInt(s, 10, 32)
	return int32(n)
}

// commit puts everything in the copy on its branch.
func (w workspace) commit(ctx context.Context, message string) error {
	if _, err := git(ctx, w.Copy, nil, "add", "--all", "."); err != nil {
		return err
	}
	if _, err := git(ctx, w.Copy, nil, "diff", "--cached", "--quiet"); err == nil {
		return nil // the agent committed it all by itself
	}
	who := []string(nil)
	if gitLine(ctx, w.Copy, "config", "user.email") == "" {
		who = []string{"GIT_AUTHOR_NAME=prosa", "GIT_AUTHOR_EMAIL=prosa@localhost", "GIT_COMMITTER_NAME=prosa", "GIT_COMMITTER_EMAIL=prosa@localhost"}
	}
	_, err := git(ctx, w.Copy, who, "commit", "--quiet", "--no-verify", "-m", message)
	return err
}

// keep brings the changes into the branch that the project is on.
func (w workspace) keep(ctx context.Context, message string) error {
	if err := w.commit(ctx, message); err != nil {
		return err
	}
	on := gitLine(ctx, w.Repo, "symbolic-ref", "--short", "HEAD")
	if on == "" {
		return errors.New("the project is not on a branch right now. Leave the changes as a branch instead")
	}
	who := []string(nil)
	if gitLine(ctx, w.Repo, "config", "user.email") == "" {
		who = []string{"GIT_AUTHOR_NAME=prosa", "GIT_AUTHOR_EMAIL=prosa@localhost", "GIT_COMMITTER_NAME=prosa", "GIT_COMMITTER_EMAIL=prosa@localhost"}
	}
	if gitLine(ctx, w.Repo, "rev-parse", "--quiet", "--verify", "MERGE_HEAD") != "" {
		return errors.New("the project is in the middle of a merge. Finish that first")
	}
	out, err := git(ctx, w.Repo, who, "merge", "--no-edit", "--no-verify", w.Branch)
	if err == nil {
		return w.remove(ctx, true)
	}
	if gitLine(ctx, w.Repo, "rev-parse", "--quiet", "--verify", "MERGE_HEAD") != "" {
		if _, aerr := git(ctx, w.Repo, nil, "merge", "--abort"); aerr != nil {
			return fmt.Errorf("the changes do not fit the project, and git could not undo the try: %w", aerr)
		}
		return fmt.Errorf("the project changed in the same places since this run began (%s). Ask the agent to bring its work up to date with %s, or leave it as a branch", conflicts(out), on)
	}
	if strings.Contains(err.Error(), "would be overwritten") {
		return errors.New("the project has changes that are not committed in the same files. Commit them first, or leave this as a branch")
	}
	return err
}

func conflicts(out string) string {
	var files []string
	for line := range strings.Lines(out) {
		if _, name, ok := strings.Cut(strings.TrimSpace(line), "Merge conflict in "); ok {
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		return "git could not merge them"
	}
	if len(files) > 3 {
		files = append(files[:3], fmt.Sprintf("%d more", len(files)-3))
	}
	return strings.Join(files, ", ")
}

// remove takes the copy away, and its branch when nobody needs it.
func (w workspace) remove(ctx context.Context, branch bool) error {
	if w.Copy == "" {
		return nil
	}
	if _, err := git(ctx, w.Repo, nil, "worktree", "remove", "--force", w.Copy); err != nil {
		if _, serr := os.Stat(w.Copy); serr == nil {
			return err
		}
		_, _ = git(ctx, w.Repo, nil, "worktree", "prune")
	}
	if branch {
		_, _ = git(ctx, w.Repo, nil, "branch", "-D", w.Branch)
	}
	return nil
}
