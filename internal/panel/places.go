package panel

import (
	"hash/fnv"
	"net/url"
	"path"
	"regexp"
	"strings"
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
}

// projectRoots are home folders that hold projects, so each folder inside
// is its own place. Anything else under home is one place per folder.
var projectRoots = map[string]bool{
	"projects": true, "workspace": true, "code": true, "src": true, "dev": true,
	"repos": true, "git": true, "work": true, "developer": true, "sites": true,
}

// bareRemote matches a remote without a scheme: "github.com/owner/repo".
var bareRemote = regexp.MustCompile(`^[\w-]+(\.[\w-]+)+/[^/]+/[^/]+$`)

func placeOf(raw string) place {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "(unscoped)" {
		return place{Region: regionUnscoped, Name: regionUnscoped, Slug: "no-project", Site: "no-project"}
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
		return place{Region: owner, Name: repo, Slug: slug, Site: slug, RepoURL: d.URL, Provider: d.Provider}
	}
	return folderPlace(raw)
}

func folderPlace(raw string) place {
	p := path.Clean(shortenHomePath(raw))
	p = strings.TrimPrefix(p, "/private")
	site := strings.TrimPrefix(p, "/")
	parts := strings.Split(site, "/")
	at := func(n int) string { return strings.Join(parts[:min(n, len(parts))], "/") }

	switch {
	case site == "":
		return place{Region: regionOther, Name: "/", Slug: "root", Site: "root"}
	case p == "~":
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
		return place{Region: regionTemp, Name: parts[len(parts[:min(2, len(parts))])-1], Slug: at(2), Site: site}
	case strings.HasPrefix(p, "/var/folders"):
		return place{Region: regionTemp, Name: "var/folders", Slug: "var/folders", Site: site}
	}
	return place{Region: regionOther, Name: at(2), Slug: at(2), Site: site}
}

// Holds reports whether slug names this place or a folder above its site.
func (p place) Holds(slug string) bool {
	return p.Slug == slug || p.Site == slug || strings.HasPrefix(p.Site, slug+"/")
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
