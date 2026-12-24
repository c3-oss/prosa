package boards

import (
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

func file(path, content string) *prosav1.SkillFile {
	return &prosav1.SkillFile{Path: path, Content: []byte(content)}
}

func TestASkillSaysWhatItIs(t *testing.T) {
	s, err := CheckSkill([]*prosav1.SkillFile{WriteSkill("release-notes", `Write "short" notes`, "Look at the last tag.\r\nThen write.")})
	require.NoError(t, err)
	require.Equal(t, "release-notes", s.Name)
	require.Equal(t, `Write "short" notes`, s.Description)
	require.False(t, s.Scripts)
	require.Equal(t, "Look at the last tag.\nThen write.", SkillBody(string(s.Files[0].Content)))

	folded, err := CheckSkill([]*prosav1.SkillFile{file(SkillFile, "---\nname: x\ndescription: >\n  Two\n  lines\nlicense: MIT\n---\nbody")})
	require.NoError(t, err)
	require.Equal(t, "Two lines", folded.Description)
}

func TestOnlyWhatCanStartNeedsTheMachine(t *testing.T) {
	main := WriteSkill("x", "y", "z")
	for name, f := range map[string]*prosav1.SkillFile{
		"a script":                file("scripts/go.sh", "echo hi"),
		"a file without a kind":   file("tool", "text"),
		"a script called text":    file("notes.md", "#!/bin/sh\necho hi"),
		"text that may start":     {Path: "notes.md", Content: []byte("hi"), Executable: true},
		"text that is not text":   {Path: "notes.txt", Content: []byte{0xff, 0xfe, 0}},
		"a page that has scripts": file("page.html", "<p>"),
	} {
		s, err := CheckSkill([]*prosav1.SkillFile{main, f})
		require.NoError(t, err, name)
		require.True(t, s.Scripts, name)
	}
	one, err := CheckSkill([]*prosav1.SkillFile{main, file("list.csv", "a,b")})
	require.NoError(t, err)
	require.False(t, one.Scripts)
	two, err := CheckSkill([]*prosav1.SkillFile{file("list.csv", "a,c"), main})
	require.NoError(t, err)
	require.NotEqual(t, one.Hash, two.Hash)
}

func TestASkillStaysInItsFolder(t *testing.T) {
	main := WriteSkill("x", "y", "z")
	for _, name := range []string{"", "/etc/passwd", "../x.md", "a/../../x.md", "a//b.md", "./a.md", ".git/config", "a/.b.md", `a\b.md`, "a\nb.md", ".."} {
		_, err := CheckSkill([]*prosav1.SkillFile{main, file(name, "x")})
		require.Error(t, err, name)
	}
	_, err := CheckSkill([]*prosav1.SkillFile{main, file("a", "x"), file("A/b.md", "x")})
	require.Error(t, err)
	for _, head := range []string{"no head", "---\nname: Big Name\ndescription: x\n---\nz", "---\nname: ../x\ndescription: x\n---\nz", "---\nname: x\n---\nz", "---\nname: x\ndescription: y\n---\n"} {
		_, err := CheckSkill([]*prosav1.SkillFile{file(SkillFile, head)})
		require.Error(t, err, head)
	}
}

func TestLeastFreedom(t *testing.T) {
	require.Equal(t, runs.Look, Least(runs.Full, runs.Look, runs.Edit))
	require.Equal(t, runs.Edit, Least(runs.Full, runs.Edit))
	require.Equal(t, runs.Look, Least(runs.Full, "anything"))
}

func TestNames(t *testing.T) {
	board, n, ok := ParseRef(Ref("bird-radio", 12))
	require.True(t, ok)
	require.Equal(t, "bird-radio", board)
	require.EqualValues(t, 12, n)
	for _, s := range []string{"", "12", "/12", "x/", "x/0", "x/-1", "x/y"} {
		_, _, ok := ParseRef(s)
		require.False(t, ok, s)
	}
	require.Equal(t, "coracao-de-mae", Slug("Coração de mãe!", 30))
	require.Equal(t, Doing, ParseColumn("In progress"))
	require.Equal(t, Todo, ParseColumn("to-do"))
	require.Empty(t, ParseColumn("review"))
}
