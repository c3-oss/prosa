package rawstore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	migrations "github.com/c3-oss/prosa/migrations/server"
)

// subject is one backend under test. wrong is the same place with credentials
// that are not right, or with a kind of its own for what has no credentials.
type subject struct {
	setting Setting
	pool    *pgxpool.Pool
	wrong   func(*Setting)
}

// The emulators are named by variables, as Postgres is. CI has all of them.
func subjects(t *testing.T) map[string]subject {
	t.Helper()
	fresh := "conformance-" + strings.ToLower(rand.Text()[:10])
	badSecret := func(s *Setting) { s.Secret = base64.StdEncoding.EncodeToString([]byte("not the secret")) }
	all := map[string]subject{
		"folder":        {setting: Setting{Address: "file://" + filepath.Join(t.TempDir(), "raw")}},
		"sftp-built-in": {setting: startSFTP(t, nil), wrong: badSecret},
	}
	if pool := testPool(t); pool != nil {
		all["postgres"] = subject{setting: Setting{Address: "postgres:"}, pool: pool}
	}
	add := func(name, variable, address, key, secret string, wrong func(*Setting)) {
		if at := os.Getenv(variable); at != "" {
			all[name] = subject{setting: Setting{Address: strings.NewReplacer("ENDPOINT", at, "FRESH", fresh).Replace(address), Key: key, Secret: secret}, wrong: wrong}
		}
	}
	add("s3", "PROSA_TEST_S3", "s3://FRESH/inner?endpoint=ENDPOINT", "prosa", "prosaprosa", badSecret)
	add("azure", "PROSA_TEST_AZURE", "azblob://devstoreaccount1/FRESH/inner?endpoint=ENDPOINT/devstoreaccount1", "", azuriteKey(), badSecret)
	add("gcs", "PROSA_TEST_GCS", "gs://FRESH/inner?project=test&endpoint=ENDPOINT", "", "", nil)
	add("sftp", "PROSA_TEST_SFTP", "ENDPOINT/raw/FRESH", "", "prosa", badSecret)
	if s, ok := all["sftp"]; ok { // the key of a container is new each time
		b := mustOpen(t, s)
		p := AsProblem(b.Prepare(t.Context(), false))
		require.Equal(t, Stranger, p.Kind, p)
		_, key, _ := strings.Cut(p.Fix, "hostkey=")
		s.setting.Address += "?hostkey=" + strings.Fields(key)[0]
		all["sftp"] = s
	}
	for name, s := range all {
		s.setting.Name, s.setting.Var = name, "PROSA_STORAGE_TEST"
		all[name] = s
	}
	return all
}

// azuriteKey is the public key of every Azurite.
func azuriteKey() string {
	return "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/" + "K1SZFPTOtr/KBHBeksoGMGw=="
}

func mustOpen(t *testing.T, s subject) Backend {
	t.Helper()
	a, err := s.setting.parse(s.pool)
	require.NoError(t, err)
	b, err := a.open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestBackends(t *testing.T) {
	for name, s := range subjects(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			conform(t, s)
		})
	}
}

func conform(t *testing.T, s subject) {
	ctx := t.Context()
	b := mustOpen(t, s)
	if name := t.Name(); !strings.HasSuffix(name, "/postgres") {
		require.Equal(t, Gone, AsProblem(b.Prepare(ctx, false)).Kind, "a place that is not there")
	}
	require.NoError(t, b.Prepare(ctx, true))
	require.NoError(t, b.Prepare(ctx, true), "preparing twice")
	require.NoError(t, b.Prepare(ctx, false))

	put := func(t *testing.T, key string, body []byte) {
		t.Helper()
		require.NoError(t, b.Put(ctx, key, bytes.NewReader(body), int64(len(body))))
	}
	read := func(t *testing.T, key string, offset, length int64) []byte {
		t.Helper()
		rc, err := b.Open(ctx, key, offset, length)
		require.NoError(t, err)
		defer func() { require.NoError(t, rc.Close()) }()
		got, err := io.ReadAll(rc)
		require.NoError(t, err)
		return got
	}
	absent := func(t *testing.T, key string) {
		t.Helper()
		_, err := b.Size(ctx, key)
		require.ErrorIs(t, err, ErrNotFound)
		rc, err := b.Open(ctx, key, 0, -1)
		if err == nil {
			_, err = io.ReadAll(rc)
		}
		require.ErrorIs(t, err, ErrNotFound)
	}

	t.Run("whole and ranges", func(t *testing.T) {
		body := noise(3<<20 + 17) // crosses the rows of Postgres
		put(t, "a/b/file.jsonl", body)
		size, err := b.Size(ctx, "a/b/file.jsonl")
		require.NoError(t, err)
		require.EqualValues(t, len(body), size)
		require.True(t, bytes.Equal(body, read(t, "a/b/file.jsonl", 0, -1)))
		for _, r := range [][2]int64{{0, 1}, {5, 100}, {1<<20 - 3, 7}, {1 << 20, 1 << 20}, {int64(len(body)) - 4, 4}, {int64(len(body)) - 4, 400}, {10, 2 << 20}, {7, 0}} {
			end := min(int64(len(body)), r[0]+r[1])
			require.True(t, bytes.Equal(body[r[0]:end], read(t, "a/b/file.jsonl", r[0], r[1])), "%v", r)
		}
		require.True(t, bytes.Equal(body[2<<20:], read(t, "a/b/file.jsonl", 2<<20, -1)))
	})
	t.Run("empty", func(t *testing.T) {
		put(t, "empty", nil)
		require.Empty(t, read(t, "empty", 0, -1))
		size, err := b.Size(ctx, "empty")
		require.NoError(t, err)
		require.Zero(t, size)
	})
	t.Run("large", func(t *testing.T) {
		body := noise(40 << 20) // several parts for S3
		put(t, "large", body)
		require.True(t, bytes.Equal(body, read(t, "large", 0, -1)))
		require.NoError(t, b.Remove(ctx, "large"))
	})
	t.Run("overwrite", func(t *testing.T) {
		put(t, "again", []byte("a longer first text"))
		put(t, "again", []byte("second"))
		require.Equal(t, "second", string(read(t, "again", 0, -1)))
	})
	t.Run("create", func(t *testing.T) {
		fails := make(chan error, 6)
		for i := range cap(fails) {
			go func() { fails <- b.Create(ctx, "only-one.json", []byte{byte('0' + i)}) }()
		}
		wins := 0
		for range cap(fails) {
			if <-fails == nil {
				wins++
			}
		}
		require.Equal(t, 1, wins)
		before := read(t, "only-one.json", 0, -1)
		require.Len(t, before, 1)
		require.Error(t, b.Create(ctx, "only-one.json", []byte("late")))
		require.Equal(t, before, read(t, "only-one.json", 0, -1))
		require.NoError(t, b.Remove(ctx, "only-one.json"))
		require.NoError(t, b.Create(ctx, "only-one.json", []byte("again")))
	})
	t.Run("missing and removed", func(t *testing.T) {
		absent(t, "no/such/file")
		require.NoError(t, b.Remove(ctx, "no/such/file"))
		put(t, "short/lived", []byte("x"))
		put(t, "short/other", []byte("y"))
		require.NoError(t, b.Remove(ctx, "short/lived"))
		absent(t, "short/lived")
		require.Equal(t, "y", string(read(t, "short/other", 0, -1)))
	})
	t.Run("odd names", func(t *testing.T) {
		for _, key := range []string{"with space/a b.jsonl", "plus+and&amp=1?x#y", "ação/日本.jsonl", "per%20cent%", "dots/..a../.hidden", "~tilde/'quote'", strings.Repeat("long", 40) + "/f"} {
			put(t, key, []byte(key))
			require.Equal(t, key, string(read(t, key, 0, -1)))
			require.NoError(t, b.Remove(ctx, key))
			absent(t, key)
		}
	})
	t.Run("interrupted write", func(t *testing.T) {
		put(t, "steady", []byte("before"))
		for _, key := range []string{"never", "steady"} {
			body := &breaking{ReadSeeker: bytes.NewReader(noise(20 << 20)), after: 9 << 20}
			require.Error(t, b.Put(ctx, key, body, 20<<20))
		}
		absent(t, "never")
		require.Equal(t, "before", string(read(t, "steady", 0, -1)))
		// A body that ends early is not taken for the whole.
		require.Error(t, b.Put(ctx, "never", bytes.NewReader(noise(1000)), 2000))
		absent(t, "never")
	})
	t.Run("canceled write", func(t *testing.T) {
		stop, cancel := context.WithCancel(ctx)
		body := &breaking{ReadSeeker: bytes.NewReader(noise(20 << 20)), after: 9 << 20, then: cancel}
		require.Error(t, b.Put(stop, "canceled", body, 20<<20))
		absent(t, "canceled")
		put(t, "canceled", []byte("works again"))
	})
	t.Run("two writers", func(t *testing.T) {
		one, two := bytes.Repeat([]byte("1"), 2<<20), bytes.Repeat([]byte("2"), 2<<20)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() {
				body := [][]byte{one, two}[i%2]
				errs[i] = b.Put(ctx, "contested", bytes.NewReader(body), int64(len(body)))
			})
		}
		wg.Wait()
		require.NoError(t, errors.Join(errs...))
		got := read(t, "contested", 0, -1)
		require.True(t, bytes.Equal(got, one) || bytes.Equal(got, two), "a mix of both")
	})
	t.Run("packed", func(t *testing.T) {
		body := bytes.Repeat(noise(1000), 900)
		var s spool
		require.NoError(t, pack(&s, bytes.NewReader(body)))
		require.NoError(t, b.Put(ctx, "p.zst", s.Reader(), s.size))
		for _, r := range [][2]int64{{0, -1}, {0, 65536}, {packFrame - 5, 10}, {packFrame*2 + 1, packFrame}, {int64(len(body)) - 3, 50}, {int64(len(body)), 5}} {
			rc, total, err := openPacked(ctx, b, "p.zst", r[0], r[1])
			require.NoError(t, err)
			require.EqualValues(t, len(body), total)
			got, err := io.ReadAll(rc)
			require.NoError(t, err)
			end := int64(len(body))
			if r[1] >= 0 {
				end = min(end, r[0]+r[1])
			}
			require.True(t, bytes.Equal(body[r[0]:end], got), "%v", r)
			require.NoError(t, rc.Close())
		}
	})
	if s.wrong != nil {
		t.Run("wrong credentials", func(t *testing.T) {
			bad := s
			s.wrong(&bad.setting)
			b := mustOpen(t, bad)
			p := AsProblem(b.Prepare(ctx, false))
			require.NotNil(t, p)
			require.Equal(t, Denied, p.Kind, "%v: %v", p, p.Err)
			require.Equal(t, Denied, AsProblem(b.Put(ctx, "x", strings.NewReader("x"), 1)).Kind)
			require.NotContains(t, p.Error(), bad.setting.Secret)
		})
	}
}

// TestUnreachable: nobody listens on the port.
func TestUnreachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	at := l.Addr().String()
	require.NoError(t, l.Close())
	t.Parallel()
	for _, s := range []Setting{
		{Address: "s3://bucket?endpoint=http://" + at, Key: "k", Secret: "s"},
		{Address: "azblob://a/c?endpoint=http://" + at + "/a", Secret: azuriteKey()},
		{Address: "gs://bucket?endpoint=http://" + at},
		{Address: "sftp://u@" + at + "/raw", Secret: "s"},
	} {
		s.Var = "PROSA_STORAGE"
		b := mustOpen(t, subject{setting: s})
		started := time.Now()
		p := AsProblem(b.Prepare(t.Context(), false))
		require.Equal(t, Unreachable, p.Kind, "%s: %v (%v)", s.Address, p, p.Err)
		require.Contains(t, p.Say, at)
		require.Less(t, time.Since(started), 10*time.Second)
	}
}

// TestFullDisk needs a small disk: mount one and name it in PROSA_TEST_SMALL_DISK.
func TestFullDisk(t *testing.T) {
	small := "/dev/shm/" // never written past the limit below
	if at := os.Getenv("PROSA_TEST_SMALL_DISK"); at != "" {
		small = at
	} else {
		t.Skip("PROSA_TEST_SMALL_DISK is not set")
	}
	f := newFolder(path.Join(small, "raw"))
	require.NoError(t, f.Prepare(t.Context(), true))
	require.NoError(t, f.Put(t.Context(), "fits", strings.NewReader("small"), 5))
	free, err := f.Room(t.Context())
	require.NoError(t, err)
	body := noise(int(free) + 1<<20)
	p := AsProblem(f.Put(t.Context(), "too/large", bytes.NewReader(body), int64(len(body))))
	require.Equal(t, Full, p.Kind)
	_, err = f.Size(t.Context(), "too/large")
	require.ErrorIs(t, err, ErrNotFound)
	require.NoError(t, f.Put(t.Context(), "also/fits", strings.NewReader("small"), 5), "the failed write gave its room back")
}

func TestFolderKeepsInside(t *testing.T) {
	dir := t.TempDir()
	f := newFolder(filepath.Join(dir, "raw"))
	require.NoError(t, f.Prepare(t.Context(), true))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secret"), []byte("x"), 0o600))
	require.NoError(t, os.Symlink(dir, filepath.Join(dir, "raw", "out")))
	for _, key := range []string{"../secret", "a/../../secret", "/etc/hostname", "out/secret"} {
		_, err := f.Open(t.Context(), key, 0, -1)
		require.Error(t, err, key)
		require.Error(t, f.Put(t.Context(), key, strings.NewReader("y"), 1), key)
	}
}

func TestFolderThatGoesAwayAndComesBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "raw")
	f := newFolder(dir)
	require.NoError(t, f.Prepare(t.Context(), true))
	require.NoError(t, f.Put(t.Context(), "one", strings.NewReader("1"), 1))
	require.NoError(t, os.Rename(dir, dir+"-away"))
	require.Equal(t, Gone, AsProblem(f.Put(t.Context(), "two", strings.NewReader("2"), 1)).Kind)
	_, err := f.Size(t.Context(), "one")
	require.Equal(t, Gone, AsProblem(err).Kind, "the folder is missing, not the file")
	require.NoError(t, os.Rename(dir+"-away", dir))
	size, err := f.Size(t.Context(), "one")
	require.NoError(t, err)
	require.EqualValues(t, 1, size)
}

func noise(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// breaking fails after some bytes, each time it is read from the start.
type breaking struct {
	io.ReadSeeker
	at, after int64
	then      func()
}

func (b *breaking) Read(p []byte) (int, error) {
	if b.at >= b.after {
		if b.then != nil {
			b.then()
			return b.ReadSeeker.Read(p)
		}
		return 0, errors.New("the client hung up")
	}
	n, err := b.ReadSeeker.Read(p[:min(len(p), 64<<10)])
	b.at += int64(n)
	return n, err
}

func (b *breaking) Seek(offset int64, whence int) (int64, error) {
	at, err := b.ReadSeeker.Seek(offset, whence)
	b.at = at
	return at, err
}

// startSFTP serves a temporary folder with the server of pkg/sftp.
func startSFTP(t *testing.T, handlers *sftp.Handlers) Setting {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)
	config := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if string(password) != "prosa" {
			return nil, errors.New("wrong password")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			wire, err := l.Accept()
			if err != nil {
				return
			}
			go serveSFTP(wire, config, handlers)
		}
	}()
	return Setting{Address: "sftp://prosa@" + l.Addr().String() + path.Join(t.TempDir(), "raw") + "?hostkey=" + ssh.FingerprintSHA256(signer.PublicKey()), Secret: "prosa"}
}

func serveSFTP(wire net.Conn, config *ssh.ServerConfig, handlers *sftp.Handlers) {
	conn, channels, requests, err := ssh.NewServerConn(wire, config)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	go ssh.DiscardRequests(requests)
	for c := range channels {
		channel, requests, err := c.Accept()
		if err != nil {
			return
		}
		if conn.User() == "mute" {
			continue
		}
		go func() {
			for r := range requests {
				_ = r.Reply(r.Type == "subsystem", nil)
			}
		}()
		if handlers != nil {
			go func() { _ = sftp.NewRequestServer(channel, *handlers).Serve(); _ = channel.Close() }()
			continue
		}
		server, err := sftp.NewServer(channel)
		if err != nil {
			return
		}
		go func() { _ = server.Serve(); _ = channel.Close() }()
	}
}

// testPool is a schema of its own with the tables that storage needs.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	at := os.Getenv("PROSA_TEST_PG_URL")
	if at == "" {
		return nil
	}
	cfg, err := pgxpool.ParseConfig(at)
	require.NoError(t, err)
	cfg.MaxConns = 6
	schema := "rawstore_" + strings.ToLower(rand.Text()[:12])
	admin, err := pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	_, err = admin.Exec(t.Context(), `CREATE SCHEMA `+schema)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		admin.Close()
	})
	for _, name := range []string{"0001_init.up.sql", "0050_storage.up.sql"} {
		sql, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		_, err = pool.Exec(t.Context(), string(sql))
		require.NoError(t, err)
	}
	return pool
}

// Whoever stops waiting for a file leaves the others on the same connection alone.
func TestSFTPGivesUpOneFileAlone(t *testing.T) {
	t.Parallel()
	b := mustOpen(t, subject{setting: startSFTP(t, nil)})
	require.NoError(t, b.Prepare(t.Context(), true))
	large := noise(8 << 20)
	require.NoError(t, b.Put(t.Context(), "large", bytes.NewReader(large), int64(len(large))))
	rc, err := b.Open(t.Context(), "large", 0, -1)
	require.NoError(t, err)
	begun := make([]byte, 100)
	_, err = io.ReadFull(rc, begun)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	body := &swapping{Reader: strings.NewReader(string(large)), swap: cancel}
	require.ErrorIs(t, b.Put(ctx, "other", body, int64(len(large))), context.Canceled)
	_, err = b.Size(t.Context(), "other")
	require.ErrorIs(t, err, ErrNotFound)

	rest, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	require.True(t, bytes.Equal(large, append(begun, rest...)))
}

// A removal clears empty folders, also right when a write needs them.
func TestAFolderThatGoesDuringAWrite(t *testing.T) {
	t.Parallel()
	b := newFolder(t.TempDir())
	require.NoError(t, b.Prepare(t.Context(), true))
	ctx, stop := context.WithCancel(t.Context())
	var g sync.WaitGroup
	defer g.Wait()
	defer stop()
	g.Go(func() {
		for ctx.Err() == nil {
			_ = b.Remove(t.Context(), "a/b/c/none")
		}
	})
	for range 300 {
		require.NoError(t, b.Put(t.Context(), "a/b/c/x", strings.NewReader("x"), 1))
		require.NoError(t, b.Remove(t.Context(), "a/b/c/x"))
	}
}

// stays says that no other disk came.
func stays(context.Context) error { return nil }

// The folder may be one that somebody else keeps files in.
func TestOnlyThePartsOfProsaAreSwept(t *testing.T) {
	t.Parallel()
	far := startSFTP(t, nil)
	_, at, _ := strings.Cut(strings.TrimPrefix(far.Address, "sftp://"), "/")
	at, _, _ = strings.Cut(at, "?")
	near := t.TempDir()
	for dir, b := range map[string]interface {
		Backend
		tidier
	}{near: newFolder(near), "/" + at: mustOpen(t, subject{setting: far}).(*remoteFolder)} {
		id := strings.ToLower(rand.Text())
		work := filepath.Join(dir, partDir)
		if dir != near {
			work = filepath.Join(work, id)
		}
		require.NoError(t, os.MkdirAll(work, 0o700))
		long := time.Now().Add(-48 * time.Hour)
		for name, there := range map[string]bool{"archive.tar": true, "prosa-notes.part": true, newPart(): false} {
			file := filepath.Join(work, name)
			require.NoError(t, os.WriteFile(file, nil, 0o600))
			require.NoError(t, os.Chtimes(file, long, long))
			require.NoError(t, b.Prepare(t.Context(), true))
			require.NoError(t, b.Tidy(t.Context(), id, stays))
			_, err := os.Stat(file)
			require.Equal(t, there, err == nil, name)
		}
	}
}

// An SSH server can let everyone in and then say nothing.
func TestSFTPThatNeverStarts(t *testing.T) {
	t.Parallel()
	setting := startSFTP(t, &sftp.Handlers{})
	b := mustOpen(t, subject{setting: setting})
	b.(*remoteFolder).config.User = "mute"
	started := time.Now()
	err := b.Prepare(t.Context(), false)
	require.Equal(t, Unreachable, AsProblem(err).Kind, err)
	require.Less(t, time.Since(started), 2*sshTimeout)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started = time.Now()
	require.Error(t, b.Prepare(ctx, false))
	require.Less(t, time.Since(started), sshTimeout/2)
}

// stuck is a file that never gives its bytes.
type stuck struct{ until <-chan struct{} }

func (s stuck) Fileread(*sftp.Request) (io.ReaderAt, error) { return s, nil }

func (s stuck) ReadAt([]byte, int64) (int, error) {
	<-s.until
	return 0, io.EOF
}

func TestAReadThatHangsCanBeGivenUp(t *testing.T) {
	t.Parallel()
	b := mustOpen(t, subject{setting: startSFTP(t, &sftp.Handlers{FileGet: stuck{t.Context().Done()}})})
	ctx, cancel := context.WithCancel(t.Context())
	rc, err := b.Open(ctx, "k", 0, -1)
	require.NoError(t, err)
	time.AfterFunc(100*time.Millisecond, cancel)
	started := time.Now()
	_, err = io.ReadAll(rc)
	require.Error(t, err)
	_ = rc.Close()
	require.Less(t, time.Since(started), 2*sshPatience)
}

// On the disk of another place the work folder is missing, so nothing changes there.
func TestSFTPChangesOnlyItsOwnDisk(t *testing.T) {
	t.Parallel()
	b := mustOpen(t, subject{setting: startSFTP(t, nil)}).(*remoteFolder)
	mine, theirs := strings.ToLower(rand.Text()), strings.ToLower(rand.Text())
	require.NoError(t, b.Prepare(t.Context(), true))
	require.NoError(t, b.Tidy(t.Context(), theirs, stays))
	held, err := b.Hold(mine)
	require.NoError(t, err)
	require.NoError(t, b.Put(t.Context(), "dev/k", strings.NewReader("x"), 1))
	require.ErrorContains(t, held.Put(t.Context(), "dev/new", strings.NewReader("x"), 1), "Another disk")
	require.ErrorContains(t, held.Remove(t.Context(), "dev/k"), "Another disk")
	require.ErrorContains(t, held.Remove(t.Context(), "dev/codex/2026/k"), "Another disk")
	require.NoDirExists(t, path.Join(b.dir, partDir, mine), "a removal does not make it")
	_, err = b.Size(t.Context(), "dev/k")
	require.NoError(t, err)
	_, err = b.Size(t.Context(), "dev/new")
	require.ErrorIs(t, err, ErrNotFound)

	require.ErrorIs(t, b.Tidy(t.Context(), mine, func(context.Context) error { return errNo }), errNo)
	require.ErrorContains(t, held.Put(t.Context(), "dev/new", strings.NewReader("x"), 1), "Another disk", "its folder does not stay")
	_, err = b.Size(t.Context(), path.Join(partDir, theirs))
	require.NoError(t, err)

	require.NoError(t, b.Tidy(t.Context(), mine, stays), "it is the disk of this place now")
	marked(t, b, mine)
	_, err = b.Size(t.Context(), path.Join(partDir, theirs))
	require.ErrorIs(t, err, ErrNotFound)
	long := "dev/" + strings.Repeat("a", 200) + "/" + strings.Repeat("b", 200)
	require.NoError(t, held.Put(t.Context(), long, strings.NewReader("x"), 1))
	require.NoError(t, held.Remove(t.Context(), long))
	id := "0f8fad5b-d9cd-469f-a165-70867728950e"
	usual := NewKey(id, "claude-code", id, time.Now())
	require.NoError(t, held.Put(t.Context(), usual, strings.NewReader("x"), 1))
	require.NoError(t, held.Remove(t.Context(), usual))
	names := strings.Split(goneName(path.Dir(usual)+"/"+strings.ToLower(rand.Text())+"-"+rand.Text()+".jsonl.zst"), "/")
	require.Len(t, names, 2, "one folder for all of an agent")
	for _, name := range names {
		require.LessOrEqual(t, len(name), 143)
	}
	_, err = b.Size(t.Context(), long)
	require.ErrorIs(t, err, ErrNotFound)
	require.NoError(t, held.Put(t.Context(), "dev/new", strings.NewReader("x"), 1))
	require.NoError(t, held.Remove(t.Context(), "dev/k"))
	require.NoError(t, held.Remove(t.Context(), "dev/k"), "there is none")
	_, err = b.Size(t.Context(), "dev/k")
	require.ErrorIs(t, err, ErrNotFound)
}

// marked gives a backend the mark of a place.
func marked(t *testing.T, b Backend, id string) {
	t.Helper()
	body := `{"id":"` + id + `"}`
	require.NoError(t, b.Put(t.Context(), markName, strings.NewReader(body), int64(len(body))))
}

// clinging is a server that renames files and does not delete them.
type clinging struct {
	sftp.FileCmder
	lets  *atomic.Bool
	plain *atomic.Bool // without the renaming that replaces a file
}

func (c clinging) Filecmd(r *sftp.Request) error {
	if r.Method == "Remove" && !c.lets.Load() {
		return sftp.ErrSSHFxPermissionDenied
	}
	return c.FileCmder.Filecmd(r)
}

func (c clinging) PosixRename(r *sftp.Request) error {
	if c.plain.Load() {
		return sftp.ErrSSHFxOpUnsupported
	}
	return c.FileCmder.(sftp.PosixRenameFileCmder).PosixRename(r)
}

func TestSFTPSaysWhatItCannotRemove(t *testing.T) {
	t.Parallel()
	var lets, plain atomic.Bool
	n := sftp.InMemHandler()
	n.FileCmd = clinging{n.FileCmd, &lets, &plain}
	b := mustOpen(t, subject{setting: startSFTP(t, &n)}).(*remoteFolder)
	id := strings.ToLower(rand.Text())
	require.NoError(t, b.with(t.Context(), func(c *sftp.Client) error { return c.MkdirAll(b.dir) }))
	require.NoError(t, b.Prepare(t.Context(), true))
	require.NoError(t, b.Tidy(t.Context(), id, stays))
	marked(t, b, id)
	held, err := b.Hold(id)
	require.NoError(t, err)
	require.NoError(t, held.Put(t.Context(), "dev/k", strings.NewReader("x"), 1))
	for range 2 {
		require.Equal(t, Denied, AsProblem(held.Remove(t.Context(), "dev/k")).Kind)
		_, err = b.Size(t.Context(), "dev/k")
		require.NoError(t, err, "it keeps its name")
	}
	part := path.Join(b.dir, partDir, id, goneName("dev/k"))
	require.NoError(t, b.with(t.Context(), func(c *sftp.Client) error { return c.PosixRename(path.Join(b.dir, "dev/k"), part) }))
	require.Error(t, held.Remove(t.Context(), "dev/k"))
	_, err = b.Size(t.Context(), "dev/k")
	require.NoError(t, err, "it gets it back from an earlier try")
	require.NoError(t, b.with(t.Context(), func(c *sftp.Client) error { return c.PosixRename(path.Join(b.dir, "dev/k"), part) }))
	lets.Store(true)
	require.NoError(t, held.Remove(t.Context(), "dev/k"), "it goes on with a removal that was interrupted")
	require.ErrorIs(t, b.with(t.Context(), func(c *sftp.Client) error { _, err := c.Stat(part); return err }), ErrNotFound)
	require.NoError(t, held.Remove(t.Context(), "dev/k"), "there is none")

	plain.Store(true)
	for _, at := range []string{"dev/k", path.Join(partDir, id, goneName("dev/k"))} {
		require.NoError(t, b.Put(t.Context(), at, strings.NewReader("x"), 1))
	}
	require.NoError(t, held.Remove(t.Context(), "dev/k"), "an interrupted one is not in the way")
}

// Another place renamed files here before it saw that this is not its disk.
func TestSFTPPutsBackWhatAnotherPlaceTook(t *testing.T) {
	t.Parallel()
	b := mustOpen(t, subject{setting: startSFTP(t, nil)}).(*remoteFolder)
	mine, theirs := strings.ToLower(rand.Text()), strings.ToLower(rand.Text())
	require.NoError(t, b.Prepare(t.Context(), true))
	require.NoError(t, b.Tidy(t.Context(), theirs, stays))
	marked(t, b, mine)
	take := func(key string) {
		require.NoError(t, b.Put(t.Context(), key, strings.NewReader("x"), 1))
		at := path.Join(b.dir, partDir, theirs, goneName(key))
		require.NoError(t, os.MkdirAll(path.Dir(at), 0o700))
		require.NoError(t, os.Rename(path.Join(b.dir, key), at))
	}
	take("dev/codex/2026/a b%2F")
	held, err := b.Hold(theirs)
	require.NoError(t, err)
	require.ErrorIs(t, held.Remove(t.Context(), "dev/codex/2026/a b%2F"), errOtherDisk, "its first try did not end")
	require.NoDirExists(t, path.Dir(path.Join(b.dir, partDir, theirs, goneName("dev/codex/2026/a b%2F"))))
	_, err = b.Size(t.Context(), "dev/codex/2026/a b%2F")
	require.NoError(t, err)

	take("dev/codex/2026/c d%2F")
	require.NoError(t, b.Tidy(t.Context(), mine, stays))
	_, err = b.Size(t.Context(), "dev/codex/2026/c d%2F")
	require.NoError(t, err)
	_, err = b.Size(t.Context(), path.Join(partDir, theirs))
	require.ErrorIs(t, err, ErrNotFound)
}

// The disk changes after the bytes were sent.
func TestSFTPMakesNoFoldersOnAnotherDisk(t *testing.T) {
	t.Parallel()
	b := mustOpen(t, subject{setting: startSFTP(t, nil)}).(*remoteFolder)
	id := strings.ToLower(rand.Text())
	require.NoError(t, b.Prepare(t.Context(), true))
	require.NoError(t, b.Tidy(t.Context(), id, stays))
	held, err := b.Hold(id)
	require.NoError(t, err)
	body := &swapping{Reader: strings.NewReader("x"), swap: func() { _ = os.RemoveAll(path.Join(b.dir, partDir, id)) }}
	require.ErrorContains(t, held.Put(t.Context(), "dev/new", body, 1), "Another disk")
	_, err = b.Size(t.Context(), "dev")
	require.ErrorIs(t, err, ErrNotFound)
}

// opening does something while a file is opened.
type opening func()

func (o opening) Fileread(*sftp.Request) (io.ReaderAt, error) {
	o()
	return strings.NewReader("x"), nil
}

func TestSFTPClosesWhatNobodyWaitsFor(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	b := mustOpen(t, subject{setting: startSFTP(t, &sftp.Handlers{FileGet: opening(cancel)})}).(*remoteFolder)
	rc, err := b.Open(ctx, "k", 0, -1)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, rc)
	client, err := b.connect(t.Context())
	require.NoError(t, err)
	time.Sleep(sshPatience + time.Second)
	again, err := b.connect(t.Context())
	require.NoError(t, err)
	require.Same(t, client, again, "others use the connection")
}

func TestSFTPGivenUpDuringTheHandshake(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0") // it never says anything
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	b := mustOpen(t, subject{setting: Setting{Address: "sftp://prosa@" + l.Addr().String() + "/raw?hostkey=SHA256:x", Secret: "x"}})
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	require.ErrorIs(t, b.Prepare(ctx, false), context.Canceled)
}

func TestSFTPLeavesOutTheBlocksOfRoot(t *testing.T) {
	require.EqualValues(t, 50*4096, usable(&sftp.StatVFS{Bsize: 1 << 20, Frsize: 4096, Bfree: 100, Bavail: 50}))
}
