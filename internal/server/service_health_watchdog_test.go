package server

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func resetServiceHealthAlertForTests() {
	serviceHealthAlert = serviceHealthState{}
}

func TestEvaluateServiceHealth(t *testing.T) {
	valid := func() servicePressureSnapshot { return servicePressureSnapshot{Valid: true} }

	t.Run("calm host", func(t *testing.T) {
		fire, reason := evaluateServiceHealth(valid(), valid(), 0, nil)
		if fire || reason != "" {
			t.Fatalf("calm host must not alert: fire=%v reason=%q", fire, reason)
		}
	})

	t.Run("full memory stall", func(t *testing.T) {
		snap := valid()
		snap.PSIFullAvg10 = 12.5
		fire, reason := evaluateServiceHealth(valid(), snap, 0, nil)
		if !fire || !strings.Contains(reason, "terhenti total") {
			t.Fatalf("full PSI stall must alert: fire=%v reason=%q", fire, reason)
		}
	})

	t.Run("partial memory stall", func(t *testing.T) {
		snap := valid()
		snap.PSISomeAvg10 = 42
		fire, reason := evaluateServiceHealth(valid(), snap, 0, nil)
		if !fire || !strings.Contains(reason, "tertahan") {
			t.Fatalf("partial PSI stall must alert: fire=%v reason=%q", fire, reason)
		}
	})

	t.Run("service cgroup near its high limit", func(t *testing.T) {
		snap := valid()
		snap.CgroupHighLimit = 2500 * 1024 * 1024
		snap.CgroupCurrent = 2450 * 1024 * 1024
		fire, reason := evaluateServiceHealth(valid(), snap, 0, nil)
		if !fire || !strings.Contains(reason, "mendekati batas") {
			t.Fatalf("near-limit memory must alert: fire=%v reason=%q", fire, reason)
		}
	})

	t.Run("kernel throttled the service", func(t *testing.T) {
		prev := valid()
		prev.CgroupHighEvents = 1000
		snap := valid()
		snap.CgroupHighEvents = 1400
		fire, reason := evaluateServiceHealth(prev, snap, 0, nil)
		if !fire || !strings.Contains(reason, "ditahan kernel") {
			t.Fatalf("throttle event delta must alert: fire=%v reason=%q", fire, reason)
		}
	})

	t.Run("oom kill", func(t *testing.T) {
		prev := valid()
		prev.CgroupOOMKills = 2
		snap := valid()
		snap.CgroupOOMKills = 3
		fire, reason := evaluateServiceHealth(prev, snap, 0, nil)
		if !fire || !strings.Contains(reason, "kehabisan memori") {
			t.Fatalf("oom kill must alert: fire=%v reason=%q", fire, reason)
		}
	})

	t.Run("slow database", func(t *testing.T) {
		fire, reason := evaluateServiceHealth(servicePressureSnapshot{}, servicePressureSnapshot{}, 3*time.Second, nil)
		if !fire || !strings.Contains(reason, "lambat") {
			t.Fatalf("slow database must alert: fire=%v reason=%q", fire, reason)
		}
	})

	t.Run("dead database", func(t *testing.T) {
		fire, reason := evaluateServiceHealth(servicePressureSnapshot{}, servicePressureSnapshot{}, 0, context.DeadlineExceeded)
		if !fire || !strings.Contains(reason, "tidak merespons") {
			t.Fatalf("database error must alert: fire=%v reason=%q", fire, reason)
		}
	})
}

func TestServiceHealthAlertPostsToDedicatedRoom(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	snap := servicePressureSnapshot{
		Valid:            true,
		PSIFullAvg10:     30,
		CgroupCurrent:    2 * 1024 * 1024 * 1024,
		CgroupHighLimit:  2500 * 1024 * 1024,
		AgentsCurrent:    1800 * 1024 * 1024,
		AgentsMaxLimit:   3000 * 1024 * 1024,
		CgroupHighEvents: 500,
	}
	srv.checkServiceHealthAlert(ctx, snap, 0, nil)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected one health room, got %d", len(rooms))
	}
	if rooms[0].Topic != serviceHealthRoomTopic {
		t.Fatalf("unexpected room topic: %q", rooms[0].Topic)
	}
	messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected one alert message, got %d", len(messages))
	}
	if messages[0].AuthorName != "Cuan Watchdog" {
		t.Fatalf("unexpected author: %q", messages[0].AuthorName)
	}
	if !strings.Contains(messages[0].Content, "tekanan memori") {
		t.Fatalf("alert must explain memory pressure: %s", messages[0].Content)
	}

	// A second sample inside the cooldown must not spam the room.
	srv.checkServiceHealthAlert(ctx, snap, 0, nil)
	messages, err = repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("cooldown must suppress duplicates, got %d messages", len(messages))
	}
}

func TestServiceHealthAlertResolvesAfterCalmPeriod(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	firing := servicePressureSnapshot{Valid: true, PSIFullAvg10: 40}
	srv.checkServiceHealthAlert(ctx, firing, 0, nil)

	// Pretend the host has been calm for longer than the resolve window.
	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()

	calm := servicePressureSnapshot{Valid: true}
	srv.checkServiceHealthAlert(ctx, calm, 0, nil)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected recovery message, got %d messages", len(messages))
	}
	if !strings.Contains(messages[1].Content, "kembali normal") {
		t.Fatalf("unexpected recovery message: %s", messages[1].Content)
	}
	if serviceHealthAlert.firing {
		t.Fatal("alert must stop firing after recovery")
	}
}

func TestReadMemoryPressureParsesPSI(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/memory"
	content := "some avg10=1.25 avg60=0.10 avg300=0.01 total=1234\nfull avg10=0.50 avg60=0.05 avg300=0.00 total=99\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	some, full, ok := readMemoryPressure(path)
	if !ok || some != 1.25 || full != 0.5 {
		t.Fatalf("unexpected PSI parse: some=%v full=%v ok=%v", some, full, ok)
	}
}

func TestReadCgroupEventsParsesCounters(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/memory.events"
	content := "low 0\nhigh 131569821\nmax 12\noom 0\noom_kill 3\noom_group_kill 0\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	events := readCgroupEvents(path)
	if events["high"] != 131569821 || events["oom_kill"] != 3 {
		t.Fatalf("unexpected events: %v", events)
	}
}

// The health alert room is itself an Inbox conversation. It must close when
// the host recovers, otherwise a single memory spike leaves a chat that can
// never be done.
func TestServiceHealthAlertRoomResolvesOnRecovery(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	firing := servicePressureSnapshot{Valid: true, PSIFullAvg10: 40}
	srv.checkServiceHealthAlert(ctx, firing, 0, nil)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil || len(rooms) != 1 {
		t.Fatalf("expected one health room, got %d err=%v", len(rooms), err)
	}
	roomID := rooms[0].ID

	// Host calm for longer than the resolve window: recovery message + close.
	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true}, 0, nil)

	room, err := repo.GetRoomByID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if room.ResolvedAt == nil {
		t.Fatal("expected the health alert conversation to resolve after recovery")
	}
	messages, err := repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected alert + recovery messages, got %d", len(messages))
	}
}

// A room left open by an alert before a restart must still be closed: the
// decision reads persisted messages, not in-memory state.
func TestServiceHealthRoomClosesFromPersistedStateAfterRestart(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "default", Title: serviceHealthRoomTitle, Topic: serviceHealthRoomTopic}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	alertAt := time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	alert := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room.ID, AuthorType: "agent", AuthorID: "agent_cuan", AuthorName: "Cuan Watchdog", Content: "Halo, Cuan mendeteksi tekanan memori di server.", CreatedAt: alertAt, UpdatedAt: alertAt}
	if err := repo.CreateMessage(ctx, alert); err != nil {
		t.Fatal(err)
	}

	// Fresh process: no alert state in memory, host calm.
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true}, 0, nil)

	got, err := repo.GetRoomByID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ResolvedAt == nil {
		t.Fatal("expected the stale health room to resolve from persisted state")
	}
	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || !strings.Contains(messages[1].Content, "kembali normal") {
		t.Fatalf("expected a recovery message before resolving, got %d messages", len(messages))
	}
}
