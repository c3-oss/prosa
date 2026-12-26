package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/c3-oss/prosa/internal/paths"
)

// Walk yields every Gemini chat history file under root. Two filenames
// qualify:
//
//   - `chats/session-*.json` — legacy bundle / older live layout, one
//     envelope object per file (see docs/sources/legacy-bundle.md).
//   - `logs.json` — newer live layout, an array of standalone records. It has
//     only the prompts, so it is left out when its session has a chat file.
//
// A missing root returns an empty slice with no error.
func (i *Importer) Walk(ctx context.Context, root string) ([]string, error) {
	var out []string
	logs := map[string]string{} // path -> the short ID of its session
	chats := map[string]bool{}  // short ID, the last part of the file name
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if name == "logs.json" {
			id, empty, err := logSessionID(ctx, path)
			if err != nil {
				if errors.Is(err, paths.ErrNotRegular) {
					return nil
				}
				return err
			}
			if empty {
				return nil
			}
			logs[path], _, _ = strings.Cut(id, "-")
			out = append(out, path)
			return nil
		}
		if strings.HasPrefix(name, "session-") && strings.HasSuffix(name, ".json") {
			f, err := paths.OpenRegular(path)
			if errors.Is(err, paths.ErrNotRegular) {
				return nil
			}
			if err != nil {
				return err
			}
			_ = f.Close()
			stem := strings.TrimSuffix(name, ".json")
			chats[stem[strings.LastIndex(stem, "-")+1:]] = true
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// A project may have two folders, so the chat is not always beside the logs.
	return slices.DeleteFunc(out, func(path string) bool { return logs[path] != "" && chats[logs[path]] }), nil
}

// logSessionID counts records without loading the entire log merely to decide
// whether a chat file supersedes it. Malformed JSON is left for Import to
// report, just as it was before discovery scanned the file incrementally.
func logSessionID(ctx context.Context, path string) (id string, empty bool, err error) {
	f, err := paths.OpenRegular(path)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = f.Close() }()

	dec := json.NewDecoder(f)
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return "", false, nil
	}
	counts := map[string]int{}
	first := map[string]int{}
	rows := 0
	for dec.More() {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		var row message
		if err := dec.Decode(&row); err != nil {
			return "", false, nil
		}
		rows++
		if row.SessionID != "" {
			if counts[row.SessionID] == 0 {
				first[row.SessionID] = rows
			}
			counts[row.SessionID]++
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return "", false, nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", false, nil
	}
	if rows == 0 {
		return "", true, nil
	}
	best := ""
	for candidate, count := range counts {
		if count > counts[best] || count == counts[best] && first[candidate] < first[best] {
			best = candidate
		}
	}
	return best, false, nil
}
