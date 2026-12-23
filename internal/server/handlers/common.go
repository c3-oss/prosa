package handlers

import (
	"errors"
	"fmt"
	"strings"
)

// missingFields returns an error listing required fields the caller omitted.
func missingFields(fields ...string) error {
	return errors.New("missing required fields: " + strings.Join(fields, ", "))
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// containsPattern is the LIKE pattern for text that contains s as written.
func containsPattern(s string) string { return "%" + likeEscaper.Replace(s) + "%" }

// chosenDevices are the devices a request asks for. The list goes before the
// single value.
func chosenDevices(msg interface {
	GetDeviceNames() []string
	GetDeviceName() string
},
) []string {
	if names := msg.GetDeviceNames(); len(names) > 0 {
		return names
	}
	if name := msg.GetDeviceName(); name != "" {
		return []string{name}
	}
	return nil
}

// deviceCond matches the sessions of devices given by ID or by name. A value
// that is an ID means that device only, also when another one is named so.
func deviceCond(arg int) string {
	return fmt.Sprintf(`s.device_id IN (
		SELECT id FROM devices WHERE id = ANY($%[1]d)
		UNION
		SELECT id FROM devices WHERE friendly_name = ANY($%[1]d) AND friendly_name NOT IN (SELECT id FROM devices)
	)`, arg)
}
