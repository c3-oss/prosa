// Package diskchoice identifies the files the owner saw in a disk scan.
package diskchoice

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
)

// Selection identifies the chosen parts and the item numbers that free space
// with those parts, independently of the order in which they were listed.
func Selection(parts []string, numbers []int32) string {
	parts = slices.Clone(parts)
	numbers = slices.Clone(numbers)
	slices.Sort(parts)
	slices.Sort(numbers)
	body, _ := json.Marshal([2]any{parts, numbers})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}
