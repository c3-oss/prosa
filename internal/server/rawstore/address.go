package rawstore

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Setting is one place as the environment names it.
type Setting struct {
	Name    string // what the command line and the panel call it
	Var     string // the variable that holds the address, for messages
	Address string
	Key     string
	Secret  string
	Main    bool
}

// address is a parsed setting. Nothing in it is secret.
type address struct {
	Clean string // the address without the options that do not change which place it is
	Base  string // how the raw_uri of its files begins
	Kind  string // "Folder", "Cloudflare R2"
	Where string // the folder or bucket, and the host when it matters
	Pack  bool
	// Unproven is said at Place.
	Unproven bool
	open     func() (Backend, error)
}

const (
	envMain  = "PROSA_STORAGE"
	examples = "Use an address such as file:///var/lib/prosa/raw or s3://my-bucket?endpoint=https://s3.example.com"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// SettingsFromEnv reads PROSA_STORAGE, PROSA_STORAGE_<NAME> and the older
// PROSA_S3_* variables. The first setting is the main one.
func SettingsFromEnv(environ []string) ([]Setting, error) {
	env := map[string]string{}
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = strings.TrimSpace(v)
	}
	var settings []Setting
	for k, v := range env {
		if v == "" || (k != envMain && !strings.HasPrefix(k, envMain+"_")) {
			continue
		}
		rest := strings.TrimPrefix(strings.TrimPrefix(k, envMain), "_")
		if base, part := secretPart(rest); part {
			if env[strings.TrimSuffix(envMain+"_"+base, "_")] == "" {
				return nil, fmt.Errorf("%s is set, but %s is not. %s", k, strings.TrimSuffix(envMain+"_"+base, "_"), examples)
			}
			continue
		}
		s := Setting{Var: k, Address: v, Main: k == envMain, Name: strings.ReplaceAll(strings.ToLower(rest), "_", "-"), Key: env[k+"_KEY"], Secret: env[k+"_SECRET"]}
		if s.Main {
			s.Name = "main"
		}
		if !nameRE.MatchString(s.Name) {
			return nil, fmt.Errorf("%s is not a name for a place. Use letters, digits and _ after %s_", k, envMain)
		}
		if file := env[k+"_SECRET_FILE"]; file != "" {
			if s.Secret != "" {
				return nil, fmt.Errorf("%[1]s_SECRET and %[1]s_SECRET_FILE are both set. Keep one", k)
			}
			secret, err := os.ReadFile(file)
			if err != nil {
				return nil, fmt.Errorf("%s_SECRET_FILE cannot be read: %w", k, err)
			}
			s.Secret = strings.TrimSpace(string(secret))
		}
		settings = append(settings, s)
	}
	if endpoint := env["PROSA_S3_ENDPOINT"]; endpoint != "" {
		s, err := olderS3(env, endpoint)
		if err != nil {
			return nil, err
		}
		s.Main = env[envMain] == ""
		settings = append(settings, s)
	}
	slices.SortFunc(settings, func(a, b Setting) int {
		if a.Main != b.Main {
			if a.Main {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(settings) == 0 || !settings[0].Main {
		return nil, errors.New("PROSA_STORAGE is not set, so there is no place for the raw files. " + examples)
	}
	named := map[string]string{}
	for _, s := range settings {
		if other, ok := named[s.Name]; ok {
			return nil, fmt.Errorf("two places are called %q, set by %s and %s. Rename one", s.Name, other, s.Var)
		}
		named[s.Name] = s.Var
	}
	return settings, nil
}

// secretPart splits "NAS_SECRET" into "NAS" and true.
func secretPart(rest string) (string, bool) {
	for _, part := range []string{"SECRET_FILE", "SECRET", "KEY"} {
		if rest == part {
			return "", true
		}
		if base, ok := strings.CutSuffix(rest, "_"+part); ok {
			return base, true
		}
	}
	return "", false
}

// olderS3 is the place that the PROSA_S3_* variables describe.
func olderS3(env map[string]string, endpoint string) (Setting, error) {
	for _, k := range []string{"PROSA_S3_ACCESS_KEY", "PROSA_S3_SECRET_KEY"} {
		if env[k] == "" {
			return Setting{}, fmt.Errorf("PROSA_S3_ENDPOINT is set, but %s is not", k)
		}
	}
	host := endpoint
	secure := slices.Contains([]string{"1", "t", "true"}, strings.ToLower(env["PROSA_S3_USE_SSL"]))
	if scheme, rest, ok := strings.Cut(endpoint, "://"); ok {
		host, secure = rest, scheme == "https"
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	q := url.Values{"endpoint": {scheme + "://" + strings.TrimSuffix(host, "/")}, "compress": {"off"}}
	q.Set("region", cmp.Or(env["PROSA_S3_REGION"], "us-east-1"))
	bucket := env["PROSA_S3_BUCKET"]
	if bucket == "" {
		bucket = "prosa-raw"
	}
	return Setting{
		Name: "s3", Var: "PROSA_S3_ENDPOINT", Address: "s3://" + bucket + "?" + q.Encode(),
		Key: env["PROSA_S3_ACCESS_KEY"], Secret: env["PROSA_S3_SECRET_KEY"],
	}, nil
}

// parse reads the address of a setting. Its errors name the variable.
func (s Setting) parse(pool *pgxpool.Pool) (address, error) {
	fail := func(format string, args ...any) (address, error) {
		return address{}, fmt.Errorf("%s: %s", s.Var, fmt.Sprintf(format, args...))
	}
	if s.Address == "postgres:" || s.Address == "postgres://" {
		s.Address = "postgres:"
	} else if filepath.IsAbs(s.Address) {
		s.Address = "file://" + s.Address
	}
	scheme, _, _ := strings.Cut(s.Address, ":")
	// A plus sign in a query means a space, and host keys have some.
	u, err := url.Parse(strings.ReplaceAll(s.Address, "+", "%2B"))
	if err != nil || scheme == s.Address {
		return fail("this is not an address. %s", examples)
	}
	if _, has := u.User.Password(); has || (u.User != nil && u.Scheme != "sftp") {
		return fail("take the password out of the address and put it in %s_SECRET, so that the address can be shown", s.Var)
	}
	if strings.Contains(s.Address, "#") {
		return fail("write # as %%23 in the address")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return fail("the options after the question mark cannot be read. A %% in them is written as %%25")
	}
	allow := func(names ...string) error {
		for name := range q {
			if name != "compress" && !slices.Contains(names, name) {
				return fmt.Errorf("%s: a %s address has no option %q. It takes: %s", s.Var, u.Scheme, name, strings.Join(append(names, "compress"), ", "))
			}
		}
		return nil
	}
	a := address{Pack: true}
	switch q.Get("compress") {
	case "", "on", "zstd":
	case "off", "none":
		a.Pack = false
	default:
		return fail("compress is %q. Use on or off", q.Get("compress"))
	}
	prefix := strings.Trim(path.Clean("/"+u.Path), "/")
	if prefix != "" {
		prefix += "/"
	}
	endpoint := q.Get("endpoint")
	if endpoint != "" && !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	end, err := url.Parse(endpoint)
	if err != nil || (endpoint != "" && (end.Host == "" || (end.Scheme != "http" && end.Scheme != "https"))) {
		return fail("the endpoint is not an address. Write it as https://host or http://host:port")
	}
	if end.User != nil || end.RawQuery != "" || end.Fragment != "" {
		return fail("the endpoint has more than a host in it. Keys go into %[1]s_KEY and %[1]s_SECRET, so that the address can be shown", s.Var)
	}
	needs := func(what, example string) error {
		if u.Host == "" {
			return fmt.Errorf("%s: the address has no %s. Write it as %s", s.Var, what, example)
		}
		return nil
	}

	switch u.Scheme {
	case "file":
		if err := allow(); err != nil {
			return address{}, err
		}
		if u.Host != "" || !strings.HasPrefix(u.Path, "/") {
			return fail("a folder needs three slashes and its whole path, as in file:///var/lib/prosa/raw")
		}
		dir := path.Clean(u.Path)
		if dir == "/" {
			return fail("the raw files need a folder of their own, not /")
		}
		a.Kind, a.Where, a.Base = "Folder", dir, "file://"+strings.TrimSuffix(dir, "/")+"/"
		a.open = func() (Backend, error) { return newFolder(dir), nil }
	case "s3":
		if err := cmpErr(allow("endpoint", "region"), needs("bucket", "s3://my-bucket?endpoint=https://s3.example.com")); err != nil {
			return address{}, err
		}
		if (s.Key == "") != (s.Secret == "") {
			return fail("an S3 place needs both %[1]s_KEY and %[1]s_SECRET. Without either, the server uses the AWS credentials of the machine", s.Var)
		}
		if endpoint == "" {
			end = &url.URL{Scheme: "https", Host: "s3.amazonaws.com"}
		}
		if end.Path != "" && end.Path != "/" {
			return fail("the endpoint has a path. Leave the bucket out of it: s3://my-bucket?endpoint=%s://%s", end.Scheme, end.Host)
		}
		a.Kind, a.Where, a.Base = s3Name(end.Host), "bucket "+strings.TrimSuffix(u.Host+"/"+prefix, "/"), "s3://"+u.Host+"/"+prefix
		if a.Kind == "S3" {
			a.Where += " at " + end.Host
		}
		a.open = func() (Backend, error) { return newS3(end, u.Host, prefix, q.Get("region"), s.Key, s.Secret) }
	case "gs":
		if err := cmpErr(allow("endpoint", "project"), needs("bucket", "gs://my-bucket")); err != nil {
			return address{}, err
		}
		a.Kind, a.Where, a.Base = "Google Cloud Storage", "bucket "+strings.TrimSuffix(u.Host+"/"+prefix, "/"), "gs://"+u.Host+"/"+prefix
		a.open = func() (Backend, error) { return newGCS(endpoint, u.Host, prefix, q.Get("project"), s.Secret, s.Var) }
	case "azblob":
		container, rest, _ := strings.Cut(prefix, "/")
		if err := cmpErr(allow("endpoint"), needs("account", "azblob://account/container")); err != nil {
			return address{}, err
		}
		if container == "" {
			return fail("the address has no container. Write it as azblob://%s/my-container", u.Host)
		}
		if s.Secret == "" {
			return fail("Azure needs %s_SECRET: an access key of the storage account, or a SAS token", s.Var)
		}
		a.Kind, a.Where, a.Base = "Azure Blob Storage", "container "+strings.TrimSuffix(prefix, "/")+" in "+u.Host, "azblob://"+u.Host+"/"+prefix
		a.open = func() (Backend, error) { return newAzure(endpoint, u.Host, container, rest, s.Secret, s.Var) }
	case "sftp":
		if err := cmpErr(allow("hostkey"), needs("host", "sftp://user@host/path")); err != nil {
			return address{}, err
		}
		if u.User.Username() == "" {
			return fail("the address has no user. Write it as sftp://user@%s%s", u.Host, u.Path)
		}
		if s.Secret == "" {
			return fail("SFTP needs %[1]s_SECRET with the password, or %[1]s_SECRET_FILE with the path of a private key", s.Var)
		}
		if prefix == "" {
			return fail("the raw files need a folder of their own. Write it as sftp://%s@%s/path", u.User.Username(), u.Host)
		}
		host := u.Host
		if u.Port() == "" {
			host = net.JoinHostPort(u.Hostname(), "22")
		}
		// As in scp and curl, /~/ is the home of the user.
		dir := "/" + strings.TrimSuffix(prefix, "/")
		if home, ok := strings.CutPrefix(dir, "/~/"); ok {
			dir = home
		}
		a.Kind, a.Where, a.Base = "SFTP", dir+" on "+u.Host, "sftp://"+u.User.Username()+"@"+u.Host+"/"+prefix
		a.Unproven = true // SFTP cannot keep a folder open
		a.open = func() (Backend, error) {
			return newSFTP(host, u.User.Username(), s.Secret, q.Get("hostkey"), dir, s.Var)
		}
	case "postgres":
		if s.Address != "postgres:" {
			return fail("the files go into the database of PROSA_DB_URL, so the address is just postgres:")
		}
		a.Kind, a.Where, a.Base = "Postgres", "the database of prosa", "postgres:"
		a.open = func() (Backend, error) { return newTable(pool), nil }
	default:
		return fail("prosa cannot keep files in %q. It knows file, s3, gs, azblob, sftp and postgres. %s", u.Scheme, examples)
	}
	a.Clean = strings.TrimSuffix(a.Base, "/")
	if endpoint != "" {
		a.Clean += "?endpoint=" + endpoint
	}
	return a, nil
}

func cmpErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// s3Name is who runs an S3 endpoint.
func s3Name(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	for suffix, name := range map[string]string{
		"amazonaws.com": "Amazon S3", "r2.cloudflarestorage.com": "Cloudflare R2", "backblazeb2.com": "Backblaze B2",
		"storage.googleapis.com": "Google Cloud Storage", "digitaloceanspaces.com": "DigitalOcean Spaces",
		"wasabisys.com": "Wasabi", "your-objectstorage.com": "Hetzner Object Storage", "scw.cloud": "Scaleway",
	} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return name
		}
	}
	return "S3"
}
