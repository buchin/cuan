package task

import (
	"encoding/json"
	"strings"
)

// ActivityPlatformBoundaryDenied records a structured security/capability
// boundary denial emitted by a bound task session's tool dispatcher.
const ActivityPlatformBoundaryDenied = "platform_boundary_denied"

// BoundaryCodeOwnerDenied identifies an attempt by a bound task session to
// invoke an Owner-only capability.
const BoundaryCodeOwnerDenied = "owner_boundary_denied"

// PlatformBoundaryEvent is the structured payload stored in a
// ActivityPlatformBoundaryDenied task activity message.
type PlatformBoundaryEvent struct {
	Code string `json:"code"`
	Tool string `json:"tool,omitempty"`
}

func (e PlatformBoundaryEvent) Valid() bool {
	if len(e.Tool) > 128 || strings.ContainsAny(e.Tool, "\r\n\x00") {
		return false
	}
	return e.Code == BoundaryCodeOwnerDenied
}

// ParsePlatformBoundaryEvent parses a structured boundary denial activity
// payload, returning false if the activity is malformed or unknown.
func ParsePlatformBoundaryEvent(raw string) (PlatformBoundaryEvent, bool) {
	var ev PlatformBoundaryEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil || !ev.Valid() {
		return PlatformBoundaryEvent{}, false
	}
	return ev, true
}
