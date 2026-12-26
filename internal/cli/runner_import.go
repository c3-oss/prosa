package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/internal/runner"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
)

// runImporter brings the sessions that the runner started into the store and
// to the server. It reads the files it is given and no others.
type runImporter struct {
	mu    sync.Mutex
	store *store.Store
	log   *slog.Logger
	sent  map[string]string // the hash of what the server has, by session
}

func openRunImporter(ctx context.Context, log *slog.Logger) (*runImporter, error) {
	path, err := paths.StorePath()
	if err != nil {
		return nil, err
	}
	s, err := store.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	if _, err := bindLocalDevice(ctx, s); err != nil {
		_ = s.Close()
		return nil, err
	}
	return &runImporter{store: s, log: log, sent: map[string]string{}}, nil
}

func (i *runImporter) Close() error { return i.store.Close() }

// Import is one more sync of a few files. Without send they stay on this machine.
func (i *runImporter) Import(ctx context.Context, agent, profile string, files []string, send bool) (runner.Conversation, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var imp importer.Importer
	for _, known := range registeredImporters() {
		if known.Name() == agent {
			imp = known
		}
	}
	if imp == nil {
		return runner.Conversation{}, fmt.Errorf("unknown agent %q", agent)
	}
	var push *pusher
	if send {
		var err error
		if push, err = loadPusher(i.store); err != nil {
			return runner.Conversation{}, err
		}
	}
	if push != nil {
		push.logger = i.log
	}
	out := runner.Conversation{Sent: push != nil, Turns: -1}
	var problems []error
	own := ""
	for n, file := range files {
		res, err := imp.Import(ctx, file, i.store, importer.ImportOptions{Profile: profile, Logger: i.log})
		if errors.Is(err, os.ErrNotExist) {
			continue // the agent moved it
		}
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if res.SessionID == "" || res.SkipReason != "" && res.SkipReason != importer.SkipReasonEarlier {
			continue // nothing in it that prosa keeps
		}
		sess, err := i.store.GetSession(ctx, res.SessionID)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if out.Folder == "" && sess.ProjectPath != nil {
			out.Folder = *sess.ProjectPath
		}
		if n == 0 { // the others are of its helpers
			own = sess.ID
		}
		if usd := pricing.SessionCost(sess).USD; usd != nil {
			out.Cost += *usd
		}
		if push == nil || i.sent[sess.ID] == sess.RawHash {
			continue
		}
		switch outcome, err := push.pushSession(ctx, sess.ID); outcome {
		case pushFailed:
			problems, out.Sent = append(problems, err), false
		case pushSkippedRemoteUnavailable:
			out.Sent = false
		default:
			i.sent[sess.ID] = sess.RawHash
		}
	}
	if own != "" {
		var err error
		if out.Turns, err = i.store.CountTurns(ctx, own); err != nil {
			problems = append(problems, err)
		}
	}
	return out, errors.Join(problems...)
}

// loggedIn returns the saved login, or what to do without one.
func loggedIn() (rpc.AuthFile, error) {
	a, err := rpc.LoadAuth()
	if errors.Is(err, os.ErrNotExist) {
		return a, errors.New("this machine is not connected to a prosa server. Run: prosa login --server <address>")
	}
	return a, err
}
