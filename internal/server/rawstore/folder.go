package rawstore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"
)

// folder keeps files in a directory. os.Root holds every name inside it.
type folder struct {
	dir  string
	mu   sync.Mutex
	root *os.Root
	held bool        // root stays
	dirs *sync.Mutex // locked while the folders of a file are made or cleared
}

const (
	partDir   = ".parts" // where files are written before they get their name
	partStale = 24 * time.Hour
)

var partName = regexp.MustCompile(`^prosa-[A-Z2-7]{26}\.part$`)

func newPart() string { return "prosa-" + rand.Text() + ".part" }

// left says whether an interrupted write of prosa left a file behind. The folder may
// hold files of others.
func left(part fs.FileInfo) bool {
	return partName.MatchString(part.Name()) && part.Mode().IsRegular() && time.Since(part.ModTime()) > partStale
}

func newFolder(dir string) *folder { return &folder{dir: dir, dirs: new(sync.Mutex)} }

// Hold keeps the folder open, so it stays the same one.
func (f *folder) Hold() (Backend, error) {
	root, err := f.openRoot()
	if err != nil {
		return nil, err
	}
	return &folder{dir: f.dir, root: root, held: true, dirs: f.dirs}, nil
}

func (f *folder) Prepare(_ context.Context, create bool) error {
	info, err := os.Stat(f.dir)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return &Problem{Kind: Gone, Say: "The folder " + f.dir + " is not there.", Fix: "If it is on another disk, check that the disk is mounted.", Err: err}
		}
		// Only the last part: a longer missing path is a typo or a disk that is not mounted.
		if err = os.Mkdir(f.dir, 0o700); errors.Is(err, fs.ErrNotExist) {
			return &Problem{Kind: Gone, Say: "The folder " + filepath.Dir(f.dir) + " does not exist, so " + filepath.Base(f.dir) + " cannot be made in it.", Fix: "Create it, or mount the disk it is on.", Err: err}
		}
		if err == nil {
			info, err = os.Stat(f.dir)
		}
	}
	if err != nil {
		return f.explain(err)
	}
	if !info.IsDir() {
		return &Problem{Kind: Gone, Say: f.dir + " is a file, not a folder.", Fix: "Choose another path."}
	}
	if create && isLayer(f.dir) {
		return &Problem{Kind: Gone, Say: "The folder " + f.dir + " is inside the container, so the files would be lost with it.", Fix: "Mount a volume or a folder of the host there."}
	}
	root, err := f.open()
	if err == nil && create {
		err = f.explain(root.MkdirAll(partDir, 0o700))
	}
	return err
}

func (f *folder) Tidy(context.Context) error {
	root, err := f.open()
	if err != nil {
		return err
	}
	if err := root.MkdirAll(partDir, 0o700); err != nil {
		return f.explain(err)
	}
	f.sweep(root)
	return nil
}

// sweep removes what interrupted writes left.
func (f *folder) sweep(root *os.Root) {
	parts, _ := fs.ReadDir(root.FS(), partDir)
	for _, part := range parts {
		if info, err := part.Info(); err == nil && left(info) {
			_ = root.Remove(path.Join(partDir, part.Name()))
		}
	}
}

// open returns the folder that is at the path now. A disk that was mounted
// again is another one, so nothing is kept for long.
func (f *folder) open() (*os.Root, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held {
		return f.root, nil
	}
	if f.root != nil {
		held, err := f.root.Stat(".")
		now, err2 := os.Stat(f.dir)
		if err == nil && err2 == nil && os.SameFile(held, now) {
			return f.root, nil
		}
		_ = f.root.Close()
		f.root = nil
	}
	root, err := f.openRoot()
	if err != nil {
		return nil, err
	}
	f.root = root
	return root, nil
}

func (f *folder) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, &Problem{Kind: Gone, Say: "The folder " + f.dir + " is not there.", Fix: "If it is on another disk, check that the disk is mounted.", Err: err}
		}
		return nil, f.explain(err)
	}
	return root, nil
}

func (f *folder) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) (err error) {
	root, err := f.open()
	if err != nil {
		return err
	}
	part := path.Join(partDir, newPart())
	file, err := root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrNotExist) { // somebody cleared the hidden folder
		if err = root.MkdirAll(partDir, 0o700); err == nil {
			file, err = root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		}
	}
	if err != nil {
		return f.explain(err)
	}
	defer func() {
		if err != nil {
			_ = file.Close()
			_ = root.Remove(part)
			err = f.explain(err)
		}
	}()
	n, err := io.Copy(file, reading(ctx, body))
	if err != nil {
		return err
	}
	if n != size {
		return fmt.Errorf("%d bytes came instead of %d: %w", n, size, io.ErrUnexpectedEOF)
	}
	if err := syncFile(file); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := again(func() error {
		f.dirs.Lock()
		defer f.dirs.Unlock()
		if err := root.MkdirAll(path.Dir(key), 0o700); err != nil {
			return err
		}
		return root.Rename(part, key)
	}); err != nil {
		return err
	}
	return syncDirs(root, path.Dir(key))
}

func (f *folder) Create(_ context.Context, key string, body []byte) (err error) {
	root, err := f.open()
	if err != nil {
		return err
	}
	file, err := root.OpenFile(key, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return f.explain(err)
	}
	_, err = file.Write(body)
	if err = cmpErr(err, syncFile(file), file.Close(), syncDirs(root, path.Dir(key))); err != nil {
		_ = root.Remove(key)
	}
	return f.explain(err)
}

// again repeats what fails because another process clears empty folders at the same
// moment.
func again(do func() error) error {
	for try := 1; ; try++ {
		if err := do(); !errors.Is(err, fs.ErrNotExist) || try == 5 {
			return err
		}
	}
}

// syncDirs makes the new name last, and the folders that were made for it.
func syncDirs(root *os.Root, dir string) error {
	for {
		d, err := root.Open(dir)
		if err != nil {
			return err
		}
		err = syncFile(d)
		_ = d.Close()
		if err != nil || dir == "." {
			return err
		}
		dir = path.Dir(dir)
	}
}

// syncFile leaves out what network disks do not offer.
func syncFile(f *os.File) error {
	err := f.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOTTY) {
		return nil
	}
	return err
}

func (f *folder) Open(_ context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	root, err := f.open()
	if err != nil {
		return nil, err
	}
	file, err := root.Open(key)
	if err != nil {
		return nil, f.explain(err)
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, f.explain(err)
	}
	return limit(file, length), nil
}

func (f *folder) Size(_ context.Context, key string) (int64, error) {
	root, err := f.open()
	if err != nil {
		return 0, err
	}
	info, err := root.Stat(key)
	if err != nil {
		return 0, f.explain(err)
	}
	return info.Size(), nil
}

func (f *folder) Remove(_ context.Context, key string) error {
	root, err := f.open()
	if err != nil {
		return err
	}
	if err := root.Remove(key); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return f.explain(err)
	}
	// Folders that are empty now go too. Removing one with files in it fails.
	f.dirs.Lock()
	defer f.dirs.Unlock()
	for dir := path.Dir(key); dir != "." && root.Remove(dir) == nil; dir = path.Dir(dir) {
	}
	return nil
}

func (f *folder) Room(context.Context) (int64, error) { return freeSpace(f.dir) }

func (f *folder) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.root == nil {
		return nil
	}
	err := f.root.Close()
	f.root = nil
	return err
}

func (f *folder) explain(err error) error {
	var known *Problem
	switch {
	case err == nil || errors.As(err, &known) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return &Problem{Kind: Full, Say: "The disk of " + f.dir + " is full.", Fix: "Free some space, or move the files to a bigger place.", Err: err}
	case errors.Is(err, syscall.EROFS):
		return &Problem{Kind: ReadOnly, Say: "The disk of " + f.dir + " is read-only.", Fix: "Mount it with write access. Disks also turn read-only when they fail.", Err: err}
	case errors.Is(err, fs.ErrPermission):
		return &Problem{Kind: Denied, Say: "The server may not read or write in " + f.dir + ".", Fix: fmt.Sprintf("Give the folder to user %d, which runs the server.", os.Getuid()), Err: err}
	case errors.Is(err, syscall.EIO), errors.Is(err, syscall.ESTALE), errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, syscall.EHOSTDOWN):
		return &Problem{Kind: Unreachable, Say: "The disk of " + f.dir + " does not answer.", Fix: "Check the disk, or the machine that shares it.", Err: err}
	}
	return err
}

// reading stops a copy when ctx ends.
func reading(ctx context.Context, r io.Reader) io.Reader {
	return readerFunc(func(p []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return r.Read(p)
	})
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
