// Package rawstore keeps the raw files of sessions in the places that the owner
// set up: a folder, a bucket or Postgres itself.
// docs/architecture/storage.md explains the design.
package rawstore

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"
)

// Backend keeps files under keys such as "device/agent/2026/01/id/random.jsonl".
// Every implementation passes the tests in conformance_test.go.
type Backend interface {
	// Prepare checks that the folder or bucket is there. With create it makes what is
	// missing, and without it changes nothing.
	Prepare(ctx context.Context, create bool) error
	// Put stores size bytes under key. The file is seen whole or not at all, and
	// replaces the one before.
	Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error
	// Create is Put for a small file that must not be there yet. It fails when it is,
	// also when two callers come at once, and with errNoCreate where that cannot be had.
	Create(ctx context.Context, key string, body []byte) error
	// Open reads length bytes from offset, or up to the end when length is
	// negative. A missing file is ErrNotFound.
	Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	// Size returns ErrNotFound for a missing file, and less than zero when the place does
	// not say.
	Size(ctx context.Context, key string) (int64, error)
	// Remove deletes a file. It is no error when there is none.
	Remove(ctx context.Context, key string) error
	Close() error
}

// tidier is a backend that needs a corner of its own to write. Tidy makes it when it
// is missing and removes what interrupted writes left there.
type tidier interface {
	Tidy(ctx context.Context) error
}

// holder is a folder, where another disk can come to the same path at any moment. What
// Hold returns stays on the disk that was there. Close lets it go.
type holder interface {
	Hold() (Backend, error)
}

// lister is a cloud, where reading a file takes time and can cost money. List tells the
// name and size of every file whose key begins with prefix.
type lister interface {
	List(ctx context.Context, prefix string, tell func(key string, size int64)) error
}

// listPage is how many files one answer of a cloud names. Tests ask for fewer.
var listPage = 1000

// roomer is a backend that knows how much more it can take.
type roomer interface {
	Room(ctx context.Context) (free int64, err error)
}

var errNoCreate = errors.New("this service cannot store a file only if there is none")

// ErrNotFound says that a place answered and does not have the file.
var ErrNotFound = fs.ErrNotExist

// Kind sorts what can be wrong with a place.
type Kind string

const (
	Unreachable Kind = "unreachable" // no answer
	Denied      Kind = "denied"      // the credentials are not accepted
	Expired     Kind = "expired"     // they were, and no longer are
	Gone        Kind = "gone"        // the folder or bucket is not there
	Stranger    Kind = "stranger"    // something else is at the address
	Unmarked    Kind = "unmarked"    // the mark that should be there is not
	Unclaimed   Kind = "unclaimed"   // it has no mark yet, and one cannot be written safely
	Full        Kind = "full"
	ReadOnly    Kind = "read-only"
	Unset       Kind = "unset"   // files are there and the settings do not name it
	Foreign     Kind = "foreign" // the file came there without prosa
	Other       Kind = "other"

	// Why something cannot be done now.
	Busy  Kind = "busy"   // another job is active
	Early Kind = "early"  // a device may still send the file
	Ended Kind = "ended"  // the job has ended
	InUse Kind = "in-use" // a place that needs no accepting
)

// Problem is what is wrong with a place, in words for the owner: what happened
// and what to do about it.
type Problem struct {
	Kind Kind
	Say  string
	Fix  string
	Err  error
}

func (p *Problem) Error() string {
	if p.Fix == "" {
		return p.Say
	}
	return p.Say + " " + p.Fix
}

// Unwrap keeps a place that is gone from looking like a file that is missing.
func (p *Problem) Unwrap() error {
	if errors.Is(p.Err, ErrNotFound) {
		return nil
	}
	return p.Err
}

// AsProblem finds the problem in err. An error without one is an Other.
func AsProblem(err error) *Problem {
	var p *Problem
	if err == nil {
		return nil
	}
	if errors.As(err, &p) {
		return p
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Problem{Kind: Unreachable, Say: "It took too long to answer.", Fix: "Check that it is running and that the server can reach it.", Err: err}
	}
	return &Problem{Kind: Other, Say: "It answered with an error: " + err.Error() + ".", Err: err}
}

// Health is how a place was when it was last looked at.
type Health struct {
	Problem *Problem // nil when it answers
	Latency time.Duration
	Checked time.Time
	Free    int64 // bytes, -1 when unknown
}

// limited reads at most n bytes and closes what is behind it.
type limited struct {
	io.Reader
	io.Closer
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func limit(r io.ReadCloser, n int64) io.ReadCloser {
	if n < 0 {
		return r
	}
	return limited{io.LimitReader(r, n), r}
}
