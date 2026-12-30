package gemini

import (
	"context"
	"encoding/json"
	"fmt"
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
		chat := strings.HasPrefix(name, "session-") && strings.HasSuffix(name, ".json")
		if !chat && name != "logs.json" {
			return nil
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if name == "logs.json" {
			var ids logIDs
			empty, err := scanLog(ctx, path, func(r logHeader) { ids.add(r.SessionID) })
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil {
				if empty {
					return nil
				}
				logs[path], _, _ = strings.Cut(ids.best(), "-")
			}
			// Import reports a broken file.
			out = append(out, path)
			return nil
		}
		stem := strings.TrimSuffix(name, ".json")
		chats[stem[strings.LastIndex(stem, "-")+1:]] = true
		out = append(out, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// A project may have two folders, so the chat is not always beside the logs.
	return slices.DeleteFunc(out, func(path string) bool { return logs[path] != "" && chats[logs[path]] }), nil
}

type logHeader struct {
	SessionID string `json:"sessionId"`
	Timestamp string `json:"timestamp"`
}

// scanLog reads one record at a time without retaining prompt bodies.
func scanLog(ctx context.Context, path string, visit func(logHeader)) (empty bool, err error) {
	f, err := paths.OpenRegular(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	d := json.NewDecoder(f)
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return false, fmt.Errorf("expected log array in %s", path)
	}
	empty = true
	for d.More() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		var r logHeader
		if err := d.Decode(&r); err != nil {
			return false, err
		}
		empty = false
		visit(r)
	}
	if _, err := d.Token(); err != nil {
		return false, err
	}
	if _, err := d.Token(); err != io.EOF {
		return false, fmt.Errorf("trailing data in %s", path)
	}
	return empty, nil
}

type logIDs struct {
	count map[string]int
	order []string
}

func (ids *logIDs) add(id string) {
	if id == "" {
		return
	}
	if ids.count == nil {
		ids.count = map[string]int{}
	}
	if ids.count[id] == 0 {
		ids.order = append(ids.order, id)
	}
	ids.count[id]++
}

func (ids *logIDs) best() string {
	best := ""
	for _, id := range ids.order {
		if ids.count[id] > ids.count[best] {
			best = id
		}
	}
	return best
}
