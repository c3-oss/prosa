package panel

import (
	"hash/fnv"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
)

const (
	regionUnscoped = "No project"
	regionTemp     = "/tmp"
	regionHome     = "~"
	regionOther    = "Other folders"
)

// place is where a session happened: a repository, or a folder that holds
// the sessions run at or below it.
type place struct {
	Region   string // repo owner or root folder: "mz-codes", "~/Projects"
	Name     string // "mz-operator-1", "movaincentivo"
	Slug     string // URL path below /projects/
	Site     string // exact repo or folder, in slug form
	RepoURL  string
	Provider string
	Repo     bool
}

// projectRoots are home folders that hold projects, so each folder inside
// is its own place. Anything else under home is one place per folder.
var projectRoots = map[string]bool{
	"projects": true, "workspace": true, "code": true, "src": true, "dev": true,
	"repos": true, "git": true, "work": true, "developer": true, "sites": true,
}

// bareRemote matches a remote without a scheme: "github.com/owner/repo".
var bareRemote = regexp.MustCompile(`^[\w-]+(\.[\w-]+)+(/[^/]+){2,}$`)

func placeOf(raw string) place {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "(unscoped)" {
		return place{Region: regionUnscoped, Name: regionUnscoped, Slug: unscopedSlug, Site: unscopedSlug}
	}
	if bareRemote.MatchString(raw) {
		raw = "https://" + raw
	}
	if host, owner, repo, ok := parseGitRemote(raw); ok {
		slug := owner + "/" + repo
		if host != "github.com" {
			slug = host + "/" + slug
		}
		d := projectDisplayFromLabel(raw)
		return place{Region: owner, Name: repo, Slug: slug, Site: slug, RepoURL: d.URL, Provider: d.Provider, Repo: true}
	}
	return folderPlace(raw)
}

// rootMark starts the slug of a folder outside home: "-/tmp/x". No repository
// owner can begin with a hyphen.
const rootMark = "-"

// The slugs of what has no name of its own.
const (
	unscopedSlug = "no-project"
	rootSlug     = "root"
)

func folderPlace(raw string) place {
	p := path.Clean(shortenHomePath(raw))
	p = strings.TrimPrefix(p, "/private")
	site := strings.TrimPrefix(p, "/")
	parts := strings.Split(site, "/")
	at := func(n int) string { return strings.Join(parts[:min(n, len(parts))], "/") }
	outside := func(region, name, slug string) place {
		return place{Region: region, Name: name, Slug: rootMark + "/" + slug, Site: rootMark + "/" + site}
	}

	switch {
	case site == "":
		return place{Region: regionOther, Name: "/", Slug: rootSlug, Site: rootSlug}
	case site == "~":
		return place{Region: regionHome, Name: "~", Slug: "~", Site: site}
	case parts[0] == "~" && projectRoots[strings.ToLower(parts[1])]:
		name := parts[1]
		if len(parts) > 2 {
			name = parts[2]
		}
		return place{Region: at(2), Name: name, Slug: at(3), Site: site}
	case parts[0] == "~":
		return place{Region: regionHome, Name: parts[1], Slug: at(2), Site: site}
	case parts[0] == "tmp":
		return outside(regionTemp, parts[min(2, len(parts))-1], at(2))
	case strings.HasPrefix(p, "/var/folders"):
		return outside(regionTemp, "var/folders", "var/folders")
	}
	return outside(regionOther, at(2), at(2))
}

// Holds reports whether slug names this place or, for a folder, one above it.
func (p place) Holds(slug string) bool {
	return p.Slug == slug || !p.Repo && strings.HasPrefix(p.Site+"/", slug+"/")
}

// slugLabel writes a slug the way its folder or repository is known.
func slugLabel(slug string) string {
	if slug == rootMark {
		return "/"
	}
	return strings.TrimPrefix(slug, rootMark)
}

// slugName is slugLabel in the words of the reader.
func slugName(l *i18n.Locale, slug string) string {
	switch slug {
	case unscopedSlug:
		return regionName(l, regionUnscoped)
	case rootSlug:
		return "/"
	}
	return slugLabel(slug)
}

// label is the name to show. Name and Region stay as they are in addresses and
// saved colors.
func (p place) label(l *i18n.Locale) string {
	if p.Region == regionUnscoped {
		return regionName(l, p.Region)
	}
	return p.Name
}

func regionName(l *i18n.Locale, region string) string {
	switch region {
	case regionUnscoped:
		return l.T("No project")
	case regionOther:
		return l.T("Other folders")
	}
	return region
}

func (p place) URL() string { return placeURL(p.Slug) }

func placeURL(slug string) string {
	return (&url.URL{Path: "/projects/" + slug}).EscapedPath()
}

// tone is the place's tint within its region's family when families has not
// ranked it. It depends on the slug alone, so it is the same everywhere.
func (p place) tone() int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(p.Slug))
	return int(h.Sum32()%toneCount) + 1
}
