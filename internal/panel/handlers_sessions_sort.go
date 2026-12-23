package panel

import "net/url"

// sortDefaultDir is the first-click direction for each sortable column.
var sortDefaultDir = map[string]string{
	"started_at":   "desc",
	"total_tokens": "desc",
	"cost":         "desc",
	"agent":        "asc",
	"project":      "asc",
	"device":       "asc",
	"length":       "desc",
}

// sortRelevance keeps the order of a search.
const sortRelevance = "relevance"

// resolveSessionsSort maps URL sort/dir to the active column and direction.
// Without one, a search shows its best matches first and other lists the
// newest sessions.
func resolveSessionsSort(sortBy, dir string, searching bool) (activeSort, activeDir string) {
	if _, known := sortDefaultDir[sortBy]; !known {
		if searching {
			return sortRelevance, "desc"
		}
		return "started_at", "desc"
	}
	if dir != "asc" && dir != "desc" {
		dir = defaultSortDir(sortBy)
	}
	return sortBy, dir
}

func defaultSortDir(col string) string {
	if d, ok := sortDefaultDir[col]; ok {
		return d
	}
	return "desc"
}

func oppositeSortDir(dir string) string {
	if dir == "asc" {
		return "desc"
	}
	return "asc"
}

// nextSortURL returns the query suffix for the next click on column col.
// Cycle: inactive -> sort with default dir; active+default -> reverse;
// active+reversed -> clear. The page's first sort needs no params.
func nextSortURL(base url.Values, col, activeSort, activeDir, first string) string {
	q := stripQuery(base, "page", "sort", "dir", "session")
	def := defaultSortDir(col)
	if activeSort != col {
		if col == first {
			return q.Encode()
		}
		return encodeSortQuery(q, col, "")
	}
	if activeDir == def {
		return encodeSortQuery(q, col, oppositeSortDir(def))
	}
	return q.Encode()
}

func encodeSortQuery(q url.Values, sort, dir string) string {
	out := cloneValues(q)
	out.Del("sort")
	out.Del("dir")
	if sort != "" {
		out.Set("sort", sort)
		if dir != "" {
			out.Set("dir", dir)
		}
	}
	return out.Encode()
}
