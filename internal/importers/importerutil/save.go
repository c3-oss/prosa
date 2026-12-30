package importerutil

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/projectid"
	"github.com/c3-oss/prosa/internal/rawlock"
	"github.com/c3-oss/prosa/internal/rawversion"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

// Version is a session as its source has it now.
type Version struct {
	Session  session.Session // with RawHash and RawSize
	Tools    []session.ToolUsage
	Turns    []session.Turn
	Hash     string                 // what LastHash returns from now on
	Source   string                 // the file that becomes the raw file, empty for a projection
	Preserve func() (string, error) // writes the raw file and returns where it is
}

// Save puts the raw file and the rows of a version in place, both or neither.
// An earlier version than the stored one changes nothing, unless overwrite is set.
func Save(ctx context.Context, sink importer.Sink, v Version, overwrite bool) (importer.ImportResult, error) {
	sess := v.Session
	res := importer.ImportResult{SessionID: sess.ID, RawHash: sess.RawHash, RawSize: sess.RawSize}

	// Prune takes the same lock before it unlinks, so it cannot delete bytes
	// that this write is publishing.
	release, err := rawlock.Hold(sess.ID)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("lock raw %s: %w", sess.ID, err)
	}
	defer release()

	stored, err := storedSession(ctx, sink, sess.ID)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("read stored session %s: %w", sess.ID, err)
	}
	earlier := v.isEarlier(stored)
	if earlier && !overwrite {
		if err := importer.RecordSkip(ctx, sink, sess.ID, v.Hash, importer.SkipReasonEarlier); err != nil {
			return importer.ImportResult{}, fmt.Errorf("record import skip %s: %w", sess.ID, err)
		}
		slog.Warn("the source has an earlier version of a session, so prosa keeps the one it has",
			"agent", sess.Agent, "session", sess.ID)
		res.Skipped, res.SkipReason = true, importer.SkipReasonEarlier
		return res, nil
	}
	if earlier { // from here on, what was left out before may be later than the stored one
		if err := importer.RecordSkip(ctx, sink, sess.ID, "", importer.SkipReasonEarlier); err != nil {
			return importer.ImportResult{}, fmt.Errorf("forget import skip %s: %w", sess.ID, err)
		}
	}

	before, err := holdOnTo(stored)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("hold on to raw %s: %w", sess.ID, err)
	}
	if err := v.write(ctx, sink, &sess, stored); err != nil {
		if sess.RawPath != "" {
			err = errors.Join(err, os.Remove(sess.RawPath))
		}
		if before != "" {
			err = errors.Join(err, os.Rename(before, stored.RawPath))
		}
		return importer.ImportResult{}, err
	}
	res.RawPath = sess.RawPath
	if before != "" {
		settle(before, stored, sess, earlier)
	}
	return res, nil
}

// SaveProjected is Save for a session whose raw file prosa writes itself.
func SaveProjected(ctx context.Context, sink importer.Sink, v Version, lines []json.RawMessage, overwrite bool) (importer.ImportResult, error) {
	sess := &v.Session
	sess.RawHash, sess.RawSize = HashProjectedLines(lines)
	started := sess.StartedAt
	if started.IsZero() {
		started = time.Unix(0, 0) // the same folder in every import
	}
	v.Preserve = func() (string, error) {
		path, _, _, err := PreserveProjectedJSONL(sess.Agent, sess.ID, started, lines)
		return path, err
	}
	return Save(ctx, sink, v, overwrite)
}

func (v Version) write(ctx context.Context, sink importer.Sink, sess *session.Session, stored session.Session) error {
	sess.RawPath = ""
	path, err := v.Preserve()
	if err != nil {
		return fmt.Errorf("preserve raw %s: %w", sess.ID, err)
	}
	sess.RawPath = path
	projectid.Apply(sess)
	keepIdentity(sess, stored)
	if err := sink.WriteSession(ctx, *sess, v.Tools, v.Turns, v.Hash); err != nil {
		return fmt.Errorf("write session %s: %w", sess.ID, err)
	}
	return nil
}

// storedSession is empty when prosa does not have the session.
func storedSession(ctx context.Context, sink importer.Sink, id string) (session.Session, error) {
	store, ok := sink.(importer.SessionReader)
	if !ok {
		return session.Session{}, nil
	}
	stored, err := store.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return session.Session{}, nil
	}
	return stored, err
}

// isEarlier goes by the last activity and then by the size, as the server does. A
// file that begins with all of the stored one is never earlier. One that begins later than
// the stored one lacks its start, however recent it is: the agent began its file anew when
// the one before was gone.
func (v Version) isEarlier(stored session.Session) bool {
	sess := v.Session
	if stored.ID == "" || stored.RawHash == sess.RawHash {
		return false
	}
	if v.Source != "" && rawversion.OnlyGrows(sess.Agent) && !stored.StartedAt.IsZero() &&
		sess.StartedAt.After(stored.StartedAt) && !continues(v.Source, stored) {
		return true
	}
	c := sess.LastActivityAt.Compare(stored.LastActivityAt)
	if c > 0 || c == 0 && sess.RawSize >= stored.RawSize {
		return false
	}
	if v.Source != "" {
		return !continues(v.Source, stored)
	}
	// Another version of prosa may write the same turns in fewer bytes.
	return c < 0 || stored.ProjectionVersion == sess.ProjectionVersion
}

// keepIdentity keeps the project that is known when the folder is gone, such as a
// removed worktree.
func keepIdentity(sess *session.Session, stored session.Session) {
	if sess.ProjectPath == nil || stored.ProjectPath == nil || *sess.ProjectPath != *stored.ProjectPath {
		return
	}
	if _, err := os.Stat(*sess.ProjectPath); errors.Is(err, fs.ErrNotExist) {
		sess.ProjectRemote, sess.ProjectMarker = stored.ProjectRemote, stored.ProjectMarker
	}
}

// holdOnTo gives a raw file a second name, so that a new version under the first
// one does not end it.
func holdOnTo(stored session.Session) (string, error) {
	path := stored.RawPath
	if path == "" {
		return "", nil
	}
	before := path + ".before"
	hash, _, err := HashAndSize(before)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err == nil && hash == stored.RawHash: // an import ended before its row was written
		err = os.Rename(before, path)
	default:
		err = os.Remove(before)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	err = os.Link(path, before)
	if errors.Is(err, fs.ErrNotExist) { // pruned
		return "", nil
	}
	if err != nil { // no links on this file system
		err = os.Rename(path, before)
	}
	return before, err
}

// settle removes the raw file from before, unless it may hold turns that the new
// one lacks. Then it stays beside it.
func settle(before string, stored, sess session.Session, earlier bool) {
	if earlier || rawversion.OnlyGrows(sess.Agent) && stored.RawHash != sess.RawHash && !continues(sess.RawPath, stored) {
		ext := filepath.Ext(stored.RawPath)
		aside := strings.TrimSuffix(stored.RawPath, ext) + "." + stored.RawHash[:min(12, len(stored.RawHash))] + ext
		slog.Warn("a session does not go on from the version that prosa had, so both files stay",
			"agent", sess.Agent, "session", sess.ID, "before", aside)
		if os.Rename(before, aside) == nil {
			return
		}
	}
	_ = os.Remove(before)
}

func continues(path string, stored session.Session) bool {
	f, err := paths.OpenRegular(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	ok, err := rawversion.Continues(f, stored.RawSize, stored.RawHash)
	return err == nil && ok
}
