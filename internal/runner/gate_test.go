package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/runs"
)

func bash(line string) use {
	in, _ := json.Marshal(map[string]string{"command": line})
	return use{Tool: "Bash", Input: in}
}

func TestLookingNeverRunsWhatCouldChangeSomething(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o600))
	require.NoError(t, os.Symlink("/etc", filepath.Join(dir, "out")))

	for _, line := range []string{
		"ls -la", "cat a.txt | head -5", "git log --oneline -5", "git diff HEAD~1 -- a.txt", `grep -rn "func main" .`, "rg -n 'a|b' src 2>/dev/null",
		"find . -name '*.go' && wc -l a.txt", "cat " + filepath.Join(dir, "a.txt"), "git status",
		`cd ` + dir + ` && git ls-files && grep -rn -i "def main\|start\|print(" --include=*.py . | head -50`, "ls; git log", "sed -n '1,40p' a.txt", "sed -n 3p a.txt",
		"git log -n5", "git log -L 1,2:a.txt", "git grep -n5 foo", "tree -L 2", "head -n5 a.txt", "rg -tgo x", "wc -l ./*.txt", `cat "a b"/*.txt`, "ls src/*", `find . -name "*.go"`, `grep -rn ".*x" .`, `grep -n "a != b" a.txt`, `grep "say \"x\"" a.txt`,
	} {
		require.Equal(t, allow, judge(runs.Look, dir, bash(line)), line)
	}
	for _, line := range []string{
		"", "rm a.txt", "echo hi > a.txt", "cat a.txt; rm a.txt", "ls & rm a.txt", "cat $(rm a.txt)", "cat `rm a.txt`", "ls\nrm a.txt",
		"find . -delete", "find . -exec rm {} +", "find . -fprintf x y", "sort -o a.txt a.txt", "sort -ro a.txt a.txt", "sort --output=a.txt a.txt",
		"git commit", "git -c core.pager=sh log", "git diff --output=x", "git diff --ext-diff", "git grep -Osh x", "git branch -D x", "git",
		"rg --pre sh x", "rg --pre=sh x", "cat /etc/passwd", "cat ../secret", "cat ~/x", "cat out/passwd", "cat o*/passwd", "cat [o]ut/passwd", "grep -rR x .", "find -L .", "grep -f/etc/passwd x", "head --x=/etc/passwd",
		"cat <(ls)", `echo "$HOME"`, "FOO=1 ls", "env ls", "xargs rm", "sudo ls", "tee a.txt", "cat a.txt |", "| cat", "ls !!", "ls \\\nrm", "awk 1", "sed -i s/a/b/ a.txt",
		"cd /etc && cat passwd", "cd out && cat passwd", "cd", "ls;; ls", "sed -n '1p;w x' a.txt", "sed -n 1p a.txt -i", "sed -n 1p out/passwd", "sed -n '1e rm x' a.txt",
		"echo \"a`rm x`\"", `echo "a\\$(rm x)"`, `echo "a`, "echo \"a\nrm\"",
		`cat "[id]"/*`, `cat '[id]'/x*`, `ls "a*"b*`, "git grep -nOrm foo", "git grep '-nOtouch x;:' foo", "git log -LO", "git describe --dirty", "tree -Lo 2 a.txt", "tree -Po x a.txt", "tree -LR 1", "sort *", "wc -l *.go", "cat ?a", "ls -- *", "cat .*/x", "cat ./[[:alpha:]]ut", "cat ./**/x", "cat ./.*/x", "sort a.txt ''*",
		"sort --compress-prog=./x a.txt", "sort --files0-from=x", "sort --random-source=/etc/passwd", "git grep --open-files-in-pag=./x a", "git log --outp=x",
		"diff a.txt b.txt", "date -s 0", "rg --hostname-bin=./x a", "rg -z a", "grep --dereference-recursive x .", "tree -R", "tree -o x", "ls --hyperlink", "file -m x a.txt",
	} {
		require.Equal(t, refuse, judge(runs.Look, dir, bash(line)), line)
		require.Equal(t, ask, judge(runs.Edit, dir, bash(line)), line)
	}
	for _, tool := range []string{"Write", "WebFetch", "mcp__mail__send", "Read", "SomethingNew"} {
		require.Equal(t, refuse, judge(runs.Look, dir, use{Tool: tool}), tool)
		require.Equal(t, ask, judge(runs.Edit, dir, use{Tool: tool}), tool)
	}
}

func TestLookingOnlyIgnoresWholeStderrRedirects(t *testing.T) {
	dir := t.TempDir()
	for _, line := range []string{
		"echo ok 2>&1", "ls 2>/dev/null", "echo ok 2>&1; ls",
		"echo ok 2>&1 | wc -c", "echo ok 2>/dev/null && ls",
		`echo ' 2>&1-not-a-redirect'`,
	} {
		require.Equal(t, allow, judge(runs.Look, dir, bash(line)), line)
	}
	for _, line := range []string{
		"echo ok 2>&1-intro.md", "ls missing 2>&1x", "ls 2>/dev/nullx",
		"echo ok 2>&1.txt", "echo ok 2>/dev/null.out",
	} {
		require.Equal(t, refuse, judge(runs.Look, dir, bash(line)), line)
	}
}

func TestAPatternInAFolderWithBrackets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "[id]")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), nil, 0o600))
	require.Equal(t, allow, judge(runs.Look, dir, bash("cat ./*.txt")))
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(dir, "b.txt")))
	require.Equal(t, refuse, judge(runs.Look, dir, bash("cat ./*.txt")))
	require.Equal(t, refuse, judge(runs.Look, dir, bash("cat "+dir+"/*.txt")))
}

func TestLookingWithGitStartsNoProgramOfTheProject(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "init", "-q", dir).Run())
	require.Equal(t, allow, judge(runs.Look, dir, bash("git status")))
	for _, setting := range [][]string{
		{"core.fsmonitor", "./x"}, {"core.pager", "./x"}, {"diff.a.textconv", "./x"}, {"diff.external", "./x"}, {"filter.a.clean", "./x"}, {"include.path", "../x"}, {"pager.log", "./x"}, {"filter.a.clean", "true"},
	} {
		require.NoError(t, exec.Command("git", "-C", dir, "config", setting[0], setting[1]).Run())
		require.Equal(t, refuse, judge(runs.Look, dir, bash("git status")), setting[0])
		require.NoError(t, exec.Command("git", "-C", dir, "config", "--unset", setting[0]).Run())
	}
	require.Equal(t, allow, judge(runs.Look, dir, bash("git status")))
}

func TestAllowingForTheRestOfTheRunCoversWhatItSays(t *testing.T) {
	dir := t.TempDir()
	r, says := ruleFor(bash("go test ./..."), dir)
	require.Equal(t, "commands that begin with go test", says)
	require.True(t, r.covers(bash("go test -run X ./a"), dir))
	for _, line := range []string{"go run .", "go test ./... && rm -rf x", "go test ./... > x", "gofmt", "go"} {
		require.False(t, r.covers(bash(line), dir), line)
	}

	r, says = ruleFor(bash("npm run build"), dir)
	require.Equal(t, "commands that begin with npm run build", says)
	require.False(t, r.covers(bash("npm run deploy"), dir))

	for _, line := range []string{"rm -rf build", "git commit -m x", "python3 x.py", "go test && go build", "A=1 go test"} {
		r, says = ruleFor(bash(line), dir)
		require.Equal(t, "this exact command", says, line)
		require.True(t, r.covers(bash(line), dir))
		require.False(t, r.covers(bash(line+" more"), dir), line)
	}
	r, says = ruleFor(bash("python3 -m unittest 2>&1 | tail -5"), dir)
	require.Equal(t, "commands that begin with python3 -m unittest", says)
	require.True(t, r.covers(bash("git status && python3 -m unittest tests.a"), dir))
	require.False(t, r.covers(bash("python3 -m unittest | tee x"), dir))

	_, says = ruleFor(use{Tool: "Write", Input: json.RawMessage(`{"file_path":"/etc/x"}`)}, dir)
	require.Empty(t, says)
	r, says = ruleFor(use{Tool: "WebFetch", Input: json.RawMessage(`{"url":"https://go.dev/doc"}`)}, dir)
	require.Equal(t, "pages of go.dev", says)
	require.False(t, r.covers(use{Tool: "WebFetch", Input: json.RawMessage(`{"url":"https://go.dev.evil.example/"}`)}, dir))
	require.False(t, rule{}.covers(use{}, dir))
}
