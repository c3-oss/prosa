package rawstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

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
		"folder": {setting: Setting{Address: "file://" + filepath.Join(t.TempDir(), "raw")}},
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
	usual := listPage
	listPage = 7
	t.Cleanup(func() { listPage = usual }) // when every backend is through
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
	if cloud, ok := b.(lister); ok {
		t.Run("list", func(t *testing.T) {
			files := 3*listPage + 1
			g := new(errgroup.Group)
			g.SetLimit(32)
			for i := range files {
				g.Go(func() error {
					body := strings.Repeat("x", i%7)
					return b.Put(ctx, fmt.Sprintf("listed/a b+ç/%04d", i), strings.NewReader(body), int64(len(body)))
				})
			}
			require.NoError(t, g.Wait())
			put(t, "listed-not", []byte("x"))
			got := map[string]int64{}
			require.NoError(t, cloud.List(ctx, "listed/", func(key string, size int64) {
				got[key] += size + 1
			}))
			require.Equal(t, files, len(got))
			for i := range files {
				require.EqualValues(t, i%7+1, got[fmt.Sprintf("listed/a b+ç/%04d", i)], "once, with its size")
			}
			require.NoError(t, cloud.List(ctx, "nothing/", func(key string, _ int64) { t.Error(key) }))
		})
	}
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
		body := bytes.Repeat(noise(1000), packFrame*5/2/1000)
		var s spool
		require.NoError(t, pack(&s, bytes.NewReader(body), int64(len(body))))
		require.NoError(t, b.Put(ctx, "p.zst", s.Reader(), s.size))
		for _, r := range [][2]int64{{0, -1}, {0, 65536}, {packFrame - 5, 10}, {packFrame*2 + 1, packFrame}, {int64(len(body)) - 3, 50}, {int64(len(body)), 5}} {
			rc, total, err := openPacked(ctx, b, "p.zst", int64(len(body)), r[0], r[1])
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
			if b, ok := b.(lister); ok {
				require.Equal(t, Denied, AsProblem(b.List(ctx, "", func(string, int64) {})).Kind)
			}
			require.NotContains(t, p.Error(), bad.setting.Secret)
		})
	}
}

// The emulator of Google Cloud never says that there is a next page.
func TestGoogleListsPageByPage(t *testing.T) {
	t.Parallel()
	var asked []string
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("prefix")+" "+r.URL.Query().Get("pageToken"))
		switch r.URL.Query().Get("pageToken") {
		case "":
			_, _ = io.WriteString(w, `{"items":[{"name":"inner/a/1","size":"10"},{"name":"inner/a/2","size":"20"}],"nextPageToken":"a+b/c="}`)
		case "a+b/c=":
			_, _ = io.WriteString(w, `{"nextPageToken":"last"}`)
		case "last":
			_, _ = io.WriteString(w, `{"items":[{"name":"inner/a/3","size":"30"}]}`)
		}
	}))
	defer google.Close()
	b := mustOpen(t, subject{setting: Setting{Var: "PROSA_STORAGE", Address: "gs://bucket/inner?endpoint=" + google.URL}})
	var got []string
	require.NoError(t, b.(lister).List(t.Context(), "a/", func(key string, size int64) { got = append(got, fmt.Sprint(key, " ", size)) }))
	require.Equal(t, []string{"a/1 10", "a/2 20", "a/3 30"}, got)
	require.Equal(t, []string{"inner/a/ ", "inner/a/ a+b/c=", "inner/a/ last"}, asked)
}

// boasting is a cloud whose files are longer than it says. It speaks all three protocols.
type boasting struct {
	size string // empty when it says none
	body []byte
}

func (c boasting) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
	switch {
	case r.URL.Query().Has("fields") && c.size == "":
		_, _ = io.WriteString(w, `{}`)
	case r.URL.Query().Has("fields"):
		_, _ = fmt.Fprintf(w, `{"size":%q}`, c.size)
	case r.Method != http.MethodHead:
		_, _ = w.Write(c.body)
	case c.size != "":
		w.Header().Set("Content-Length", c.size)
	}
}

// each runs do with every kind of cloud.
func (c boasting) each(t *testing.T, do func(t *testing.T, f *Files, base string)) {
	server := httptest.NewServer(c)
	t.Cleanup(server.Close)
	for name, s := range map[string]Setting{
		"s3":    {Address: "s3://bucket?region=here&endpoint=" + server.URL, Key: "k", Secret: "s"},
		"azure": {Address: "azblob://a/c?endpoint=" + server.URL + "/a", Secret: azuriteKey()},
		"gcs":   {Address: "gs://bucket?endpoint=" + server.URL},
	} {
		t.Run(name, func(t *testing.T) {
			s.Var = "PROSA_STORAGE"
			f, err := Fixed(s)
			require.NoError(t, err)
			do(t, f, f.places[0].Base())
		})
	}
}

func TestACloudThatGivesNoSize(t *testing.T) {
	boasting{body: noise(100)}.each(t, func(t *testing.T, f *Files, base string) {
		for _, key := range []string{"dev/x.jsonl", "dev/x.jsonl.zst"} {
			_, _, err := f.OpenURI(t.Context(), base+key, 100, 0, -1)
			require.ErrorContains(t, err, "there is no size for "+key)
		}
	})
}

func TestACloudThatSendsTooMuch(t *testing.T) {
	boasting{size: "4", body: noise(256 << 10)}.each(t, func(t *testing.T, f *Files, base string) {
		rc, total, err := f.OpenURI(t.Context(), base+"dev/x.jsonl", 4, 0, 4)
		require.NoError(t, err)
		require.EqualValues(t, 4, total)
		got, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.Equal(t, 4, len(got))
		require.NoError(t, rc.Close())

		var s spool
		defer s.Close()
		var bad *fault
		require.ErrorAs(t, f.copyOut(t.Context(), one{uri: base + "dev/x.jsonl", size: 4}, &s), &bad)
		require.Equal(t, "damaged", bad.kind)
		require.EqualValues(t, 5, s.size)
	})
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

// testPool is a schema of its own, where all sessions are of one person.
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
	ups, err := fs.Glob(migrations.FS, "*.up.sql")
	require.NoError(t, err)
	for _, name := range ups {
		sql, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		_, err = pool.Exec(t.Context(), string(sql))
		require.NoError(t, err, name)
	}
	_, err = pool.Exec(t.Context(), `ALTER TABLE sessions ALTER organization_id SET DEFAULT 'org-1', ALTER person_id SET DEFAULT 'person-1'`)
	require.NoError(t, err)
	return pool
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

// The folder may be one that somebody else keeps files in.
func TestOnlyThePartsOfProsaAreSwept(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	b := newFolder(dir)
	work := filepath.Join(dir, partDir)
	require.NoError(t, os.MkdirAll(work, 0o700))
	long := time.Now().Add(-48 * time.Hour)
	for name, there := range map[string]bool{"archive.tar": true, "prosa-notes.part": true, newPart(): false} {
		file := filepath.Join(work, name)
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		require.NoError(t, os.Chtimes(file, long, long))
		require.NoError(t, b.Prepare(t.Context(), true))
		require.NoError(t, b.Tidy(t.Context()))
		_, err := os.Stat(file)
		require.Equal(t, there, err == nil, name)
	}
}
