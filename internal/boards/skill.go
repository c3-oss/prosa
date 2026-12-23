package boards

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// SkillFile is the file that every skill has.
const SkillFile = "SKILL.md"

const (
	maxSkillFiles = 60
	maxSkillBytes = 1 << 20
	maxSkillAbout = 1024
)

var skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidSkillName reports whether name can be the name of a skill, which is also
// the name of its folder.
func ValidSkillName(name string) bool { return len(name) <= 64 && skillName.MatchString(name) }

// CheckSkill reads the name and the description of a skill and looks at all its
// files. The server does this when somebody saves one, and a machine does it
// again before an agent gets it.
func CheckSkill(files []*prosav1.SkillFile) (*prosav1.Skill, error) {
	if len(files) > maxSkillFiles {
		return nil, fmt.Errorf("a skill has up to %d files, and this one has %d", maxSkillFiles, len(files))
	}
	s := &prosav1.Skill{Files: slices.SortedFunc(slices.Values(files), func(a, b *prosav1.SkillFile) int { return strings.Compare(a.Path, b.Path) })}
	seen, folders := map[string]bool{}, map[string]bool{}
	sum := sha256.New()
	var main *prosav1.SkillFile
	for _, f := range s.Files {
		if err := checkSkillPath(f.Path); err != nil {
			return nil, err
		}
		low := strings.ToLower(f.Path)
		if seen[low] || folders[low] {
			return nil, fmt.Errorf("the skill has two files called %s", f.Path)
		}
		for at := path.Dir(low); at != "."; at = path.Dir(at) {
			if seen[at] {
				return nil, fmt.Errorf("%s is a file and a folder in this skill", at)
			}
			folders[at] = true
		}
		seen[low] = true
		if s.Size += int64(len(f.Content)); s.Size > maxSkillBytes {
			return nil, errors.New("a skill has up to 1 MB")
		}
		if f.Path == SkillFile {
			main = f
		}
		if f.Executable || !plainText(f) {
			s.Scripts = true
		}
		fmt.Fprintf(sum, "%d:%s%t%d:", len(f.Path), f.Path, f.Executable, len(f.Content))
		_, _ = sum.Write(f.Content)
	}
	if main == nil {
		return nil, errors.New("a skill needs a file SKILL.md in its folder")
	}
	s.Hash = hex.EncodeToString(sum.Sum(nil))
	var err error
	if s.Name, s.Description, err = skillHead(string(main.Content)); err != nil {
		return nil, err
	}
	return s, nil
}

func checkSkillPath(p string) error {
	if p == "" || len(p) > 200 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\:\x00\n\r") ||
		path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("a skill cannot have a file called %q", p)
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") {
			return fmt.Errorf("a skill cannot have the hidden file %s", p)
		}
	}
	return nil
}

// plainText says whether a file can only be read. What an agent could start is
// anything else, whatever its name says about it.
func plainText(f *prosav1.SkillFile) bool {
	switch strings.ToLower(path.Ext(f.Path)) {
	case ".md", ".txt", ".csv", ".json", ".yaml", ".yml", ".toml":
		return utf8.Valid(f.Content) && !strings.HasPrefix(string(f.Content), "#!")
	}
	return false
}

// skillHead reads the lines between the two "---" on top of a SKILL.md.
func skillHead(text string) (name, about string, err error) {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	rest, ok := strings.CutPrefix(text, "---\n")
	head, body, closed := strings.Cut(rest, "\n---")
	if !ok || !closed {
		return "", "", errors.New("a SKILL.md begins with --- and has its name and description before the next ---")
	}
	fields := map[string]string{}
	key := ""
	for line := range strings.SplitSeq(head, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' { // goes on from the line before
			fields[key] = strings.TrimSpace(fields[key] + " " + strings.TrimSpace(line))
			continue
		}
		k, v, _ := strings.Cut(line, ":")
		key, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if slices.Contains([]string{"|", ">", "|-", ">-", "|+", ">+"}, v) {
			v = ""
		}
		fields[key] = v
	}
	name, about = unquote(fields["name"]), unquote(fields["description"])
	switch {
	case !ValidSkillName(name):
		return "", "", errors.New("the name of a skill has small letters, digits and hyphens, such as release-notes")
	case about == "":
		return "", "", errors.New("the skill needs a description, which tells an agent when to use it")
	case len(about) > maxSkillAbout:
		return "", "", fmt.Errorf("the description of a skill has up to %d characters", maxSkillAbout)
	case strings.TrimSpace(strings.TrimLeft(body, "-")) == "":
		return "", "", errors.New("the skill has a name and a description and says nothing else")
	}
	return name, about, nil
}

func unquote(s string) string {
	if len(s) > 1 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		q := s[0]
		s = s[1 : len(s)-1]
		if q == '"' {
			return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(s)
		}
		return strings.ReplaceAll(s, "''", "'")
	}
	return s
}

// WriteSkill makes a SKILL.md out of what somebody typed.
func WriteSkill(name, about, body string) *prosav1.SkillFile {
	about = strings.Join(strings.Fields(about), " ")
	quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(about) + `"`
	text := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n", name, quoted, strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")))
	return &prosav1.SkillFile{Path: SkillFile, Content: []byte(text)}
}

// SkillBody is what comes after the head of a SKILL.md.
func SkillBody(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return text
	}
	_, body, ok := strings.Cut(rest, "\n---")
	if !ok {
		return text
	}
	_, body, _ = strings.Cut(body, "\n")
	return strings.TrimSpace(body)
}
