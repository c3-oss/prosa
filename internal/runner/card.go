package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sync"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/runs"
)

// card is what the agents of a card have in common on this machine: one copy
// of the project, where one of them may write at a time.
type card struct {
	r *Runner

	git sync.Mutex // while something is done with the copy

	mu         sync.Mutex
	rec        cardRecord
	readers    int  // agents at work in it that only look
	settling   bool // a decision about it is being carried out
	trying     bool // somebody tells the server about it already
	seq        int64
	changes    []*prosav1.RunChange
	newChanges bool

	sending sync.Mutex
}

// cardRecord is what is on the disk about a card.
type cardRecord struct {
	Card   string    `json:"card"` // such as "bird-radio/12"
	Title  string    `json:"title"`
	Folder string    `json:"folder"`
	Work   workspace `json:"work"`
	Writer string    `json:"writer,omitempty"` // the run that may change something now
	Branch string    `json:"branch,omitempty"`
	Review string    `json:"review,omitempty"`

	Files   int32 `json:"files"`
	Added   int32 `json:"added"`
	Removed int32 `json:"removed"`

	Problem  string `json:"problem,omitempty"`
	Order    string `json:"order,omitempty"`   // to keep, branch or discard, not done yet
	Decided  string `json:"decided,omitempty"` // the last of these orders that was taken, by its key
	Reported bool   `json:"reported"`
}

var boardID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// cardName is the name of a card as a file. The server sends the card, so this
// only takes what cannot be a path.
func cardName(ref string) (string, error) {
	board, number, ok := boards.ParseRef(ref)
	if !ok || len(board) > 80 || !boardID.MatchString(board) {
		return "", fmt.Errorf("%q is not the name of a card", ref)
	}
	return fmt.Sprintf("%s-%d", board, number), nil
}

// card finds what this machine knows about a card, or begins to know it.
func (r *Runner) card(ref string) (*card, error) {
	name, err := cardName(ref)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.cards[name]; c != nil {
		return c, nil
	}
	c := &card{r: r, rec: cardRecord{Card: ref, Reported: true}}
	body, err := os.ReadFile(r.disk.path("cards", name+".json"))
	switch {
	case err == nil:
		if err := json.Unmarshal(body, &c.rec); err != nil {
			return nil, fmt.Errorf("what this machine wrote down about the card %s cannot be read: %w", ref, err)
		}
		c.rec.Card = ref
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	r.cards[name] = c
	return c, nil
}

// save needs c.mu.
func (c *card) save() error {
	name, err := cardName(c.rec.Card)
	if err == nil {
		err = writeJSON(c.r.disk.path("cards", name+".json"), c.rec)
	}
	if err != nil {
		c.r.Log.Error("cannot write what is known about a card", "card", c.rec.Card, "err", err)
	}
	return err
}

// enter gives a run its place on the card. It reports false when the run has
// to wait: somebody else writes, or the changes are being put away.
func (c *card) enter(run string, writes bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.settling || c.rec.Order != "" || writes && c.rec.Writer != "" {
		return false
	}
	if !writes {
		c.readers++
		return true
	}
	// What went wrong with the last decision is what this one may put right.
	was := c.rec.Problem
	c.rec.Writer, c.rec.Problem = run, ""
	if c.save() != nil {
		c.rec.Writer, c.rec.Problem = "", was
		return false
	}
	return true
}

// writes says whether a run is the one that may change something now.
func (c *card) writes(run string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rec.Writer == run
}

// out takes back what enter gave.
func (c *card) out(run string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec.Writer == run {
		c.rec.Writer = ""
		_ = c.save()
		return
	}
	c.readers--
}

// place is where a run works: in the copy when there is one, and otherwise in
// the project. The first one that may change something makes the copy.
func (c *card) place(ctx context.Context, run *prosav1.Run, dir string, writes bool) (workspace, error) {
	c.git.Lock()
	defer c.git.Unlock()
	c.mu.Lock()
	rec := c.rec
	c.mu.Unlock()
	here := false
	if rec.Work.Dir != "" {
		_, err := os.Stat(rec.Work.Dir)
		here = err == nil
	}
	if here && rec.Folder != dir {
		if rec.Review == runs.ReviewOpen {
			return workspace{}, fmt.Errorf("the changes of this card are of another folder, %s. Decide about them first", rec.Folder)
		}
		here = false
	}
	if rec.Work.Repo == "" && inGit(ctx, dir) {
		here = false // it has become a project since then, and gets a copy
	}
	if here || !writes {
		if !here {
			return workspace{Dir: dir}, nil
		}
		return workspace{Dir: rec.Work.Dir}, nil
	}
	left := ""
	if rec.Folder == dir && (rec.Review == runs.ReviewBranched || rec.Review == runs.ReviewOpen) {
		left = rec.Branch // of a decision, or of a copy that somebody took away
	}
	copies := ""
	if inGit(ctx, dir) {
		copies = c.r.copies
	}
	name, err := cardName(rec.Card)
	if err != nil {
		return workspace{}, err
	}
	work, err := openWorkspace(ctx, dir, copies, run.CardTitle, name, left)
	if err != nil {
		return workspace{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rec.Title, c.rec.Folder, c.rec.Work, c.rec.Branch, c.rec.Review = run.CardTitle, dir, work, work.Branch, ""
	c.rec.Files, c.rec.Added, c.rec.Removed, c.rec.Problem, c.rec.Reported = 0, 0, 0, "", false
	c.changes, c.newChanges = nil, true
	return workspace{Dir: work.Dir}, c.save()
}

// copied says whether the agents of the card work in a copy.
func (c *card) copied() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rec.Work.Copy != ""
}

// leftOn is the branch where the work of the card is, when there is no copy.
func (c *card) leftOn() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec.Work.Copy == "" && c.rec.Review == runs.ReviewBranched {
		return c.rec.Branch
	}
	return ""
}

// leave ends the turn of a run. What a writer changed becomes a commit with
// its name, so that the others can see whose it was.
func (c *card) leave(ctx context.Context, run *prosav1.Run, worked bool) error {
	c.git.Lock()
	defer c.git.Unlock()
	defer func() {
		c.out(run.Id)
		c.tidy(ctx)
	}()
	c.mu.Lock()
	writer, work := c.rec.Writer == run.Id, c.rec.Work
	c.mu.Unlock()
	if !writer || !worked {
		return nil
	}
	if work.Copy != "" && c.r.config().open(run.Folder) {
		if _, err := os.Stat(work.Copy); err == nil {
			if err := work.commit(ctx, clip(orElse(run.AgentName, "An agent")+": "+run.CardTitle, 200)); err != nil {
				c.r.Log.Warn("what an agent changed on a card is not committed yet", "card", run.Card, "err", err)
			}
		}
	}
	return c.see(ctx)
}

// look finds out what the card changed, while an agent works in it.
func (c *card) look(ctx context.Context) error {
	c.git.Lock()
	defer c.git.Unlock()
	return c.see(ctx)
}

func (c *card) see(ctx context.Context) error {
	c.mu.Lock()
	work, folder := c.rec.Work, c.rec.Folder
	c.mu.Unlock()
	if work.Base == "" || !c.r.config().open(folder) {
		return nil
	}
	if _, err := os.Stat(work.Dir); err != nil {
		return nil //nolint:nilerr // the copy is gone, so there is nothing to tell
	}
	found, err := work.changes(ctx)
	if err != nil {
		c.r.Log.Warn("cannot tell what a card changed", "card", c.rec.Card, "err", err)
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rec.Files, c.rec.Added, c.rec.Removed = count(found)
	c.rec.Review = ""
	if len(found) > 0 {
		c.rec.Review = runs.ReviewOpen
	}
	c.changes, c.newChanges, c.rec.Reported = found, true, false
	return c.save()
}

// tidy takes away a copy without changes when nobody is in it.
func (c *card) tidy(ctx context.Context) {
	c.mu.Lock()
	work, keep := c.rec.Work, c.rec.Writer != "" || c.readers > 0 || c.rec.Review == runs.ReviewOpen
	c.mu.Unlock()
	if work.Copy == "" || keep {
		return
	}
	gone, left, err := work.removeEmpty(ctx)
	if err != nil {
		c.r.Log.Warn("the copy of a card stays", "copy", work.Copy, "err", err)
	}
	if !gone {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rec.Work, c.rec.Reported = workspace{}, false
	if left {
		c.rec.Review = runs.ReviewBranched
	} else {
		c.rec.Branch = ""
	}
	_ = c.save()
}

// report tells the server what the card changed, when there is something new
// about it.
func (c *card) report(ctx context.Context) error {
	c.sending.Lock()
	defer c.sending.Unlock()
	c.mu.Lock()
	if c.rec.Reported {
		c.mu.Unlock()
		return nil
	}
	c.seq = max(c.seq+1, time.Now().UnixNano())
	rec := c.rec
	req := &prosav1.ReportCardRequest{Seq: c.seq, HasChanges: c.newChanges, Changes: c.changes, Work: &prosav1.CardWork{
		Card: rec.Card, Title: rec.Title, Folder: rec.Folder, Branch: rec.Branch, Review: rec.Review,
		FilesChanged: rec.Files, LinesAdded: rec.Added, LinesRemoved: rec.Removed, Problem: rec.Problem,
	}}
	if rec.Folder != "" && !c.r.config().open(rec.Folder) { // what changed there stays here
		req.HasChanges, req.Changes = false, nil
	}
	c.rec.Reported = true // unless something changes while it is on its way
	if req.HasChanges {
		c.newChanges = false
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := c.r.Client.ReportCard(ctx, connect.NewRequest(req))
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.rec.Reported, c.newChanges = false, c.newChanges || req.HasChanges
		return err
	}
	_ = c.save()
	return nil
}

// push reports until the server has it. A run on the card does this by itself,
// so it is for what happens between two of them.
func (c *card) push(ctx context.Context) {
	c.mu.Lock()
	busy := c.trying
	c.trying = true
	c.mu.Unlock()
	if busy {
		return
	}
	c.r.wait.Go(func() {
		defer func() {
			c.mu.Lock()
			c.trying = false
			c.mu.Unlock()
		}()
		for pause := time.Second; c.report(context.WithoutCancel(ctx)) != nil && ctx.Err() == nil; pause = min(2*pause, time.Minute) {
			sleep(ctx, pause)
		}
	})
}

// settle does what a person decided about the changes of the card. It reports
// whether the server can forget the order.
func (c *card) settle(ctx context.Context, order, onto, by, key string) bool {
	c.mu.Lock()
	if c.settling || key != "" && c.rec.Decided == key {
		c.mu.Unlock()
		c.push(ctx) // the server may not know yet how it went
		return true
	}
	if c.rec.Writer != "" || c.readers > 0 {
		c.mu.Unlock()
		return false
	}
	if key != "" { // or else it goes on with what was decided before
		c.rec.Work.Want = onto
	}
	rec := c.rec
	if rec.Review != runs.ReviewOpen || rec.Work.Copy == "" {
		if rec.Review == "" || rec.Review == runs.ReviewOpen { // it was done before otherwise
			c.rec.Review, c.rec.Problem = runs.ReviewOpen, "The copy with these changes is not on this machine any more."
			if order == runs.OrderDiscard {
				c.rec.Review, c.rec.Problem, c.rec.Branch = runs.ReviewDiscarded, "", ""
			}
		}
		c.rec.Order, c.rec.Reported = "", false
		ok := c.save() == nil
		c.mu.Unlock()
		c.push(ctx)
		return ok
	}
	was := c.rec.Decided
	c.settling, c.rec.Order, c.rec.Problem, c.rec.Decided = true, order, "", orElse(key, was)
	if c.save() != nil {
		c.settling, c.rec.Order, c.rec.Decided = false, "", was
		c.mu.Unlock()
		return false
	}
	c.mu.Unlock()
	var refused error
	if !rec.Work.Settled { // or else it is done, and only the copy is left
		refused = c.r.mayChange(rec.Folder)
	}
	entry := Entry{Event: order, Card: rec.Card, By: by, Folder: rec.Work.Repo, Text: rec.Title}
	if refused != nil {
		entry.Event, entry.Text = "refuse", order+": "+rec.Title
	}
	if by != "" || refused != nil {
		c.r.disk.log(entry)
	}
	c.r.wait.Go(func() {
		c.git.Lock()
		review, err := "", refused
		if err == nil {
			review, err = rec.Work.settle(context.WithoutCancel(ctx), order, rec.Title, func(w workspace) error {
				c.mu.Lock()
				defer c.mu.Unlock()
				c.rec.Work = w
				return c.save()
			})
		}
		c.git.Unlock()
		if err != nil && review != "" { // what was decided is done
			c.r.Log.Warn("the copy of a card stays", "copy", rec.Work.Copy, "err", err)
			err = nil
		}
		c.mu.Lock()
		c.settling, c.rec.Order, c.rec.Reported = false, "", false
		if err != nil {
			c.rec.Problem, c.rec.Work = sentence(err), rec.Work
			c.rec.Work.Settled, c.rec.Work.Onto, c.rec.Work.At, c.rec.Work.Want = false, "", "", ""
		} else {
			c.rec.Review, c.rec.Work = review, workspace{}
			if review != runs.ReviewBranched {
				c.rec.Branch = ""
			}
		}
		_ = c.save()
		c.mu.Unlock()
		c.push(ctx)
	})
	return true
}

// recoverCards goes on with the cards that an earlier runner left in the
// middle. mine are the runs that will leave theirs by themselves.
func (r *Runner) recoverCards(ctx context.Context, mine func(run string) bool) {
	files, _ := r.disk.files("cards")
	for _, f := range files {
		body, err := os.ReadFile(f)
		var rec cardRecord
		if err != nil || json.Unmarshal(body, &rec) != nil {
			r.Log.Warn("what is known about a card cannot be read", "file", f)
			continue
		}
		c, err := r.card(rec.Card)
		if err != nil || rec.Writer != "" && mine(rec.Writer) {
			continue
		}
		if rec.Writer != "" {
			c.out(rec.Writer)
		}
		if rec.Order != "" {
			c.settle(ctx, rec.Order, "", "", "")
			continue
		}
		if !rec.Reported {
			if rec.Work.Copy != "" { // the patches were only in memory
				_ = c.look(ctx)
			}
			c.push(ctx)
		}
	}
}

func count(found []*prosav1.RunChange) (files, added, removed int32) {
	for _, c := range found {
		added += c.Added
		removed += c.Removed
	}
	return int32(len(found)), added, removed //nolint:gosec // a number of files
}
