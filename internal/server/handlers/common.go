package handlers

import (
	"errors"
	"strings"
)

// missingFields returns an error listing required fields the caller omitted.
func missingFields(fields ...string) error {
	return errors.New("missing required fields: " + strings.Join(fields, ", "))
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// containsPattern is the LIKE pattern for text that contains s as written.
func containsPattern(s string) string { return "%" + likeEscaper.Replace(s) + "%" }
