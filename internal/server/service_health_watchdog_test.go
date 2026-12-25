package server

import (
	"context"
	"os"
	"path/filepath"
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

	t.Run("cache-only high watermark is not pressure", func(t *testing.T) {
		// memory.current counts page cache the kernel reclaims for free. The
		// API holds ~1.9 GiB of cache with 20 MB of anon; that is not an
		// incident and must not alert.
		snap := valid()
		snap.CgroupHighLimit = 2500 * 1024 * 1024
		snap.CgroupCurrent = 2450 * 1024 * 1024
		snap.CgroupAnon = 20 * 1024 * 1024
		if fire, reason := evaluateServiceHealth(valid(), snap, 0, nil); fire {
			t.Fatalf("cache-only usage must not alert: %q", reason)
		}
		// The same total with anon at the limit is the outage signature.
		snap.CgroupAnon = 2450 * 1024 * 1024
		if fire, _ := evaluateServiceHealth(valid(), snap, 0, nil); !fire {
			t.Fatal("anonymous memory at the limit must alert")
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

	t.Run("cache-only high events are not pressure", func(t *testing.T) {
		prev := valid()
		prev.CgroupHighEvents = 1000
		snap := valid()
		snap.CgroupHighEvents = 1365
		snap.CgroupHighLimit = 1900 * 1024 * 1024
		snap.CgroupCurrent = 1900 * 1024 * 1024
		snap.CgroupAnon = 31 * 1024 * 1024
		snap.CgroupFile = 1400 * 1024 * 1024
		if fire, reason := evaluateServiceHealth(prev, snap, 0, nil); fire {
			t.Fatalf("page-cache reclaim high events must not alert: %q", reason)
		}
		if !isServiceHealthCalmForRecovery(prev, snap, 0, nil) {
			t.Fatal("page-cache reclaim high events must allow recovery")
		}
		// Real PSI pressure with the same low anon must still alert.
		snap.PSIFullAvg10 = 3.0
		if fire, reason := evaluateServiceHealth(prev, snap, 0, nil); !fire || !strings.Contains(reason, "ditahan kernel") {
			t.Fatalf("high events with PSI pressure must alert: fire=%v reason=%q", fire, reason)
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

// Memory pressure from the same cause persists for hours. Past the short
// cooldown the old code posted the identical alert again and again (production:
// six alerts in 75 minutes), which reads as six incidents.
func TestServiceHealthAlertSuppressesUnchangedReasonDuringIncident(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	// The room already holds the alert from past the short cooldown: this is
	// what the persisted state looks like when the incident continues.
	snap := servicePressureSnapshot{Valid: true, PSIFullAvg10: 40}
	_, reason := evaluateServiceHealth(snap, snap, 0, nil)
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "default", Title: serviceHealthRoomTitle, Topic: serviceHealthRoomTopic}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	alertAt := time.Now().UTC().Add(-serviceHealthCooldown - time.Minute)
	alert := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room.ID, AuthorType: "agent", AuthorID: "agent_cuan", AuthorName: "Cuan Watchdog", Content: serviceHealthMessage(reason, snap), CreatedAt: alertAt, UpdatedAt: alertAt}
	if err := repo.CreateMessage(ctx, alert); err != nil {
		t.Fatal(err)
	}

	srv.checkServiceHealthAlert(ctx, snap, 0, nil)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("an unchanged reason must not post a second identical alert, got %d", len(messages))
	}

	// A new signal class changes the reason, so it is worth reporting.
	srv.checkServiceHealthAlert(ctx, snap, 3*time.Second, nil)

	messages, err = repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("a changed condition must post an alert, got %d", len(messages))
	}
	if !strings.Contains(messages[1].Content, "lambat") {
		t.Fatalf("new alert must carry the new signal: %s", messages[1].Content)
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

// The alert describes the API's memory budget. When the watchdog runs in the
// chat worker, reading /proc/self/cgroup reported the worker's own cgroup as
// "Memori layanan aplikasi", which misreports capacity to whoever reads it.
func TestServiceCgroupDirPrefersTheApiServiceUnit(t *testing.T) {
	root := t.TempDir()
	service := filepath.Join(root, "system.slice", "cuan.service")
	if err := os.MkdirAll(service, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := serviceCgroupDirAt(root); got != service {
		t.Fatalf("expected the API service cgroup, got %q", got)
	}

	// Without that unit the sampler must still return a path under the root,
	// never a hardcoded absolute one.
	empty := t.TempDir()
	if got := serviceCgroupDirAt(empty); got != "" && !strings.HasPrefix(got, empty) {
		t.Fatalf("fallback escaped the hierarchy root: %q", got)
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

func TestLargestCgroupProcessUsesRSSFromTheServiceCgroup(t *testing.T) {
	root := t.TempDir()
	cgroupDir := filepath.Join(root, "cgroup")
	procDir := filepath.Join(root, "proc")
	if err := os.MkdirAll(cgroupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgroupDir, "cgroup.procs"), []byte("101\ninvalid\n202\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for pid, status := range map[string]string{
		"101": "Name:\tcuan-worker\nVmRSS:\t65536 kB\n",
		"202": "Name:\tcuan-server\nVmRSS:\t1835008 kB\n",
	} {
		pidDir := filepath.Join(procDir, pid)
		if err := os.MkdirAll(pidDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pidDir, "status"), []byte(status), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	name, rss := largestCgroupProcess(filepath.Join(cgroupDir, "cgroup.procs"), procDir)
	if name != "cuan-server" || rss != 1835008*1024 {
		t.Fatalf("expected largest service process RSS, got name=%q rss=%d", name, rss)
	}
}

func TestServiceHealthMessageIncludesMemoryBreakdownAndLargestProcess(t *testing.T) {
	message := serviceHealthMessage("pressure", servicePressureSnapshot{
		Valid:            true,
		CgroupCurrent:    2 * 1024 * 1024 * 1024,
		CgroupAnon:       1800 * 1024 * 1024,
		CgroupFile:       150 * 1024 * 1024,
		CgroupKernel:     50 * 1024 * 1024,
		CgroupTopProcess: "cuan-server",
		CgroupTopRSS:     1700 * 1024 * 1024,
	})
	for _, expected := range []string{"Rincian cgroup", "anonim", "cache file", "kernel", "Proses terbesar: cuan-server"} {
		if !strings.Contains(message, expected) {
			t.Fatalf("expected alert to include %q, got %q", expected, message)
		}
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

func TestServiceHealthRecoveryDedupAcrossProcesses(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	// Process A fires and resolves the health room.
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true, PSIFullAvg10: 40}, 0, nil)
	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true}, 0, nil)

	// Process B still has stale in-memory firing=true and elapsed healthySince.
	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.firing = true
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true}, 0, nil)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected exactly 1 health room (no standalone recovery room), got %d", len(rooms))
	}
	messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected 2 messages (1 alert + 1 recovery), got %d", len(messages))
	}
}

func TestServiceHealthRecoveryDoesNotCreateRoomWithoutOpenAlert(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.firing = true
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()

	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true}, 0, nil)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 0 {
		t.Fatalf("expected no room created for recovery without open alert, got %d", len(rooms))
	}
}

func TestServiceHealthHysteresisPreventsFlapping(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	limit := uint64(1000 * 1024 * 1024)
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{
		Valid:           true,
		CgroupHighLimit: limit,
		CgroupCurrent:   960 * 1024 * 1024, // 96% >= 95% fire
	}, 0, nil)

	// Drop to 90% (below 95% fire, above 85% clear): must stay in hysteresis band.
	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{
		Valid:           true,
		CgroupHighLimit: limit,
		CgroupCurrent:   900 * 1024 * 1024, // 90%
	}, 0, nil)

	if !serviceHealthAlert.firing {
		t.Fatal("expected alert to remain firing in hysteresis band (90% >= 85% clear)")
	}
	rooms, _ := repo.ListAllRooms(ctx)
	if len(rooms) != 1 || rooms[0].ResolvedAt != nil {
		t.Fatalf("expected room to stay unresolved in hysteresis band")
	}

	// Drop to 80% (< 85% clear) and wait resolve window: now recover.
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{
		Valid:           true,
		CgroupHighLimit: limit,
		CgroupCurrent:   800 * 1024 * 1024, // 80%
	}, 0, nil)
	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{
		Valid:           true,
		CgroupHighLimit: limit,
		CgroupCurrent:   800 * 1024 * 1024,
	}, 0, nil)

	if serviceHealthAlert.firing {
		t.Fatal("expected alert to resolve after dropping below hysteresis clear threshold")
	}
	rooms, _ = repo.ListAllRooms(ctx)
	if len(rooms) != 1 || rooms[0].ResolvedAt == nil {
		t.Fatalf("expected single resolved room after genuine recovery")
	}
}

func TestServiceHealthReusesSingleRoomAcrossIncidents(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	// Incident 1 + recovery.
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true, PSIFullAvg10: 40}, 0, nil)
	serviceHealthAlert.mu.Lock()
	serviceHealthAlert.healthySince = time.Now().UTC().Add(-serviceHealthResolveAfter - time.Minute)
	serviceHealthAlert.mu.Unlock()
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true}, 0, nil)

	// Incident 2.
	srv.checkServiceHealthAlert(ctx, servicePressureSnapshot{Valid: true, PSIFullAvg10: 35}, 0, nil)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected single health room reused across incidents, got %d", len(rooms))
	}
	if rooms[0].ResolvedAt != nil {
		t.Fatal("expected health room to reopen on new alert")
	}
	messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 {
		t.Fatalf("expected 3 messages (alert, recovery, alert), got %d", len(messages))
	}
}

func TestServiceHealthAlertCooldownAcrossProcesses(t *testing.T) {
	resetServiceHealthAlertForTests()
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	// Process A fires an alert.
	snap := servicePressureSnapshot{Valid: true, PSIFullAvg10: 40}
	srv.checkServiceHealthAlert(ctx, snap, 0, nil)

	// Process B starts fresh (empty in-memory state) and sees the same pressure.
	resetServiceHealthAlertForTests()
	srv.checkServiceHealthAlert(ctx, snap, 0, nil)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected 1 room, got %d", len(rooms))
	}
	messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected persisted cooldown to suppress duplicate alert across processes, got %d messages", len(messages))
	}
}

func TestServiceHealthTransientCacheReclaimPSIDebounce(t *testing.T) {
	ctx := context.Background()
	lowAnonSnap := func(psi float64) servicePressureSnapshot {
		return servicePressureSnapshot{
			Valid:           true,
			PSIFullAvg10:    psi,
			CgroupCurrent:   1400 * 1024 * 1024,
			CgroupFile:      1350 * 1024 * 1024,
			CgroupAnon:      28 * 1024 * 1024, // ~1.5% of 1.9 GiB
			CgroupHighLimit: 1900 * 1024 * 1024,
		}
	}

	t.Run("suppresses single transient spike then resets when calm", func(t *testing.T) {
		resetServiceHealthAlertForTests()
		repo := db.NewMemoryProjectStudioRepository()
		srv := &Server{projectStudioRepo: repo}

		srv.checkServiceHealthAlert(ctx, lowAnonSnap(12.5), 10*time.Millisecond, nil)
		rooms, err := repo.ListAllRooms(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rooms) != 0 {
			t.Fatalf("expected transient PSI spike with low anon to be debounced, got %d rooms", len(rooms))
		}

		// Calm sample clears transientSince.
		srv.checkServiceHealthAlert(ctx, lowAnonSnap(0.2), 10*time.Millisecond, nil)
		serviceHealthAlert.mu.Lock()
		cleared := serviceHealthAlert.transientSince.IsZero()
		serviceHealthAlert.mu.Unlock()
		if !cleared {
			t.Fatal("expected calm sample to clear transientSince")
		}
	})

	t.Run("alerts when transient spike persists past debounce window", func(t *testing.T) {
		resetServiceHealthAlertForTests()
		repo := db.NewMemoryProjectStudioRepository()
		srv := &Server{projectStudioRepo: repo}

		srv.checkServiceHealthAlert(ctx, lowAnonSnap(9.0), 10*time.Millisecond, nil)
		serviceHealthAlert.mu.Lock()
		serviceHealthAlert.transientSince = time.Now().UTC().Add(-serviceHealthTransientPSIDebounce - time.Second)
		serviceHealthAlert.mu.Unlock()

		srv.checkServiceHealthAlert(ctx, lowAnonSnap(9.5), 10*time.Millisecond, nil)
		rooms, err := repo.ListAllRooms(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rooms) != 1 {
			t.Fatalf("expected sustained PSI spike to alert, got %d rooms", len(rooms))
		}
		messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(messages) != 1 || !strings.Contains(messages[0].Content, "terhenti total") {
			t.Fatalf("unexpected alert messages: %+v", messages)
		}
	})

	t.Run("alerts immediately on high anon, oom kill, or db issue", func(t *testing.T) {
		cases := []struct {
			name      string
			prev      servicePressureSnapshot
			cur       servicePressureSnapshot
			dbLatency time.Duration
			dbErr     error
		}{
			{
				name: "high anon",
				cur: servicePressureSnapshot{
					Valid:           true,
					PSIFullAvg10:    8.0,
					CgroupAnon:      600 * 1024 * 1024, // > 25% of 1.9 GiB
					CgroupHighLimit: 1900 * 1024 * 1024,
				},
			},
			{
				name: "oom kill",
				prev: servicePressureSnapshot{Valid: true, CgroupOOMKills: 1},
				cur: servicePressureSnapshot{
					Valid:           true,
					PSIFullAvg10:    8.0,
					CgroupAnon:      28 * 1024 * 1024,
					CgroupHighLimit: 1900 * 1024 * 1024,
					CgroupOOMKills:  2,
				},
			},
			{
				name:      "slow db",
				cur:       lowAnonSnap(8.0),
				dbLatency: serviceHealthDBLatencyFire,
			},
			{
				name:  "db error",
				cur:   lowAnonSnap(8.0),
				dbErr: context.DeadlineExceeded,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resetServiceHealthAlertForTests()
				repo := db.NewMemoryProjectStudioRepository()
				srv := &Server{projectStudioRepo: repo}
				serviceHealthAlert.prev = tc.prev

				srv.checkServiceHealthAlert(ctx, tc.cur, tc.dbLatency, tc.dbErr)
				rooms, err := repo.ListAllRooms(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if len(rooms) != 1 {
					t.Fatalf("%s: expected immediate alert, got %d rooms", tc.name, len(rooms))
				}
			})
		}
	})
}
