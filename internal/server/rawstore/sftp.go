package rawstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// remoteFolder keeps files in a folder of a server reached by SSH.
type remoteFolder struct {
	host, user, dir string
	config          *ssh.ClientConfig

	mu     sync.Mutex
	conn   *ssh.Client
	client *sftp.Client
}

const (
	sshTimeout  = 10 * time.Second
	sshPatience = 5 * time.Second // for an answer that nobody waits for anymore
)

func newSFTP(host, user, secret, hostKey, dir, variable string) (Backend, error) {
	f := &remoteFolder{host: host, user: user, dir: dir}
	auth := []ssh.AuthMethod{ssh.Password(secret), ssh.KeyboardInteractive(func(_, _ string, asked []string, _ []bool) ([]string, error) {
		answers := make([]string, len(asked))
		for i := range answers {
			answers[i] = secret
		}
		return answers, nil
	})}
	if strings.Contains(secret, "PRIVATE KEY-----") {
		signer, err := ssh.ParsePrivateKey([]byte(secret + "\n"))
		if err != nil {
			var locked *ssh.PassphraseMissingError
			if errors.As(err, &locked) {
				return nil, fmt.Errorf("the private key of %s has a passphrase. Make a key without one for prosa", variable)
			}
			return nil, fmt.Errorf("the private key of %s cannot be read: %w", variable, err)
		}
		auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	}
	f.config = &ssh.ClientConfig{User: user, Auth: auth, Timeout: sshTimeout, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		print := ssh.FingerprintSHA256(key)
		switch hostKey {
		case print:
			return nil
		case "":
			return &Problem{Kind: Stranger, Say: host + " shows the host key " + print + ".", Fix: "If that is your server, add hostkey=" + print + " to the address."}
		}
		return &Problem{Kind: Stranger, Say: host + " shows the host key " + print + ", not the one in the address.", Fix: "Another machine may be answering. If you changed the server, put the new key in the address."}
	}}
	// The key in the address decides which kind is asked for.
	f.config.HostKeyAlgorithms = []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	return f, nil
}

// connect returns the open connection, or a new one when it was lost.
func (f *remoteFolder) connect(ctx context.Context) (*sftp.Client, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client != nil {
		return f.client, nil
	}
	dialer := net.Dialer{Timeout: sshTimeout, KeepAlive: 15 * time.Second}
	wire, err := dialer.DialContext(ctx, "tcp", f.host)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, explainNet(f.host, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = wire.Close() })
	defer stop()
	started := time.Now()
	_ = wire.SetDeadline(started.Add(sshTimeout))
	conn, channels, requests, err := ssh.NewClientConn(wire, f.host, f.config)
	if err != nil {
		_ = wire.Close()
		if ctx.Err() != nil { // that closed it
			return nil, ctx.Err()
		}
		return nil, f.explain(err)
	}
	f.conn = ssh.NewClient(conn, channels, requests)
	client, err := sftp.NewClient(f.conn, sftp.UseConcurrentWrites(true))
	if err == nil {
		err = wire.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = f.conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Since(started) >= sshTimeout {
			return nil, &Problem{Kind: Unreachable, Say: f.host + " lets this user in and then does not answer.", Fix: "Check its SSH server.", Err: err}
		}
		return nil, &Problem{Kind: Denied, Say: f.host + " lets this user in, but does not offer SFTP.", Fix: "Turn on the sftp subsystem of its SSH server.", Err: err}
	}
	f.client = client
	go func() {
		_ = client.Wait()
		f.drop(client)
	}()
	return client, nil
}

func (f *remoteFolder) drop(client *sftp.Client) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client == client && client != nil {
		_ = f.conn.Close()
		f.client, f.conn = nil, nil
	}
}

// with runs do on the connection, and once more on a new one when it was lost.
func (f *remoteFolder) with(ctx context.Context, do func(*sftp.Client) error) error {
	for try := 0; ; try++ {
		client, err := f.connect(ctx)
		if err != nil {
			return err
		}
		ended := f.watch(ctx, client)
		err = do(client)
		ended()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if lost(err) {
			f.drop(client)
			if try == 0 {
				continue
			}
		}
		return f.explain(err)
	}
}

// watch closes the connection when something still goes on a while after ctx has ended.
// Others use the same connection, so it only goes when it hangs.
func (f *remoteFolder) watch(ctx context.Context, client *sftp.Client) (ended func()) {
	over := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-over:
		case <-time.After(sshPatience):
			f.drop(client)
		}
	})
	return sync.OnceFunc(func() { stop(); close(over) })
}

func lost(err error) bool {
	return errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection) || errors.Is(err, net.ErrClosed)
}

func (f *remoteFolder) Prepare(ctx context.Context, create bool) error {
	err := f.with(ctx, func(c *sftp.Client) error {
		info, err := c.Stat(f.dir)
		if errors.Is(err, ErrNotFound) && create {
			if err = c.Mkdir(f.dir); err == nil {
				info, err = c.Stat(f.dir)
			}
		}
		if errors.Is(err, ErrNotFound) {
			return &Problem{Kind: Gone, Say: "The folder " + f.dir + " is not on " + f.host + ".", Fix: "Create it, or check the path and that its disk is mounted.", Err: err}
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return &Problem{Kind: Gone, Say: f.dir + " on " + f.host + " is a file, not a folder.", Fix: "Choose another path."}
		}
		return nil
	})
	if err != nil || !create {
		return err
	}
	return f.with(ctx, func(c *sftp.Client) error { return c.MkdirAll(path.Join(f.dir, partDir)) })
}

// SFTP cannot keep a folder open. So each place has a work folder that is called like its
// id, and every file goes through it when it is written and when it is removed. On the disk
// of another place that folder is not there, and the renaming fails. A copy of a whole disk
// has it too. So the mark is read again after the renaming, which is taken back when that is
// not the mark of this place.
type heldFar struct {
	*remoteFolder
	id, work string
}

var workName = regexp.MustCompile(`^[a-z2-7]{26}$`)

func (f *remoteFolder) Hold(id string) (Backend, error) {
	return heldFar{f, id, path.Join(f.dir, partDir, id)}, nil
}

func (heldFar) Close() error { return nil }

func (f *remoteFolder) Tidy(ctx context.Context, id string, same func(context.Context) error) error {
	parts := path.Join(f.dir, partDir)
	work, made := path.Join(parts, id), false
	err := f.with(ctx, func(c *sftp.Client) error {
		if _, err := c.Stat(work); !errors.Is(err, ErrNotFound) {
			return err
		}
		made = true
		return c.MkdirAll(work)
	})
	if err != nil {
		return err
	}
	if err := same(ctx); err != nil {
		if made { // with it, another disk would take files of this place
			undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), sshPatience)
			defer cancel()
			_ = f.with(undo, func(c *sftp.Client) error { return c.RemoveDirectory(work) })
		}
		return err
	}
	return f.with(ctx, func(c *sftp.Client) error {
		works, _ := c.ReadDir(parts)
		for _, work := range works {
			if !work.IsDir() || !workName.MatchString(work.Name()) {
				continue
			}
			f.sort(c, path.Join(parts, work.Name()), "", work.Name() == id)
			if work.Name() != id {
				_ = c.RemoveDirectory(path.Join(parts, work.Name()))
			}
		}
		return nil
	})
}

// sort clears what is left in a work folder. In the one of another place, which took this
// disk for its own, that also goes for what is new, and removals are taken back.
func (f *remoteFolder) sort(c *sftp.Client, work, inside string, mine bool) {
	files, _ := c.ReadDir(path.Join(work, inside))
	for _, file := range files {
		name := path.Join(inside, file.Name())
		at := path.Join(work, name)
		key, going := strings.CutPrefix(name, goneStart)
		switch {
		case going && file.IsDir():
			f.sort(c, work, name, mine)
			if !mine {
				_ = c.RemoveDirectory(at)
			}
		case going && !mine:
			f.putBack(c, at, key)
		case going && time.Since(file.ModTime()) > partStale, partName.MatchString(name) && (!mine || left(file)):
			_ = c.Remove(at)
		}
	}
}

// putBack gives a file its name again, unless there is one.
func (f *remoteFolder) putBack(c *sftp.Client, at, name string) {
	key, err := url.PathUnescape(name)
	if err != nil || !fs.ValidPath(key) {
		return
	}
	to := path.Join(f.dir, key)
	if _, err := c.Stat(to); errors.Is(err, ErrNotFound) && c.MkdirAll(path.Dir(to)) == nil {
		_ = c.Rename(at, to)
	}
}

func (h heldFar) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	if err := h.put(ctx, h.work, key, body, size); err != nil {
		return h.gone(ctx, err)
	}
	return h.with(ctx, func(c *sftp.Client) error {
		name := path.Join(h.dir, key)
		err := h.same(c)
		if errors.Is(err, errOtherDisk) { // the name is new, so nobody else has this file
			_ = c.Remove(name)
			h.clear(c, key)
		}
		if err != nil {
			return err
		}
		if _, err = c.Stat(name); errors.Is(err, ErrNotFound) {
			return h.otherDisk() // it came and went again
		}
		return err
	})
}

var (
	errOtherDisk = errors.New("the mark is another one")
	errNoWork    = errors.New("the work folder is missing")
)

// same reads the mark of the disk that is there now.
func (h heldFar) same(c *sftp.Client) error {
	file, err := c.Open(path.Join(h.dir, markName))
	if err == nil {
		defer func() { _ = file.Close() }()
		var m mark
		if m, err = readMark(file); err == nil && m.ID == h.id {
			return nil
		}
	}
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, errHalf) {
		return h.otherDisk()
	}
	return err
}

func (h heldFar) otherDisk() error {
	return &Problem{Kind: Other, Say: "Another disk came to " + h.dir + " on " + h.host + " meanwhile.", Fix: "Put the right one back.", Err: errOtherDisk}
}

// gone says that the work folder is not there, when that is why something was not found.
func (h heldFar) gone(ctx context.Context, err error) error {
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	return cmpErr(h.with(ctx, func(c *sftp.Client) error {
		_, err := c.Stat(h.work)
		if errors.Is(err, ErrNotFound) {
			return &Problem{Kind: Other, Say: "The folder " + h.work + " is not on " + h.host + ". Another disk may be there.", Fix: "Put the right one back. In the right one, prosa makes that folder again by itself.", Err: errNoWork}
		}
		return err
	}), err)
}

const (
	goneStart = "gone-"
	goneLong  = 140 // some encrypted disks take little more in one name
)

// goneName is where a file goes in the work folder while it is removed. It is the same each
// time, so that a removal that was interrupted can be finished, and it says where the file
// was, so that it can be put back. The first folder is one for each device and agent.
func goneName(key string) string {
	parts := strings.Split(key, "/")
	names := []string{url.PathEscape(parts[0])}
	for i, part := range parts[1:] {
		last, part := &names[len(names)-1], url.PathEscape(part)
		if (i == 1 && len(parts) > 2) || len(*last)+len("%2F")+len(part) > goneLong {
			names = append(names, part)
		} else {
			*last += "%2F" + part
		}
	}
	return goneStart + strings.Join(names, "/")
}

// moveOut renames a file into the work folder.
func (h heldFar) moveOut(c *sftp.Client, name, part string) error {
	err := h.rename(c, name, part)
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	levels := strings.Split(strings.TrimPrefix(part, h.work+"/"), "/")
	dir := h.work // which is never made here
	for _, level := range levels[:len(levels)-1] {
		dir = path.Join(dir, level)
		if made := c.Mkdir(dir); errors.Is(made, ErrNotFound) {
			return err // it is not the disk of this place
		}
	}
	return h.rename(c, name, part)
}

func (h heldFar) rename(c *sftp.Client, name, part string) error {
	err := c.PosixRename(name, part)
	if !unsupported(err) {
		return err
	}
	// Plain SFTP does not rename over what an interrupted removal left.
	if err = c.Rename(name, part); err != nil && !errors.Is(err, ErrNotFound) && h.same(c) == nil && c.Remove(part) == nil {
		err = c.Rename(name, part)
	}
	return err
}

func (h heldFar) Remove(ctx context.Context, key string) error {
	part, name := path.Join(h.work, goneName(key)), path.Join(h.dir, key)
	for try := 1; ; try++ {
		err := h.with(ctx, func(c *sftp.Client) error {
			missing := h.moveOut(c, name, part)
			if missing != nil && !errors.Is(missing, ErrNotFound) {
				return missing
			}
			err := h.same(c)
			if err == nil {
				err = c.Remove(part)
			}
			// It keeps its name as long as it is there. On another disk that also goes for one
			// that an earlier try has renamed.
			if err != nil && !errors.Is(err, ErrNotFound) && (missing == nil || errors.Is(err, errOtherDisk)) {
				_ = c.Rename(part, name)
			}
			if err == nil {
				h.clear(c, key)
			}
			return err
		})
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if err := h.gone(ctx, err); !errors.Is(err, ErrNotFound) {
			return err
		}
		if _, err := h.Size(ctx, key); errors.Is(err, ErrNotFound) {
			return nil // there is none anymore
		} else if err != nil || try == 3 {
			return cmpErr(err, fmt.Errorf("%s stays on %s", key, h.host))
		}
	}
}

func (f *remoteFolder) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	return f.put(ctx, path.Join(f.dir, partDir), key, body, size)
}

func (f *remoteFolder) put(ctx context.Context, work, key string, body io.ReadSeeker, size int64) error {
	return f.with(ctx, func(c *sftp.Client) (err error) {
		if _, err := body.Seek(0, io.SeekStart); err != nil {
			return err
		}
		part, name := path.Join(work, newPart()), path.Join(f.dir, key)
		file, err := c.Create(part)
		if err != nil {
			return err
		}
		defer func() {
			if err != nil {
				_ = file.Close()
				_ = c.Remove(part)
			}
		}()
		if err := f.private(c, file); err != nil {
			return err
		}
		n, err := file.ReadFrom(io.LimitReader(reading(ctx, body), size+1))
		if err != nil {
			return err
		}
		if n != size {
			return fmt.Errorf("%d bytes came instead of %d: %w", n, size, io.ErrUnexpectedEOF)
		}
		if err := file.Sync(); err != nil && !unsupported(err) {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		err = again(func() error {
			if _, err := c.Stat(part); err != nil {
				return err // on another disk no folder is made
			}
			if err := c.MkdirAll(path.Dir(name)); err != nil {
				return err
			}
			return c.PosixRename(part, name)
		})
		if !unsupported(err) {
			return err
		}
		// Plain SFTP does not rename over a file. Keys are new for each push, so
		// this is rare.
		if err := c.Remove(name); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		return c.Rename(part, name)
	})
}

func (f *remoteFolder) Create(ctx context.Context, key string, body []byte) error {
	return f.with(ctx, func(c *sftp.Client) error {
		name := path.Join(f.dir, key)
		file, err := c.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
		if err != nil {
			return err
		}
		if err = f.private(c, file); err == nil {
			_, err = file.Write(body)
		}
		if err = cmpErr(err, file.Close()); err != nil {
			_ = c.Remove(name)
		}
		return err
	})
}

// private keeps a file from the other users of the host. Without chmod there, the
// file or the folder has to be closed to them already.
func (f *remoteFolder) private(c *sftp.Client, file *sftp.File) error {
	err := file.Chmod(0o600)
	if !unsupported(err) {
		return err
	}
	for _, stat := range []func() (os.FileInfo, error){file.Stat, func() (os.FileInfo, error) { return c.Stat(f.dir) }} {
		info, err := stat()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o077 == 0 {
			return nil
		}
	}
	return &Problem{Kind: Denied, Say: "Other users of " + f.host + " could read the files in " + f.dir + ".", Fix: "Close the folder to them there: chmod 700. prosa cannot do it, because the server does not support that."}
}

func unsupported(err error) bool {
	var status *sftp.StatusError
	return errors.Is(err, sftp.ErrSSHFxOpUnsupported) || (errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxOpUnsupported)
}

func (f *remoteFolder) Open(ctx context.Context, key string, offset, length int64) (rc io.ReadCloser, err error) {
	err = f.with(ctx, func(c *sftp.Client) error {
		file, err := c.Open(path.Join(f.dir, key))
		if err != nil {
			return err
		}
		// A short range is one request, a long one streams.
		if length >= 0 && length <= 1<<20 {
			defer func() { _ = file.Close() }()
			buf := make([]byte, length)
			n, err := file.ReadAt(buf, offset)
			if err != nil && err != io.EOF {
				return err
			}
			rc = io.NopCloser(bytes.NewReader(buf[:n]))
			return nil
		}
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			_ = file.Close()
			return err
		}
		ended := f.watch(ctx, c) // it is read after this returns
		rc = limited{limit(file, length), closerFunc(func() error {
			defer ended()
			return file.Close()
		})}
		return nil
	})
	if err != nil && rc != nil { // ctx ended right after it was opened
		_ = rc.Close()
		rc = nil
	}
	return rc, err
}

func (f *remoteFolder) Size(ctx context.Context, key string) (size int64, err error) {
	err = f.with(ctx, func(c *sftp.Client) error {
		info, err := c.Stat(path.Join(f.dir, key))
		if err == nil {
			size = info.Size()
		}
		return err
	})
	return size, err
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func (f *remoteFolder) Remove(ctx context.Context, key string) error {
	return f.with(ctx, func(c *sftp.Client) error {
		if err := c.Remove(path.Join(f.dir, key)); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		f.clear(c, key)
		return nil
	})
}

// clear removes the folders of a file that are empty now.
func (f *remoteFolder) clear(c *sftp.Client, key string) {
	for dir := path.Dir(key); dir != "." && c.RemoveDirectory(path.Join(f.dir, dir)) == nil; dir = path.Dir(dir) {
	}
}

func (f *remoteFolder) Room(ctx context.Context) (free int64, err error) {
	err = f.with(ctx, func(c *sftp.Client) error {
		vfs, err := c.StatVFS(f.dir)
		if err == nil {
			free = usable(vfs)
		}
		return err
	})
	return free, err
}

func (f *remoteFolder) Close() error {
	f.mu.Lock()
	client := f.client
	f.mu.Unlock()
	f.drop(client)
	return nil
}

func (f *remoteFolder) explain(err error) error {
	var known *Problem
	if err == nil || errors.As(err, &known) || errors.Is(err, ErrNotFound) || errors.Is(err, context.Canceled) {
		return err
	}
	var status *sftp.StatusError
	switch {
	// Message 51 is a refusal too, of a server that ends the questions with it.
	case strings.Contains(err.Error(), "unable to authenticate"), strings.Contains(err.Error(), "unexpected message type 51"):
		return &Problem{Kind: Denied, Say: f.host + " does not let " + f.user + " in.", Fix: "Check the user and the password or key.", Err: err}
	case errors.Is(err, sftp.ErrSSHFxPermissionDenied), errors.Is(err, fs.ErrPermission):
		return &Problem{Kind: Denied, Say: f.user + " may not read or write in " + f.dir + " on " + f.host + ".", Fix: "Give the folder to that user.", Err: err}
	case strings.Contains(strings.ToLower(err.Error()), "no space") || strings.Contains(strings.ToLower(err.Error()), "quota"):
		return &Problem{Kind: Full, Say: "The disk of " + f.host + " is full.", Fix: "Free some space there, or move the files to another place.", Err: err}
	case errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxFailure:
		// SFTP has no code for a full disk. The free space tells it apart.
		if free, e := f.roomNow(); e == nil && free < 4<<20 {
			return &Problem{Kind: Full, Say: "The disk of " + f.host + " is full.", Fix: "Free some space there, or move the files to another place.", Err: err}
		}
		return err
	case lost(err), strings.Contains(err.Error(), "ssh: handshake failed"):
		return &Problem{Kind: Unreachable, Say: f.host + " closed the connection.", Fix: "Check its SSH server.", Err: err}
	}
	return explainNet(f.host, err)
}

func (f *remoteFolder) roomNow() (int64, error) {
	f.mu.Lock()
	client := f.client
	f.mu.Unlock()
	if client == nil {
		return 0, net.ErrClosed
	}
	vfs, err := client.StatVFS(f.dir)
	if err != nil {
		return 0, err
	}
	return usable(vfs), nil
}

// usable leaves out the blocks that are kept for root.
func usable(vfs *sftp.StatVFS) int64 { return int64(vfs.Frsize * vfs.Bavail) }
