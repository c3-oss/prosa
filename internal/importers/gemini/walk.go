package gemini

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.TrimSpace(string(data)) == "[]" {
				return nil
			}
			var rows []message
			if json.Unmarshal(data, &rows) == nil { // Import reports a broken file
				logs[path], _, _ = strings.Cut(liveSessionID(rows), "-")
			}
			out = append(out, path)
			return nil
		}
		if strings.HasPrefix(name, "session-") && strings.HasSuffix(name, ".json") {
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
