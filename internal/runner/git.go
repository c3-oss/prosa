package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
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

// startsPrograms are git settings whose value is a command.
var startsPrograms = regexp.MustCompile(`^(filter|gpg|pager|include|includeif)\.|(^|\.)(driver|textconv|command|external|fsmonitor|pager|editor|sshcommand|gitproxy|askpass|alternaterefscommand)$`)

// programs are the settings of a repository itself, and not of its owner, that
// make git start something. Reading them starts nothing.
func programs(ctx context.Context, dir string) []string {
	out, err := git(ctx, dir, nil, "config", "--list", "--show-scope", "--includes", "-z")
	if err != nil {
		return []string{"unreadable"}
	}
	var found []string
	for f := strings.Split(out, "\x00"); len(f) > 1; f = f[2:] {
		name, value, _ := strings.Cut(f[1], "\n")
		name = strings.ToLower(name)
		if (name == "core.fsmonitor" || strings.HasPrefix(name, "pager.")) && (value == "true" || value == "false") {
			continue // on or off, and no program
		}
		if (f[0] == "local" || f[0] == "worktree") && startsPrograms.MatchString(name) {
			found = append(found, name+"="+value)
		}
	}
	for _, inside := range repositories(ctx, dir) { // git also starts itself in these
		sub := filepath.Join(dir, inside)
		if !isTop(ctx, sub) {
			found = append(found, inside+": unreadable")
			continue
		}
		for _, setting := range programs(ctx, sub) {
			found = append(found, inside+": "+setting)
		}
	}
	return found
}

// links are the submodules and the like of the whole repository, seen from dir.
func links(ctx context.Context, dir string) (names []string) {
	out, _ := git(ctx, dir, nil, "ls-files", "--stage", "-z", ":(top)")
	for entry := range strings.SplitSeq(out, "\x00") {
		if about, name, _ := strings.Cut(entry, "\t"); strings.HasPrefix(about, "160000 ") {
			names = append(names, name)
		}
	}
	return names
}

// repositories are the ones of links that are there.
func repositories(ctx context.Context, dir string) []string {
	return slices.DeleteFunc(links(ctx, dir), func(name string) bool {
		_, err := os.Lstat(filepath.Join(dir, name, ".git"))
		return err != nil
	})
}

// isTop says whether a folder is a repository itself, and not only inside one.
func isTop(ctx context.Context, dir string) bool {
	real, err := filepath.EvalSymlinks(dir)
	return err == nil && gitLine(ctx, dir, "rev-parse", "--show-toplevel") == real
}

// gitEnv keeps the git of an agent from starting hooks for commands that prosa
// lets through unasked. An agent that only looks needs no hooks at all.
func gitEnv(freedom string) []string {
	switch freedom {
	case runs.Full:
		return nil
	case runs.Edit:
		return []string{"GIT_OPTIONAL_LOCKS=0"}
	}
	return []string{
		"GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=core.fsmonitor", "GIT_CONFIG_VALUE_1=false",
	}
}

// workspace is where a run works, and what is needed to say what it changed.
type workspace struct {
	Repo   string `json:"repo,omitempty"`   // the project's own checkout, empty without git
	Dir    string `json:"dir"`              // where the agent starts
	Copy   string `json:"copy,omitempty"`   // the worktree of the run, when it has one
	Branch string `json:"branch,omitempty"` // of the worktree
	Base   string `json:"base,omitempty"`   // the tree or commit before the run
	// What git would start on its own here, and where its settings are, as it
	// was before an agent could write.
	Programs []string `json:"programs,omitempty"`
	GitDir   string   `json:"git_dir,omitempty"`
	// Settled says that the changes are where somebody wanted them, so that only
	// the copy is left to take away.
	Settled bool `json:"settled,omitempty"`
	// Onto is the branch that the changes are being merged into, and At where that
	// was before. A merge that was cut off is only finished there.
	Onto string `json:"onto,omitempty"`
	At   string `json:"at,omitempty"`
	// Want is the branch that somebody saw when they decided to merge.
	Want string `json:"want,omitempty"`
}

// place is where git works for this run.
func (w workspace) place() string { return orElse(w.Copy, w.Repo) }

// same fails when git would start something now that it did not before, because
// then the agent may have asked for it.
func (w workspace) same(ctx context.Context) error {
	if w.GitDir != "" && gitLine(ctx, w.place(), "rev-parse", "--absolute-git-dir") != w.GitDir || !slices.Equal(programs(ctx, w.place()), w.Programs) {
		return fmt.Errorf("the git settings of %s changed during the run, and they can start programs. So prosa does not touch it. Look at .git/config there", filepath.Base(w.Repo))
	}
	return nil
}

func (w workspace) noted(ctx context.Context) workspace {
	w.Programs, w.GitDir = programs(ctx, w.place()), gitLine(ctx, w.place(), "rev-parse", "--absolute-git-dir")
	return w
}

// inGit says whether a folder is part of a git project, also of one that git
// itself does not open.
func inGit(ctx context.Context, dir string) bool {
	for at := dir; ; at = filepath.Dir(at) {
		if hasGit(at) {
			return true
		}
		if at == filepath.Dir(at) {
			return gitLine(ctx, dir, "rev-parse", "--show-toplevel") != ""
		}
	}
}

// openWorkspace prepares the folder of a run: a worktree on a new branch, or
// the folder itself with a note of how it was.
//
// left is the branch that an earlier message of the run left, to go on from.
func openWorkspace(ctx context.Context, folder, own, title, id, left string) (workspace, error) {
	w := workspace{Dir: folder}
	top := gitLine(ctx, folder, "rev-parse", "--show-toplevel")
	if top == "" {
		if own != "" {
			return w, fmt.Errorf("git cannot open the project of %s, so there is no copy to work in. See what it says there: git status", filepath.Base(folder))
		}
		return w, nil
	}
	w.Repo = top
	if own == "" {
		var err error
		w.Base, err = snapshot(ctx, top)
		return w.noted(ctx), err
	}
	base := gitLine(ctx, top, "rev-parse", "--verify", "HEAD^{commit}")
	if base == "" {
		return w, errors.New("this project has no commit yet, so there is nothing to make a copy of. Commit something first, or work in the folder itself")
	}
	rel, err := filepath.Rel(top, folder)
	if err != nil {
		return w, err
	}
	at := filepath.Join(own, slug(filepath.Base(top), 30)+"-"+id)
	w.Copy = at
	for n := 2; ; n++ { // git may have refused to take an earlier one away
		if _, err := os.Lstat(w.Copy); err != nil {
			break
		}
		w.Copy = fmt.Sprintf("%s-%d", at, n)
	}
	w.Dir = filepath.Join(w.Copy, rel)
	w.Base = base
	from := base
	if left != "" {
		if tip := gitLine(ctx, top, "rev-parse", "--verify", "--quiet", "refs/heads/"+left+"^{commit}"); tip != "" {
			if common := gitLine(ctx, top, "merge-base", base, tip); common != "" {
				from, w.Base = tip, common
			}
		}
	}
	name := "prosa/" + slug(title, 28) + "-" + id
	w.Branch = name
	for n := 2; gitLine(ctx, top, "rev-parse", "--verify", "--quiet", "refs/heads/"+w.Branch) != ""; n++ {
		w.Branch = fmt.Sprintf("%s-%d", name, n) // what is there may be wanted
	}
	if err := os.MkdirAll(own, 0o700); err != nil {
		return w, err
	}
	// What an earlier try or an earlier message left.
	_, _ = git(ctx, top, nil, "worktree", "prune")
	if _, err := git(ctx, top, nil, "worktree", "add", "--quiet", "-b", w.Branch, w.Copy, from); err != nil {
		return w, fmt.Errorf("git could not make a copy of the project: %w", err)
	}
	if _, err := os.Stat(w.Dir); err != nil {
		_ = w.remove(ctx, true)
		return w, fmt.Errorf("%s is not in the last commit, so it is not in a copy. Commit it first, or work in the folder itself", rel)
	}
	return w.noted(ctx), nil
}

// openView shows an agent that only looks a branch that an earlier message
// left. The copy goes away after it, and the branch stays.
func openView(ctx context.Context, folder, own, id, branch string) (workspace, error) {
	w := workspace{Dir: folder, Repo: gitLine(ctx, folder, "rev-parse", "--show-toplevel")}
	if w.Repo == "" || gitLine(ctx, w.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}") == "" {
		return workspace{Dir: folder}, nil // it was merged or deleted, so the project is what there is
	}
	rel, err := filepath.Rel(w.Repo, folder)
	if err != nil {
		return w, err
	}
	if err := os.MkdirAll(own, 0o700); err != nil {
		return w, err
	}
	if len(programs(ctx, w.Repo)) > 0 { // git would start them to write the files
		return w, fmt.Errorf("the git settings of %s start programs, so a run that only looks cannot open the branch %s. Reply with Edit instead", filepath.Base(w.Repo), branch)
	}
	if w.Copy, err = os.MkdirTemp(own, slug(filepath.Base(w.Repo), 30)+"-"+id+"-"); err != nil {
		return w, err
	}
	w.Dir = filepath.Join(w.Copy, rel)
	if _, err := git(ctx, w.Repo, nil, "worktree", "add", "--quiet", "--detach", w.Copy, "refs/heads/"+branch); err != nil {
		return w, fmt.Errorf("git could not show the branch %s: %w", branch, err)
	}
	return w, nil
}

// view says whether the copy is only there to be looked at.
func (w workspace) view() bool { return w.Copy != "" && w.Base == "" }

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
			// Git reads a file again when it is as new as the index. Without this, a
			// change right after the checkout that keeps the size would go unseen.
			if is, err := os.Stat(own); err == nil {
				_ = os.Chtimes(index, is.ModTime(), is.ModTime())
			}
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
	if err := w.same(ctx); err != nil {
		return nil, err
	}
	dir, base := w.Repo, w.Base
	if w.Copy != "" {
		w.plain(ctx)
		dir, base = w.Copy, w.since(ctx)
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

// hunks keeps mode changes alongside the line changes for the review page.
func hunks(patch string) string {
	var body strings.Builder
	var oldMode, newMode string
	inHunk := false
	for line := range strings.Lines(patch) {
		switch {
		case strings.HasPrefix(line, "old mode "):
			oldMode = strings.TrimSpace(strings.TrimPrefix(line, "old mode "))
		case strings.HasPrefix(line, "deleted file mode "):
			oldMode = strings.TrimSpace(strings.TrimPrefix(line, "deleted file mode "))
		case strings.HasPrefix(line, "new mode "):
			newMode = strings.TrimSpace(strings.TrimPrefix(line, "new mode "))
		case strings.HasPrefix(line, "new file mode "):
			newMode = strings.TrimSpace(strings.TrimPrefix(line, "new file mode "))
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		}
		if inHunk {
			body.WriteString(line)
		}
	}
	if oldMode != "" && newMode != "" {
		return "old mode " + oldMode + "\nnew mode " + newMode + "\n" + body.String()
	}
	return body.String()
}

func atoi32(s string) int32 {
	n, _ := strconv.ParseInt(s, 10, 32)
	return int32(n)
}

// onBranch brings the branch of the copy to where the agent went on from, when
// it left that branch.
func (w workspace) onBranch(ctx context.Context) error {
	ref := "refs/heads/" + w.Branch
	if gitLine(ctx, w.Copy, "symbolic-ref", "--quiet", "HEAD") == ref {
		return nil
	}
	is, was := gitLine(ctx, w.Copy, "rev-parse", "--verify", "HEAD^{commit}"), gitLine(ctx, w.Copy, "rev-parse", "--verify", ref+"^{commit}")
	if was != "" {
		if _, err := git(ctx, w.Copy, nil, "merge-base", "--is-ancestor", was, is); err != nil {
			return fmt.Errorf("the agent left its branch %s and went on somewhere else. Ask it to bring its work back to that branch", w.Branch)
		}
	}
	if _, err := git(ctx, w.Copy, nil, "update-ref", ref, is, orElse(was, strings.Repeat("0", len(is)))); err != nil {
		return err
	}
	_, err := git(ctx, w.Copy, nil, "symbolic-ref", "HEAD", ref)
	return err
}

// commit puts everything in the copy on its branch.
func (w workspace) commit(ctx context.Context, message string) error {
	if err := w.same(ctx); err != nil {
		return err
	}
	if err := w.onBranch(ctx); err != nil {
		return err
	}
	w.plain(ctx)
	if err := w.nested(ctx); err != nil {
		return err
	}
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

// since is what the changes of the copy are compared with. An agent that
// brought its branch up to date did not write those changes.
func (w workspace) since(ctx context.Context) string {
	if on := gitLine(ctx, w.Repo, "rev-parse", "HEAD"); on != "" {
		if common := gitLine(ctx, w.Copy, "merge-base", "HEAD", on); common != "" {
			return common
		}
	}
	return w.Base
}

// nested fails when a git project inside the copy has work that is only there,
// because git keeps no more of it than the name of a commit.
func (w workspace) nested(ctx context.Context) error {
	only := func(name string) error {
		return fmt.Errorf("the folder %s is a git project of its own, and its work is only in this copy. Ask the agent to make plain files of it, or take it out of %s yourself", name, w.Copy)
	}
	for _, name := range links(ctx, w.Copy) {
		dir := filepath.Join(w.Copy, name)
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
			if files, _ := os.ReadDir(dir); len(files) > 0 {
				return only(name) // git looks at nothing in there
			}
			continue
		}
		if said, err := git(ctx, dir, nil, "status", "--porcelain"); err != nil || said != "" {
			return only(name)
		}
	}
	now, err := snapshot(ctx, w.Copy)
	if err != nil {
		return err
	}
	out, err := git(ctx, w.Copy, nil, "diff", "--raw", "--no-renames", "--ignore-submodules=none", "-z", w.since(ctx), now)
	if err != nil {
		return err
	}
	parts := strings.Split(out, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		if f := strings.Fields(parts[i]); len(f) > 1 && f[1] == "160000" {
			if _, err := os.Lstat(filepath.Join(w.Copy, parts[i+1], ".git")); err == nil {
				return only(parts[i+1])
			}
		}
	}
	return nil
}

// had says whether the project has this submodule without the changes.
func (w workspace) had(ctx context.Context, name string) bool {
	out, _ := git(ctx, w.Copy, []string{"GIT_LITERAL_PATHSPECS=1"}, "ls-tree", w.since(ctx), "--", name)
	return strings.HasPrefix(out, "160000 ")
}

// plain lets git see the files of a folder that was a git project and is not
// any more.
func (w workspace) plain(ctx context.Context) {
	for _, name := range links(ctx, w.Copy) {
		dir := filepath.Join(w.Copy, name)
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			continue
		}
		// A submodule of the project is empty here until somebody asks for it.
		if files, _ := os.ReadDir(dir); len(files) > 0 && !w.had(ctx, name) {
			_, _ = git(ctx, w.Copy, []string{"GIT_LITERAL_PATHSPECS=1"}, "rm", "--quiet", "--force", "--cached", "--", name)
		}
	}
}

// settle does what somebody decided about the changes. It saves where it is
// going before a merge, and that it is done before the copy goes, so that a stop
// in between leaves nothing to do twice. A review next to an error is done, and
// only the copy stays.
func (w workspace) settle(ctx context.Context, order, title string, save func(workspace) error) (review string, err error) {
	switch order {
	case runs.OrderKeep:
		review = runs.ReviewKept
		if !w.Settled {
			err = w.keep(ctx, title, save)
		}
	case runs.OrderBranch:
		review = runs.ReviewBranched
		if !w.Settled {
			err = w.commit(ctx, title)
		}
	case runs.OrderDiscard:
		review = runs.ReviewDiscarded
	default:
		err = fmt.Errorf("prosa does not know how to %s changes", order)
	}
	if err != nil {
		return "", err
	}
	if done := w; !w.Settled {
		done.Settled = true
		_ = save(done) // without it the next look finds the same
	}
	// A stop in the middle of this leaves files without the link that makes them a
	// copy, and git does not take those away.
	if _, lerr := os.Lstat(filepath.Join(w.Copy, ".git")); w.Settled && errors.Is(lerr, os.ErrNotExist) {
		err = os.RemoveAll(w.Copy)
	}
	if err == nil {
		err = w.remove(ctx, order != runs.OrderBranch)
	}
	if err != nil && order == runs.OrderDiscard {
		return "", err // the changes are still there
	}
	return review, err
}

// keep brings the changes into the branch that the project is on. One that was
// cut off goes on with the branch that it began with, or not at all.
func (w workspace) keep(ctx context.Context, message string, save func(workspace) error) error {
	if err := w.commit(ctx, message); err != nil {
		return err
	}
	if w.Onto != "" && holds(ctx, w.Repo, w.Onto, "refs/heads/"+w.Branch) {
		return nil
	}
	on := gitLine(ctx, w.Repo, "symbolic-ref", "--short", "HEAD")
	if w.Onto != "" && (on != w.Onto || !holds(ctx, w.Repo, on, w.At)) {
		return fmt.Errorf("the project was on %s when this began, and that is not where it is now, so nothing was brought in. Decide again", w.Onto)
	}
	if on == "" {
		return errors.New("the project is not on a branch right now. Leave the changes as a branch instead")
	}
	if w.Want != "" && on != w.Want {
		return fmt.Errorf("the project is on %s now, and you chose to merge into %s, so nothing was merged. Decide again", on, w.Want)
	}
	who := []string(nil)
	if gitLine(ctx, w.Repo, "config", "user.email") == "" {
		who = []string{"GIT_AUTHOR_NAME=prosa", "GIT_AUTHOR_EMAIL=prosa@localhost", "GIT_COMMITTER_NAME=prosa", "GIT_COMMITTER_EMAIL=prosa@localhost"}
	}
	if gitLine(ctx, w.Repo, "rev-parse", "--quiet", "--verify", "MERGE_HEAD") != "" {
		return errors.New("the project is in the middle of a merge. Finish that first")
	}
	if own := w.inTheWay(ctx); own != "" {
		return fmt.Errorf("the project has its own %s, which is not in git, and these changes bring theirs. Move yours away first, or leave this as a branch", own)
	}
	w.Onto, w.At = on, gitLine(ctx, w.Repo, "rev-parse", "--verify", "HEAD^{commit}")
	if err := save(w); err != nil {
		return fmt.Errorf("prosa could not write down what it was about to do, so nothing was brought in: %w", err)
	}
	out, err := git(ctx, w.Repo, who, "merge", "--no-edit", "--no-verify", w.Branch)
	if err == nil {
		return nil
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

// holds says whether a branch has a commit.
func holds(ctx context.Context, repo, branch, commit string) bool {
	_, err := git(ctx, repo, nil, "merge-base", "--is-ancestor", commit, "refs/heads/"+branch)
	return err == nil
}

// inTheWay is a file of the project that git ignores and a merge would
// replace without a word.
func (w workspace) inTheWay(ctx context.Context) string {
	out, err := git(ctx, w.Repo, nil, "diff", "--name-only", "--no-renames", "--diff-filter=d", "-z", "HEAD..."+w.Branch)
	if err != nil {
		return ""
	}
	for name := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		for at := name; at != "." && at != ""; at = filepath.Dir(at) {
			st, err := os.Lstat(filepath.Join(w.Repo, at))
			if err != nil || at != name && st.IsDir() {
				continue
			}
			if gitLine(ctx, w.Repo, "ls-files", "--", ":(literal)"+at) == "" {
				return at
			}
		}
	}
	return ""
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
