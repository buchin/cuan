package server

import (
	"context"
	"os"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// A test fixture must never share the process config root: provider configs and
// brains are files under HOME, so a shared root let one test's brain answer
// another test's question and wrote fixture accounts into the developer's real
// ~/.local/share/cuan. Fixtures used to filter accounts by hand for that reason.
func TestChatServerFixtureUsesItsOwnConfigRoot(t *testing.T) {
	s, token := setupTestChatServer(t)
	owner, err := s.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}

	home := agent.ConfigHome()
	if testProcessHome != "" && home == testProcessHome {
		t.Fatalf("fixture is sharing the process config root %s", home)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("fixture config root does not exist: %v", err)
	}

	// The owner's listed brains must be exactly what this test created, so a
	// later test's brain can never take part in this one's routing.
	if _, err := agent.CreateProviderAccount(owner.ID, "fixture-isolated"); err != nil {
		t.Fatal(err)
	}
	accounts, err := agent.ListProviderAccounts(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].Label != "fixture-isolated" {
		t.Fatalf("fixture sees brains it did not create: %+v", accounts)
	}

	// Building a second server over the same durable state (an API reload) must
	// keep the same root; only a new test gets a new one.
	if _, _ = setupTestChatServer(t); agent.ConfigHome() != home {
		t.Fatalf("repeated fixture setup moved the config root from %s", home)
	}
}
