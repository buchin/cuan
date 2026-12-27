package diagnostics

import (
	"errors"
	"os"
)

// ErrOwnerBoundaryDenied is returned when a bound task session attempts to
// invoke an Owner-only capability.
var ErrOwnerBoundaryDenied = errors.New("bound task sessions cannot act as Owner; use task report for progress/results through CUAN_TASK_EXECUTABLE, then let the Inbox coordinator report to the user")

// Task execution has its own reporting capability. Ambient owner credentials
// and the host database must never turn its output into a new owner command.
// This is a tool safety boundary, not isolation against arbitrary host code.
func boundTaskSession() bool {
	return os.Getenv("CUAN_TASK_CAPABILITY_FILE") != "" || os.Getenv("CUAN_TASK_CAPABILITY_JSON") != ""
}

func taskSessionOwnerWriteError() error {
	if boundTaskSession() {
		return ErrOwnerBoundaryDenied
	}
	return nil
}

// IsOwnerBoundaryError reports whether err (or a wrapped error) represents a
// bound task session hitting the Owner boundary.
func IsOwnerBoundaryError(err error) bool {
	return errors.Is(err, ErrOwnerBoundaryDenied)
}
