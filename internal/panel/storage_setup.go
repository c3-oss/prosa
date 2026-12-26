package panel

import (
	"html/template"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// storageKind is a kind of storage that can be set up. What stands between ‹ and › is for
// the person to fill in.
type storageKind struct {
	ID, Icon, Name, For string
	Variable            string // PROSA_STORAGE_<this>
	Lines               [][2]string
	Volume              string
}

var storageKinds = []storageKind{
	{
		ID: "s3", Icon: "cloud", Name: i18n.Msg("S3 bucket"), For: i18n.Msg("Amazon, Cloudflare, Backblaze, MinIO and others. Your files survive if this server breaks."), Variable: "CLOUD",
		Lines: [][2]string{{"", ""}, {"_KEY", "‹access-key-id›"}, {"_SECRET", "‹secret-access-key›"}},
	},
	{
		ID: "folder", Icon: "folder", Name: i18n.Msg("Another folder"), For: i18n.Msg("A bigger disk or a network drive. Costs nothing more, and needs a backup."), Variable: "DISK",
		Lines: [][2]string{{"", "file://‹/mnt/disk/prosa›"}}, Volume: "‹/mnt/disk/prosa›:‹/mnt/disk/prosa›",
	},
	{
		ID: "postgres", Icon: "disk", Name: i18n.Msg("prosa's database"), For: i18n.Msg("Postgres, with everything else. One backup for all of it, and good up to a few GB."), Variable: "DATABASE",
		Lines: [][2]string{{"", "postgres:"}},
	},
	{
		ID: "google", Icon: "cloud", Name: "Google Cloud Storage", For: i18n.Msg("If you already use Google Cloud."), Variable: "GOOGLE",
		Lines: [][2]string{{"", "gs://‹my-bucket›"}, {"_SECRET_FILE", "/run/google-key.json"}}, Volume: "‹./google-key.json›:/run/google-key.json:ro",
	},
	{
		ID: "azure", Icon: "cloud", Name: "Azure Blob Storage", For: i18n.Msg("If you already use Azure."), Variable: "AZURE",
		Lines: [][2]string{{"", "azblob://‹my-account›/‹my-container›"}, {"_SECRET", "‹access-key›"}},
	},
}

// bucketHosts are the ones who run S3 buckets, with the address of theirs.
var bucketHosts = []struct{ ID, Name, Address string }{
	{"amazon", "Amazon S3", "s3://‹my-bucket›?region=‹us-east-1›"},
	{"cloudflare", "Cloudflare R2", "s3://‹my-bucket›?endpoint=https://‹account-id›.r2.cloudflarestorage.com"},
	{"backblaze", "Backblaze B2", "s3://‹my-bucket›?endpoint=https://s3.‹us-west-004›.backblazeb2.com"},
	{"other", i18n.Msg("Other // who runs a bucket"), "s3://‹my-bucket›?endpoint=‹https://s3.example.com›"},
}

// storageSetup says how to add a storage of one kind to the server.
type storageSetup struct {
	Kind            storageKind
	Hosts           []choice
	Lines, Volume   template.HTML
	Plain           template.HTML // without Docker
	Known           string        // the names that the server has now
	Secret          bool          // it needs a key
	Up              bool          // the server answers
	ComposeUp, Logs string
}

func newStorageSetup(l *i18n.Locale, id, host string, places []*prosav1.StoragePlace) (storageSetup, bool) {
	at := slices.IndexFunc(storageKinds, func(k storageKind) bool { return k.ID == id })
	if at < 0 {
		return storageSetup{}, false
	}
	kind := storageKinds[at]
	out := storageSetup{Up: true, Kind: kind, Volume: fillIn("- " + kind.Volume), Known: strings.Join(placeNames(places), " "), ComposeUp: "docker compose up -d", Logs: "docker compose logs server"}
	if kind.Volume == "" {
		out.Volume = ""
	}
	address := kind.Lines[0][1]
	if kind.ID == "s3" {
		chosen := bucketHosts[0]
		for _, one := range bucketHosts {
			if one.ID == host {
				chosen = one
			}
		}
		address = chosen.Address
		for _, one := range bucketHosts {
			out.Hosts = append(out.Hosts, choice{Label: l.T(one.Name), URL: withQuery(storagePath+"/change", url.Values{"kind": {id}, "of": {one.ID}}), Current: one.ID == chosen.ID})
		}
	}
	name := "PROSA_STORAGE_" + freeName(kind.Variable, places)
	var compose, plain []string
	for i, line := range kind.Lines {
		out.Secret = out.Secret || line[0] != ""
		value := line[1]
		if i == 0 {
			value = address
		}
		plain = append(plain, name+line[0]+"="+value)
		if strings.HasSuffix(value, ":") { // YAML would take it for a name
			value = strconv.Quote(value)
		}
		compose = append(compose, name+line[0]+": "+value)
	}
	out.Lines, out.Plain = fillIn(strings.Join(compose, "\n")), fillIn(strings.Join(plain, "\n"))
	return out, true
}

func placeNames(places []*prosav1.StoragePlace) (names []string) {
	for _, p := range places {
		if p.Name != "" {
			names = append(names, p.Name)
		}
	}
	return names
}

func freeName(want string, places []*prosav1.StoragePlace) string {
	names, name := placeNames(places), want
	for n := 2; slices.ContainsFunc(names, func(taken string) bool { return strings.EqualFold(taken, name) }); n++ {
		name = want + strconv.Itoa(n)
	}
	return name
}

// fillIn marks what a person has to change.
func fillIn(text string) template.HTML {
	return template.HTML(strings.NewReplacer("‹", "<mark>", "›", "</mark>").Replace(template.HTMLEscapeString(text)))
}

// jobWorkers is how many files the server moves at once.
const jobWorkers = 4

// moveTime says roughly how long a move takes, from how long the test took. It counts
// twice that, because a promise that breaks is worse than none.
func moveTime(l *i18n.Locale, plan *prosav1.PlanStorageMoveResponse, steps []*prosav1.StorageTestStep) string {
	var answer, megabyte time.Duration
	for _, s := range steps {
		switch s.Name {
		case "Find it":
			answer = s.Took.AsDuration()
		case "Write 1 MB", "Read it back":
			megabyte += s.Took.AsDuration()
		}
	}
	if answer == 0 || megabyte == 0 || plan.Files == 0 {
		return ""
	}
	for _, from := range plan.From {
		answer = max(answer, from.Latency.AsDuration())
	}
	files := time.Duration(plan.Files) * 3 * answer
	bytes := time.Duration(float64(plan.NeedBytes) / (1 << 20) * float64(megabyte))
	switch takes := 2 * (files + bytes) / jobWorkers; {
	case takes < 5*time.Minute:
		return l.T("A few minutes")
	case takes < time.Hour:
		return l.T("Less than an hour")
	case takes < 12*time.Hour:
		return l.T("Some hours")
	}
	return l.T("A day or longer")
}
