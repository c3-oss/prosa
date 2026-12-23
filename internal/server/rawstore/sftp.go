package rawstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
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

	pinned *sftp.Client // of the folder that this one is a view of
	of     *remoteFolder
}

const sshTimeout = 10 * time.Second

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
		return nil, explainNet(f.host, err)
	}
	_ = wire.SetDeadline(time.Now().Add(sshTimeout))
	conn, channels, requests, err := ssh.NewClientConn(wire, f.host, f.config)
	if err != nil {
		_ = wire.Close()
		return nil, f.explain(err)
	}
	_ = wire.SetDeadline(time.Time{})
	f.conn = ssh.NewClient(conn, channels, requests)
	client, err := sftp.NewClient(f.conn, sftp.UseConcurrentWrites(true))
	if err != nil {
		_ = f.conn.Close()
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
	if f.pinned != nil {
		stop := context.AfterFunc(ctx, func() { f.of.drop(f.pinned) })
		err := do(f.pinned)
		if !stop() && ctx.Err() != nil {
			return ctx.Err()
		}
		if lost(err) {
			f.of.drop(f.pinned)
		}
		return f.explain(err)
	}
	for try := 0; ; try++ {
		client, err := f.connect(ctx)
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { f.drop(client) })
		err = do(client)
		if !stop() && ctx.Err() != nil {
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

// Pin stays on one connection. A new one could lead to another host or disk.
func (f *remoteFolder) Pin(ctx context.Context) (Backend, error) {
	client, err := f.connect(ctx)
	if err != nil {
		return nil, err
	}
	return &remoteFolder{host: f.host, user: f.user, dir: f.dir, pinned: client, of: f}, nil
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
	return f.Tidy(ctx)
}

func (f *remoteFolder) Tidy(ctx context.Context) error {
	return f.with(ctx, func(c *sftp.Client) error {
		if err := c.MkdirAll(path.Join(f.dir, partDir)); err != nil {
			return err
		}
		parts, _ := c.ReadDir(path.Join(f.dir, partDir))
		for _, part := range parts {
			if time.Since(part.ModTime()) > partStale {
				_ = c.Remove(path.Join(f.dir, partDir, part.Name()))
			}
		}
		return nil
	})
}

func (f *remoteFolder) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	return f.with(ctx, func(c *sftp.Client) (err error) {
		if _, err := body.Seek(0, io.SeekStart); err != nil {
			return err
		}
		part, name := path.Join(f.dir, partDir, rand.Text()), path.Join(f.dir, key)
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
		n, err := file.ReadFrom(io.LimitReader(body, size+1))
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
		if err := c.MkdirAll(path.Dir(name)); err != nil {
			return err
		}
		if err := c.PosixRename(part, name); !unsupported(err) {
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
		rc = limit(file, length)
		return nil
	})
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

func (f *remoteFolder) Remove(ctx context.Context, key string) error {
	return f.with(ctx, func(c *sftp.Client) error {
		if err := c.Remove(path.Join(f.dir, key)); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		for dir := path.Dir(key); dir != "." && c.RemoveDirectory(path.Join(f.dir, dir)) == nil; dir = path.Dir(dir) {
		}
		return nil
	})
}

func (f *remoteFolder) Room(ctx context.Context) (free int64, err error) {
	err = f.with(ctx, func(c *sftp.Client) error {
		vfs, err := c.StatVFS(f.dir)
		if err == nil {
			free = int64(vfs.FreeSpace())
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
		return &Problem{Kind: Denied, Say: f.user + " may not write to " + f.dir + " on " + f.host + ".", Fix: "Give the folder to that user.", Err: err}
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
	return int64(vfs.FreeSpace()), nil
}
