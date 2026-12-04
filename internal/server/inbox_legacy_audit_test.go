package server

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestInboxLegacyAuditRunsAtMostOncePerInterval(t *testing.T) {
	s := &Server{}
	now := int64(1_000_000)
	if !s.inboxLegacyAuditDue(now) {
		t.Fatal("first delivery pass should run the legacy audit repairs")
	}
	if s.inboxLegacyAuditDue(now + 5) {
		t.Fatal("a later pass within the interval must not repeat the audit repairs")
	}
	if s.inboxLegacyAuditDue(now + inboxLegacyAuditInterval - 1) {
		t.Fatal("audit repairs ran again just before the interval elapsed")
	}
	if !s.inboxLegacyAuditDue(now + inboxLegacyAuditInterval) {
		t.Fatal("audit repairs must run once the interval has elapsed")
	}
}

func TestInboxReconcileRunsAtMostOncePerInterval(t *testing.T) {
	s := &Server{}
	now := int64(2_000_000)
	if !s.inboxReconcileDue(now) {
		t.Fatal("first dispatch tick should run the safety-net reconciliation")
	}
	if s.inboxReconcileDue(now + 5) {
		t.Fatal("a later tick within the interval must not re-run the full reconciliation")
	}
	if !s.inboxReconcileDue(now + inboxReconcileInterval) {
		t.Fatal("reconciliation must run once the interval has elapsed")
	}
}

// The proactive watchdog and the lifecycle dispatcher both run a 30s cadence at
// different phase offsets. Sharing inboxReconcileDue means whoever claims the
// interval first does the one full delivery scan; a second trigger in the same
// window is a no-op instead of a redundant 7-11s scan.
func TestWatchdogAndDispatcherShareTheReconcileThrottle(t *testing.T) {
	s := &Server{}
	now := int64(3_000_000)
	if !s.inboxReconcileDue(now) {
		t.Fatal("first trigger should own the interval")
	}
	// A different trigger firing shortly after (the other 30s ticker) must be
	// suppressed by the interval the first one claimed.
	if s.inboxReconcileDue(now + 8) {
		t.Fatal("the second trigger in the same window must not run another full scan")
	}
	if !s.inboxReconcileDue(now + inboxReconcileInterval) {
		t.Fatal("a trigger after the interval elapses must run the scan again")
	}
}

func TestInboxDeliveryLeaseIsSingleFlightWithoutDatabase(t *testing.T) {
	s := &Server{}
	release, ok := s.acquireInboxDeliveryLease(context.Background())
	if !ok {
		t.Fatal("first delivery lease should be granted")
	}
	if _, second := s.acquireInboxDeliveryLease(context.Background()); second {
		t.Fatal("a concurrent delivery scan must not acquire the lease")
	}
	release()
	if _, again := s.acquireInboxDeliveryLease(context.Background()); !again {
		t.Fatal("the lease must be reusable after release")
	}
}

func TestNotificationPollSkipsDurableWriteWhenNothingChanged(t *testing.T) {
	s, ownerToken, call, _ := inboxFixture(t)
	owner, err := s.authSvc.ValidateToken(context.Background(), ownerToken)
	if err != nil {
		t.Fatal(err)
	}
	prefs := defaultOwnerPreferences()
	roomID := db.GenerateUUID()
	itemID := "customer:" + roomID + ":msg-1"
	prefs.Items = []ownerNotification{{ID: itemID, Kind: "customer", Title: "Pesan Baru", Href: "/inbox/" + roomID, At: time.Now().UTC()}}
	if err := writeOwnerPreferences(owner.ID, prefs); err != nil {
		t.Fatal(err)
	}
	path, err := ownerPreferencesPath(owner.ID)
	if err != nil {
		t.Fatal(err)
	}

	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if w := call("GET", "/api/v1/notifications", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatal("an unchanged notification poll rewrote the preferences file")
	}

	body, _ := json.Marshal(map[string]any{"ids": []string{itemID}})
	if w := call("PATCH", "/api/v1/notifications", string(body)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	after, err := readOwnerPreferences(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Items) != 1 || !after.Items[0].Read {
		t.Fatal("marking a notification read did not persist")
	}
}
