// Package rawversion compares two versions of the raw file of one session.
package rawversion

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

// OnlyGrows reports whether an agent only ever adds to the end of its raw files.
func OnlyGrows(agent string) bool {
	return agent == "claude-code" || agent == "codex"
}

// Continues reports whether r begins with the size bytes that hash to hash.
func Continues(r io.Reader, size int64, hash string) (bool, error) {
	h := sha256.New()
	if _, err := io.CopyN(h, r, size); errors.Is(err, io.EOF) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == hash, nil
}
