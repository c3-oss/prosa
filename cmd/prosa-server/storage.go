package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/c3-oss/prosa/internal/server"
	"github.com/c3-oss/prosa/internal/server/rawstore"
	"github.com/c3-oss/prosa/internal/server/storage"
)

const storageUsage = `Shows and changes where the raw files are kept. Reads the settings of the server.

  prosa-server storage                    the places, what is in them, and the job that runs
  prosa-server storage test [name]        write, read and remove a small file
  prosa-server storage move <name>        move every file to a place
      --dry-run                           only say what a move would do, and move nothing
      --remove-old                        remove each old copy once its file has moved, but
                                          not in a move to SFTP
  prosa-server storage use <name>         send only new files to a place
  prosa-server storage check              read every file and compare it with its hash
      --sizes                             only look whether each is there with its right size
  prosa-server storage clean              remove the old copies that moves have left
  prosa-server storage accept <name>      say that a place is the right one, and that no
                                          other prosa uses it or starts in it now
  prosa-server storage pause|continue|stop

A disk behind SFTP can be swapped without prosa noticing, so prosa deletes nothing because
of a file there: clean leaves the old copies of those files, and prosa prune leaves the
files that devices have.

Every command opens the places first. A new one gets a small file that says whose it is.
A move, a check and a clean go on when this command is interrupted, as long as a server runs.
`

// errFound ends a check that found something, so that a script can tell.
var errFound = errors.New("some files are missing, damaged or out of reach")

func runStorage(args []string) error {
	flags := flag.NewFlagSet("storage", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dry := flags.Bool("dry-run", false, "")
	removeOld := flags.Bool("remove-old", false, "")
	sizes := flags.Bool("sizes", false, "")
	var words []string // flags may come before and after the words
	for rest := args; ; {
		if err := flags.Parse(rest); errors.Is(err, flag.ErrHelp) {
			fmt.Print(storageUsage)
			return nil
		} else if err != nil {
			return fmt.Errorf("%w. See prosa-server storage --help", err)
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		words, rest = append(words, rest[0]), rest[1:]
	}
	verb, name := "status", ""
	if len(words) > 0 {
		verb = words[0]
	}
	if len(words) > 1 {
		name = words[1]
	}
	var wrong string
	flags.Visit(func(f *flag.Flag) {
		if verb != "move" && f.Name != "sizes" || verb != "check" && f.Name == "sizes" {
			wrong = f.Name
		}
	})
	switch {
	case wrong != "":
		return fmt.Errorf("storage %s has no --%s. See prosa-server storage --help", verb, wrong)
	case len(words) > 2 || len(words) == 2 && verb != "test" && verb != "move" && verb != "use" && verb != "accept":
		return fmt.Errorf("storage %s does not take %q. See prosa-server storage --help", verb, words[len(words)-1])
	case name == "" && (verb == "move" || verb == "use" || verb == "accept"):
		return fmt.Errorf("say which place: prosa-server storage %s <name>. prosa-server storage lists the names", verb)
	}
	if verb == "help" {
		fmt.Print(storageUsage)
		return nil
	}

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	cfg, err := server.Load()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	pool, err := storage.OpenPG(ctx, cfg.DBURL)
	if err != nil {
		return fmt.Errorf("open postgres: %w", err)
	}
	defer pool.Close()
	files, err := rawstore.Open(ctx, pool, cfg.Storage)
	if err != nil {
		return err
	}
	defer files.Close()
	c := storageCommand{files: files, out: os.Stdout, live: term.IsTerminal(int(os.Stdout.Fd()))}

	var place *rawstore.Place
	if name != "" {
		if place, err = files.Named(name); err != nil {
			return err
		}
	}
	switch verb {
	case "status":
		return c.status(ctx)
	case "test":
		return c.test(ctx, place)
	case "use":
		if place.Unproven {
			c.say("%s", unprovenMove)
		}
		if err := files.Choose(ctx, place); err != nil {
			return err
		}
		c.say("New files go to %s from now on. The others stay where they are.", place.Title())
		return nil
	case "accept":
		job, err := place.Accept(ctx)
		if err != nil {
			return err
		}
		if job == nil {
			c.say("%s is in use now. No session has a file there yet.", place.Title())
			return nil
		}
		c.say("%s is in use again. Now reading every file.", place.Title())
		return c.follow(ctx, job, nil)
	case "move":
		return c.move(ctx, place, *dry, *removeOld)
	case "check":
		job, err := files.Check(ctx, !*sizes)
		return c.follow(ctx, job, err)
	case "clean":
		return c.clean(ctx)
	case "pause", "continue", "stop":
		return c.set(ctx, map[string]string{"pause": rawstore.Paused, "continue": rawstore.Running, "stop": rawstore.Stopped}[verb])
	}
	return fmt.Errorf("there is no storage command %q. See prosa-server storage --help", verb)
}

type storageCommand struct {
	files *rawstore.Files
	out   io.Writer
	live  bool // a terminal, where a line can be written over
}

func (c storageCommand) say(format string, args ...any) { fmt.Fprintf(c.out, format+"\n", args...) }

func (c storageCommand) status(ctx context.Context) error {
	held, err := c.files.Holdings(ctx)
	if err != nil {
		return err
	}
	current, err := c.files.Current(ctx)
	var away *rawstore.Problem
	if err != nil && !errors.As(err, &away) {
		return err
	}
	w := tabwriter.NewWriter(c.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tPLACE\tFILES\tSIZE\tSTORED\tFREE\tSTATE")
	row := func(name, where string, h rawstore.Holding, free, state string) {
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", name, where, h.Files, size(h.Bytes), size(h.Stored), free, state)
	}
	var troubles []*rawstore.Problem
	if away != nil {
		troubles = append(troubles, away)
	}
	for _, p := range c.files.Places() {
		var mine rawstore.Holding
		for _, h := range held {
			if h.Place == p {
				mine = h
			}
		}
		health, state, free := p.Health(), "ok", "-"
		if health.Problem != nil {
			state = string(health.Problem.Kind)
			troubles = append(troubles, health.Problem)
		}
		if p == current {
			state += ", new files go here"
		}
		if health.Free >= 0 {
			free = size(health.Free)
		}
		row(p.Name, p.Title(), mine, free, state)
	}
	for _, h := range held {
		if h.Place == nil {
			row("-", h.Address, h, "-", "not set up")
		}
	}
	_ = w.Flush()
	for _, p := range troubles {
		c.say("\n%s", p)
	}
	copies, err := c.files.Copies(ctx)
	if err != nil {
		return fmt.Errorf("count the old copies: %w", err)
	}
	if copies.Files > 0 {
		c.say("\n%s left from a move, %s.%s", files(copies.Files, "old copy is", "old copies are"), size(copies.Bytes), cleaning(copies))
	}
	list, total, err := c.files.Troubles(ctx)
	if err != nil {
		return err
	}
	if total > 0 {
		c.say("\n%s missing, damaged or out of reach:", files(total, "file is", "files are"))
		for _, t := range list {
			c.say("  %s  %s  %s", t.SessionID, t.Kind, t.URI)
		}
	}
	job, err := c.files.Active(ctx)
	if err != nil || job == nil {
		return err
	}
	c.say("\n%s", progress(job))
	return nil
}

// cleaning is what a clean does with the old copies.
func cleaning(c rawstore.OldCopies) string {
	switch c.Stay {
	case 0:
		return " prosa-server storage clean removes them."
	case c.Files:
		return " " + rawstore.ErrUnproven.Error()
	}
	return fmt.Sprintf(" prosa-server storage clean removes %d of them. %s", c.Files-c.Stay, rawstore.ErrUnproven)
}

func (c storageCommand) clean(ctx context.Context) error {
	copies, err := c.files.Copies(ctx)
	if err != nil {
		return fmt.Errorf("count the old copies: %w", err)
	}
	if copies.Stay > 0 && copies.Stay < copies.Files {
		c.say("%s. %s", files(copies.Stay, "old copy stays", "old copies stay"), rawstore.ErrUnproven)
	}
	job, err := c.files.Clean(ctx)
	return c.follow(ctx, job, err)
}

func (c storageCommand) test(ctx context.Context, only *rawstore.Place) error {
	failed := false
	for _, p := range c.files.Places() {
		if only != nil && p != only {
			continue
		}
		c.say("%s: %s", p.Name, p.Title())
		for _, s := range p.Test(ctx) {
			if s.Err != nil {
				failed = true
				c.say("  %-14s failed. %s", s.Name, s.Err)
				continue
			}
			c.say("  %-14s %s", s.Name, s.Took.Round(100*time.Microsecond))
		}
	}
	if failed {
		return errors.New("a place does not work")
	}
	return nil
}

const unprovenMove = `Stays:  the old copies, and the files that devices have. A disk behind SFTP can be
        swapped without prosa noticing, so prosa deletes nothing because of a file there.`

func (c storageCommand) move(ctx context.Context, to *rawstore.Place, dry, removeOld bool) error {
	plan, err := c.files.PlanMove(ctx, to)
	if err != nil {
		return err
	}
	c.say("To:     %s (%s)", to.Title(), to.Name)
	for _, h := range plan.From {
		from := h.Address
		if p := h.Place; p != nil {
			from = p.Title() + " (" + p.Name + ")"
		}
		c.say("From:   %s, %d files, %s", from, h.Files, size(h.Bytes))
	}
	room := "about " + size(plan.Need)
	if plan.Free >= 0 {
		room += " of " + size(plan.Free) + " free"
	}
	c.say("Moves:  %d files, %s", plan.Files, size(plan.Bytes))
	c.say("Needs:  %s", room)
	if plan.OutOfReach > 0 {
		c.say("%s in a place that is not set up, so what is there stays.", files(plan.OutOfReach, "file is", "files are"))
	}
	if to.Unproven {
		c.say("%s", unprovenMove)
	}
	if plan.Why != nil {
		return plan.Why
	}
	if removeOld && to.Unproven {
		return errors.New("a move to SFTP does not remove old copies. Start it without --remove-old")
	}
	if dry {
		c.say("No file was moved, and new files go where they went before.")
		return nil
	}
	job, err := c.files.Move(ctx, to, removeOld)
	return c.follow(ctx, job, err)
}

func (c storageCommand) set(ctx context.Context, state string) error {
	job, err := c.files.Active(ctx)
	if err != nil {
		return err
	}
	if job == nil {
		return errors.New("no storage job runs")
	}
	if err := c.files.SetState(ctx, job.ID, state); err != nil {
		return err
	}
	if job.State = state; state == rawstore.Running {
		return c.follow(ctx, job, nil)
	}
	c.say("%s", progress(job))
	return nil
}

// follow shows a job until it ends. The server works on it, or this process when
// no server does.
func (c storageCommand) follow(ctx context.Context, job *rawstore.Job, err error) error {
	if err != nil {
		return err
	}
	work, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan struct{})
	go func() { c.files.Work(work); close(ended) }()
	defer func() { stop(); <-ended }()
	for last := ""; ; {
		now, err := c.files.Job(ctx, job.ID)
		if ctx.Err() != nil {
			return ending(job)
		}
		if err != nil {
			return err
		}
		line := progress(now)
		over := now.State != rawstore.Running
		switch {
		case c.live:
			fmt.Fprint(c.out, "\r\x1b[2K"+line)
			if over {
				fmt.Fprintln(c.out)
			}
		case over || now.Note != last && now.Note != "":
			c.say("%s", line)
		}
		last = now.Note
		if over {
			return ending(now)
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// ending is what a script gets to know: only a job that did everything is no error.
func ending(j *rawstore.Job) error {
	switch j.State {
	case rawstore.Running:
		return fmt.Errorf("the %s is not finished. A server that runs goes on with it, and so does prosa-server storage continue", j.Kind)
	case rawstore.Paused:
		return fmt.Errorf("the %s is paused and not finished. prosa-server storage continue goes on with it", j.Kind)
	case rawstore.Stopped:
		return fmt.Errorf("the %s was stopped before its end", j.Kind)
	}
	var kept, next string
	if j.Kept > 0 {
		kept, next = files(j.Kept, "old copy", "old copies")+" could not be removed", ". prosa-server storage clean tries again"
		if j.Kind == rawstore.JobClean {
			next = ", because prosa did not write it, its place is not set up or does not let prosa delete it, or the file in use went to SFTP meanwhile. Find out which before you delete it by hand"
			if j.Kept > 1 {
				next = ", because prosa did not write them, their place is not set up or does not let prosa delete them, or the files in use went to SFTP meanwhile. Find out which before you delete them by hand"
			}
		}
	}
	switch {
	case j.Failed > 0 && j.Kept > 0:
		return fmt.Errorf("%w, and %s%s", errFound, kept, next)
	case j.Failed > 0 && j.Kind == rawstore.JobClean:
		return fmt.Errorf("%w, so their old copies stay", errFound)
	case j.Failed > 0:
		return errFound
	case j.Kept > 0:
		return errors.New(kept + next)
	}
	return nil
}

func progress(j *rawstore.Job) string {
	s := fmt.Sprintf("%s %s: %d of %d files, %s of %s", strings.ToUpper(j.Kind[:1])+j.Kind[1:], j.State, j.DoneFiles, j.TotalFiles, size(j.DoneBytes), size(j.TotalBytes))
	if j.Fixed > 0 {
		s += fmt.Sprintf(", %d repaired", j.Fixed)
	}
	if j.Failed > 0 {
		s += fmt.Sprintf(", %d missing, damaged or out of reach", j.Failed)
	}
	if j.Kept > 0 {
		s += ", " + files(j.Kept, "old copy stays", "old copies stay")
	}
	if j.Note != "" {
		s += ". " + j.Note
	}
	return s
}

func files(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func size(n int64) string {
	v, unit := float64(n), "B"
	for _, next := range []string{"KB", "MB", "GB", "TB"} {
		if v < 1024 {
			break
		}
		v, unit = v/1024, next
	}
	if v < 10 && unit != "B" {
		return fmt.Sprintf("%.1f %s", v, unit)
	}
	return fmt.Sprintf("%.0f %s", v, unit)
}
