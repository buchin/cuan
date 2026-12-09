package extensions

import (
	"context"
	"testing"

	"github.com/buchin/cuan/examples/extensions/hello"
	"github.com/buchin/cuan/extensions/notify"
	sdk "github.com/buchin/cuan/pkg/extensions"
)

func registeredIDs(t *testing.T, packages []sdk.Plugin) map[string]bool {
	t.Helper()
	registry := sdk.New()
	for _, plugin := range packages {
		if err := registry.Register(plugin); err != nil {
			t.Fatalf("register %s: %v", plugin.Manifest.ID, err)
		}
	}
	ids := map[string]bool{}
	for _, status := range registry.List() {
		ids[status.Manifest.ID] = true
	}
	return ids
}

// TestPackagesIsTheOnlyRegistrationPoint proves that the build-time list drives
// Registry.List: the default build registers cuan.notify, and adding one package
// to the slice exposes it without any server change, while removing it is clean.
func TestPackagesIsTheOnlyRegistrationPoint(t *testing.T) {
	host := Host{EventsEnabled: func(context.Context, string) bool { return false }}
	base := Packages(host)
	ids := registeredIDs(t, base)
	if !ids[notify.ExtensionID] {
		t.Fatalf("default build did not register %s: %+v", notify.ExtensionID, ids)
	}
	if ids[hello.ExtensionID] {
		t.Fatal("example extension must not ship in the default build")
	}

	extended := append(append([]sdk.Plugin{}, base...), hello.New(nil))
	ids = registeredIDs(t, extended)
	if !ids[hello.ExtensionID] || !ids[notify.ExtensionID] {
		t.Fatalf("registration list did not drive Registry.List: %+v", ids)
	}

	ids = registeredIDs(t, base)
	if ids[hello.ExtensionID] {
		t.Fatal("removing the package did not clean up registration")
	}
}
