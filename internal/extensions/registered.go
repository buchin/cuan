// Package extensions is the single build-time registration point for trusted
// Cuan extensions. Adding or removing an extension touches only this file: the
// server consumes Packages and never names individual extensions.
package extensions

import (
	"github.com/buchin/cuan/extensions/notify"
	sdk "github.com/buchin/cuan/pkg/extensions"
)

// Host carries the host-owned dependencies that extension constructors need.
// Constructors stay explicit; the host injects only narrow interfaces the
// extension declares.
type Host struct {
	Deliver       notify.Deliverer
	EventsEnabled notify.EventEnabled
}

// Packages lists every extension compiled into this build. Order is not
// significant; the registry sorts by manifest ID.
func Packages(host Host) []sdk.Plugin {
	return []sdk.Plugin{
		notify.New(host.Deliver, host.EventsEnabled),
	}
}
