package session

import (
	"regexp"
	"strings"
)

var pullRequest = regexp.MustCompile(`^[a-z0-9-]+/[a-z0-9._-]+#[1-9][0-9]*$`)

// PullRequestKey keeps equal numbers from different repositories distinct.
func PullRequestKey(ref string) string {
	key := strings.ToLower(strings.TrimSpace(ref))
	if len(key) > 255 || !pullRequest.MatchString(key) {
		return ""
	}
	return key
}

// IsBranch rejects empty, detached and malformed branch labels in a log.
func IsBranch(branch string) bool {
	return branch != "" && branch != "HEAD" && len(branch) <= 1024 && !strings.ContainsAny(branch, " \r\n\t\x00")
}
