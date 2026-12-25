package server

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/terminal"
)

// The service health watchdog turns the failure mode that made the API
// unresponsive into an explicit, user-visible alert.
//
// During the incident the API handler completed in microseconds, yet readiness
// probes timed out because every process in the service cgroup stalled on page
// faults. Host memory pressure (PSI) and the cgroup's own throttle counters are
// the signals that actually move first, so they are what this watchdog samples.

const (
	serviceHealthRoomTopic = "agent-topic:system:health"
	serviceHealthRoomTitle = "Kesehatan Server"

	serviceHealthRecoveryMessage = "Server kembali normal. Tekanan memori dan respons database sudah berada di batas aman."
	serviceHealthClusterLockKey  = "cuan:service-health-alert"

	serviceHealthCooldown = 15 * time.Minute
	// An ongoing incident keeps the same root cause for hours. Re-posting the
	// identical alert every cooldown turns one problem into a stream of
	// indistinguishable conversations (production: six "tekanan memori" alerts
	// in 75 minutes), so an unchanged condition is only restated as a reminder.
	serviceHealthReminderInterval = 6 * time.Hour
	serviceHealthResolveAfter     = 10 * time.Minute
	serviceHealthPSIFullFire      = 5.0  // percent of wall time fully stalled
	serviceHealthPSIFullClear     = 2.0  // hysteresis clear threshold
	serviceHealthPSISomeFire      = 25.0 // percent of wall time partly stalled
	serviceHealthPSISomeClear     = 15.0 // hysteresis clear threshold
	serviceHealthCgroupHighPct    = 95.0 // percent of MemoryHigh consumed
	serviceHealthCgroupClearPct   = 85.0 // hysteresis clear threshold
	serviceHealthHighEventFire    = 100  // cgroup throttle events between samples
	serviceHealthDBLatencyFire    = 2 * time.Second
	serviceHealthDBLatencyClear   = 1 * time.Second
)

// servicePressureSnapshot is one sample of the signals that predicted the
// outage. A zero Valid means the host does not expose them (non-Linux), so only
// the database probe is evaluated.
type servicePressureSnapshot struct {
	Valid bool

	PSISomeAvg10 float64
	PSIFullAvg10 float64

	CgroupCurrent uint64
	// CgroupAnon is the cgroup's unreclaimable anonymous memory. The budget
	// check uses it when present: memory.current counts page cache, which the
	// kernel simply reclaims, so a service sitting at its high watermark with
	// 20 MB of anon is healthy while the same reading with anon at the limit is
	// the outage signature. Reporting memory.current alone produced a false
	// "memori layanan 1.9 GiB mendekati batas 1.9 GiB" on an idle API.
	CgroupAnon       uint64
	CgroupFile       uint64
	CgroupKernel     uint64
	CgroupHighLimit  uint64 // 0 when unlimited
	CgroupMaxLimit   uint64 // 0 when unlimited
	CgroupHighEvents uint64
	CgroupOOMKills   uint64
	CgroupTopProcess string
	CgroupTopRSS     uint64

	GoHeapAlloc  uint64
	GoHeapSys    uint64
	GoGoroutines int

	AgentsCurrent    uint64
	AgentsMaxLimit   uint64 // 0 when unlimited
	AgentsHighEvents uint64
}

type serviceHealthState struct {
	mu             sync.Mutex
	firing         bool
	lastFired      time.Time
	healthySince   time.Time
	transientSince time.Time
	prev           servicePressureSnapshot
}

const serviceHealthTransientPSIDebounce = 2 * time.Minute

// isTransientCacheReclaimPSI reports whether a firing alert is solely a
// short-lived PSI spike while the service's own anonymous memory is tiny and
// the database is healthy (typical during runner go test / build file-cache
// reclaim). Requiring persistence prevents noisy Inbox alerts that immediately
// self-resolve.
func isTransientCacheReclaimPSI(prev, cur servicePressureSnapshot, dbLatency time.Duration, dbErr error, reason string) bool {
	if !cur.Valid || dbErr != nil || dbLatency >= serviceHealthDBLatencyFire {
		return false
	}
	if prev.Valid && cur.CgroupOOMKills > prev.CgroupOOMKills {
		return false
	}
	if cur.CgroupAnon == 0 || cur.CgroupHighLimit == 0 {
		return false
	}
	anonPct := float64(cur.CgroupAnon) * 100 / float64(cur.CgroupHighLimit)
	if anonPct >= 25 {
		return false
	}
	if strings.Contains(reason, "mendekati batas") || strings.Contains(reason, "pekerja agent") {
		return false
	}
	return true
}

var serviceHealthAlert serviceHealthState

// cgroupHighEventsAreActionable reports whether a spike in memory.events:high
// reflects real memory pressure rather than the kernel reclaiming idle page
// cache. When memory.stat reports a low anonymous footprint well below the
// limit and host PSI is calm, throttle events only indicate cache reclaim.
func cgroupHighEventsAreActionable(cur servicePressureSnapshot) bool {
	if cur.CgroupAnon == 0 || cur.CgroupHighLimit == 0 {
		return true
	}
	anonPct := float64(cur.CgroupAnon) * 100 / float64(cur.CgroupHighLimit)
	if anonPct >= serviceHealthCgroupClearPct {
		return true
	}
	return cur.PSIFullAvg10 >= serviceHealthPSIFullClear || cur.PSISomeAvg10 >= serviceHealthPSISomeClear
}

// evaluateServiceHealth decides whether a sample warrants an alert. It is pure
// so the thresholds can be tested without touching /proc or cgroups.
func evaluateServiceHealth(prev, cur servicePressureSnapshot, dbLatency time.Duration, dbErr error) (bool, string) {
	signals := make([]string, 0, 4)

	if cur.Valid {
		if cur.PSIFullAvg10 >= serviceHealthPSIFullFire {
			signals = append(signals, fmt.Sprintf("%.1f%% waktu CPU terhenti total karena memori", cur.PSIFullAvg10))
		} else if cur.PSISomeAvg10 >= serviceHealthPSISomeFire {
			signals = append(signals, fmt.Sprintf("%.1f%% waktu CPU tertahan menunggu memori", cur.PSISomeAvg10))
		}
		if cur.CgroupHighLimit > 0 && float64(cgroupPressureUsed(cur.CgroupCurrent, cur.CgroupAnon))*100 >= float64(cur.CgroupHighLimit)*serviceHealthCgroupHighPct {
			signals = append(signals, fmt.Sprintf("memori layanan %s mendekati batas %s", formatBytes(cgroupPressureUsed(cur.CgroupCurrent, cur.CgroupAnon)), formatBytes(cur.CgroupHighLimit)))
		}
		if prev.Valid && cur.CgroupHighEvents > prev.CgroupHighEvents && cur.CgroupHighEvents-prev.CgroupHighEvents >= serviceHealthHighEventFire && cgroupHighEventsAreActionable(cur) {
			signals = append(signals, fmt.Sprintf("layanan ditahan kernel %d kali karena batas memori", cur.CgroupHighEvents-prev.CgroupHighEvents))
		}
		if prev.Valid && cur.CgroupOOMKills > prev.CgroupOOMKills {
			signals = append(signals, "proses layanan sempat dihentikan karena kehabisan memori")
		}
		if cur.AgentsMaxLimit > 0 && float64(cur.AgentsCurrent)*100 >= float64(cur.AgentsMaxLimit)*serviceHealthCgroupHighPct {
			signals = append(signals, fmt.Sprintf("pekerja agent memakai %s dari batas %s", formatBytes(cur.AgentsCurrent), formatBytes(cur.AgentsMaxLimit)))
		}
	}

	if dbErr != nil {
		signals = append(signals, "database tidak merespons: "+dbErr.Error())
	} else if dbLatency >= serviceHealthDBLatencyFire {
		signals = append(signals, fmt.Sprintf("database merespons lambat (%s)", dbLatency.Round(time.Millisecond)))
	}

	if len(signals) == 0 {
		return false, ""
	}
	return true, strings.Join(signals, "; ")
}

// isServiceHealthCalmForRecovery applies hysteresis so metrics hovering just
// below the fire threshold do not flap between alert and recovery.
// cgroupPressureUsed prefers the cgroup's anonymous memory, the part that
// cannot be reclaimed, and falls back to the total when it is not sampled.
func cgroupPressureUsed(current, anon uint64) uint64 {
	if anon > 0 {
		return anon
	}
	return current
}

func isServiceHealthCalmForRecovery(prev, cur servicePressureSnapshot, dbLatency time.Duration, dbErr error) bool {
	if dbErr != nil || dbLatency >= serviceHealthDBLatencyClear {
		return false
	}
	if !cur.Valid {
		return true
	}
	if cur.PSIFullAvg10 >= serviceHealthPSIFullClear || cur.PSISomeAvg10 >= serviceHealthPSISomeClear {
		return false
	}
	if cur.CgroupHighLimit > 0 && float64(cgroupPressureUsed(cur.CgroupCurrent, cur.CgroupAnon))*100 >= float64(cur.CgroupHighLimit)*serviceHealthCgroupClearPct {
		return false
	}
	if cur.AgentsMaxLimit > 0 && float64(cur.AgentsCurrent)*100 >= float64(cur.AgentsMaxLimit)*serviceHealthCgroupClearPct {
		return false
	}
	if prev.Valid && cur.CgroupHighEvents > prev.CgroupHighEvents && cur.CgroupHighEvents-prev.CgroupHighEvents >= serviceHealthHighEventFire && cgroupHighEventsAreActionable(cur) {
		return false
	}
	if prev.Valid && cur.CgroupOOMKills > prev.CgroupOOMKills {
		return false
	}
	return true
}

func isServiceHealthRecoveryMessage(content string) bool {
	return strings.Contains(content, "kembali normal")
}

// checkServiceHealthAlert posts one alert into the dedicated health room and a
// recovery note once the host has been calm for a while.
func (s *Server) checkServiceHealthAlert(ctx context.Context, snap servicePressureSnapshot, dbLatency time.Duration, dbErr error) {
	if s.projectStudioRepo == nil {
		return
	}
	now := time.Now().UTC()

	sampleValid := snap.Valid || dbErr != nil || dbLatency > 0
	if !sampleValid {
		return
	}

	st := &serviceHealthAlert
	st.mu.Lock()
	prev := st.prev
	fire, reason := evaluateServiceHealth(prev, snap, dbLatency, dbErr)
	calm := !fire && isServiceHealthCalmForRecovery(prev, snap, dbLatency, dbErr)
	st.prev = snap

	if !fire {
		st.transientSince = time.Time{}
		if st.firing {
			if !calm {
				// Hysteresis band: not bad enough to re-alert, not calm enough to recover.
				st.healthySince = time.Time{}
				st.mu.Unlock()
				return
			}
			if st.healthySince.IsZero() {
				st.healthySince = now
			}
			if now.Sub(st.healthySince) >= serviceHealthResolveAfter {
				st.firing = false
				st.healthySince = time.Time{}
				st.mu.Unlock()
				s.resolveServiceHealthRooms(ctx, false)
				return
			}
			st.mu.Unlock()
			return
		}
		st.mu.Unlock()
		if calm {
			// Persisted state, not process memory: a room left open by an alert
			// before a restart or deploy must still be closed once the host is
			// calm, otherwise that conversation can never be done.
			s.resolveServiceHealthRooms(ctx, true)
		}
		return
	}

	st.healthySince = time.Time{}
	if !st.firing && isTransientCacheReclaimPSI(prev, snap, dbLatency, dbErr, reason) {
		if st.transientSince.IsZero() {
			st.transientSince = now
			st.mu.Unlock()
			return
		}
		if now.Sub(st.transientSince) < serviceHealthTransientPSIDebounce {
			st.mu.Unlock()
			return
		}
	}
	st.transientSince = time.Time{}
	if st.firing && now.Sub(st.lastFired) < serviceHealthCooldown {
		st.mu.Unlock()
		return
	}
	st.firing = true
	st.lastFired = now
	st.mu.Unlock()

	if syncedAt := s.postServiceHealthAlert(ctx, reason, serviceHealthMessage(reason, snap), now); !syncedAt.IsZero() {
		st.mu.Lock()
		if syncedAt.After(st.lastFired) || st.lastFired.Equal(now) {
			st.lastFired = syncedAt
		}
		st.mu.Unlock()
	}
}

func serviceHealthMessage(reason string, snap servicePressureSnapshot) string {
	var b strings.Builder
	b.WriteString("Halo, Cuan mendeteksi tekanan memori di server yang dapat memperlambat aplikasi dan antrean tugas.\n\n")
	b.WriteString("Yang terdeteksi: ")
	b.WriteString(reason)
	b.WriteString(".\n\n")
	if snap.Valid {
		b.WriteString(fmt.Sprintf("- Memori layanan aplikasi: %s", formatBytes(snap.CgroupCurrent)))
		if snap.CgroupHighLimit > 0 {
			b.WriteString(fmt.Sprintf(" dari batas %s", formatBytes(snap.CgroupHighLimit)))
		}
		b.WriteString("\n")
		if snap.CgroupAnon > 0 || snap.CgroupFile > 0 || snap.CgroupKernel > 0 {
			b.WriteString(fmt.Sprintf("- Rincian cgroup: anonim %s, cache file %s, kernel %s\n", formatBytes(snap.CgroupAnon), formatBytes(snap.CgroupFile), formatBytes(snap.CgroupKernel)))
		}
		if snap.CgroupTopProcess != "" && snap.CgroupTopRSS > 0 {
			b.WriteString(fmt.Sprintf("- Proses terbesar: %s (%s RSS)\n", snap.CgroupTopProcess, formatBytes(snap.CgroupTopRSS)))
		}
		b.WriteString(fmt.Sprintf("- Pekerja agent & build: %s\n", formatBytes(snap.AgentsCurrent)))
	}
	if snap.GoHeapAlloc > 0 || snap.GoHeapSys > 0 {
		b.WriteString(fmt.Sprintf("- Heap Go proses pemantau: %s aktif, %s dicadangkan; %d goroutine\n", formatBytes(snap.GoHeapAlloc), formatBytes(snap.GoHeapSys), snap.GoGoroutines))
	}
	b.WriteString("\nPekerja agent dan build sudah dipisahkan ke cgroup tersendiri agar aplikasi tetap mendapat prioritas. Jika peringatan ini muncul berulang, eksekusi tugas sebaiknya dipindahkan ke runner kedua atau kapasitas server ditambah.")
	return b.String()
}

// readCgroupStat reads one field from a cgroup memory.stat file.
func readCgroupStat(path, field string) uint64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		parts := strings.Fields(scanner.Text())
		if len(parts) != 2 || parts[0] != field {
			continue
		}
		if value, err := strconv.ParseUint(parts[1], 10, 64); err == nil {
			return value
		}
	}
	return 0
}

// acquireServiceHealthLease serializes health room mutations across server and
// chat-worker processes sharing the same database so concurrent cycles cannot
// post duplicate alerts or recovery notes.
func (s *Server) acquireServiceHealthLease(ctx context.Context) (func(), bool) {
	return s.acquireWatchdogLease(ctx, serviceHealthClusterLockKey)
}

// acquireWatchdogLease serializes one watchdog's room mutations across server
// and chat-worker processes. A nil return with ok=false means another process
// holds the lease and this cycle must be skipped, not duplicated.
func (s *Server) acquireWatchdogLease(ctx context.Context, key string) (func(), bool) {
	if s.db != nil {
		conn, err := s.db.Conn(ctx)
		if err == nil {
			var locked bool
			if queryErr := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1,0))`, key).Scan(&locked); queryErr == nil {
				if !locked {
					_ = conn.Close()
					return nil, false
				}
				return func() {
					unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1,0))`, key)
					_ = conn.Close()
				}, true
			}
			_ = conn.Close()
		}
	}
	mu := watchdogFallbackLease(key)
	if !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
}

var (
	watchdogFallbackMu    sync.Mutex
	watchdogFallbackLocks = map[string]*sync.Mutex{}
)

func watchdogFallbackLease(key string) *sync.Mutex {
	watchdogFallbackMu.Lock()
	defer watchdogFallbackMu.Unlock()
	mu, ok := watchdogFallbackLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		watchdogFallbackLocks[key] = mu
	}
	return mu
}

func (s *Server) findServiceHealthRooms(ctx context.Context) (unresolved []db.ProjectRoom, resolved []db.ProjectRoom, err error) {
	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rooms {
		if s.isCustomerRoom(ctx, r.ID) {
			continue
		}
		if r.Topic != serviceHealthRoomTopic && r.Title != serviceHealthRoomTitle {
			continue
		}
		if r.ResolvedAt == nil {
			unresolved = append(unresolved, r)
		} else {
			resolved = append(resolved, r)
		}
	}
	return unresolved, resolved, nil
}

func (s *Server) postMessageToHealthRoom(ctx context.Context, roomID, content string) bool {
	now := time.Now().UTC()
	msg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "Cuan Watchdog",
		Content:    content,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
		return false
	}
	s.publishInbox(roomID)
	return true
}

// resolveServiceHealthRooms closes open health conversations whose alert is
// over. It reads persisted room state rather than in-memory alert state alone,
// so multiple processes or restarts cannot emit duplicate recovery notes or
// create standalone recovery rooms.
func (s *Server) resolveServiceHealthRooms(ctx context.Context, requireElapsedFromMessage bool) {
	if s.projectStudioRepo == nil {
		return
	}
	release, ok := s.acquireServiceHealthLease(ctx)
	if !ok {
		return
	}
	defer release()

	unresolved, _, err := s.findServiceHealthRooms(ctx)
	if err != nil || len(unresolved) == 0 {
		return
	}
	for _, room := range unresolved {
		messages, err := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, room.ID, 1)
		if err != nil || len(messages) == 0 {
			continue
		}
		last := messages[len(messages)-1]
		if last.AuthorID != "agent_cuan" {
			continue
		}
		if !isServiceHealthRecoveryMessage(last.Content) {
			if requireElapsedFromMessage && time.Since(last.CreatedAt) < serviceHealthResolveAfter {
				continue
			}
			if !s.postMessageToHealthRoom(ctx, room.ID, serviceHealthRecoveryMessage) {
				continue
			}
		}
		resolveAt := time.Now().UTC()
		if err := s.projectStudioRepo.SetRoomResolved(ctx, room.ID, &resolveAt); err == nil {
			s.publishInbox(room.ID)
		}
	}
}

// postServiceHealthAlert reuses the canonical health room (reopening it if
// previously resolved) and enforces persisted cooldown across processes.
func (s *Server) postServiceHealthAlert(ctx context.Context, reason, content string, now time.Time) time.Time {
	if s.projectStudioRepo == nil || strings.TrimSpace(content) == "" {
		return time.Time{}
	}
	release, ok := s.acquireServiceHealthLease(ctx)
	if !ok {
		return time.Time{}
	}
	defer release()

	unresolved, resolved, err := s.findServiceHealthRooms(ctx)
	if err == nil {
		for _, r := range unresolved {
			messages, msgErr := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, r.ID, 1)
			if msgErr == nil && len(messages) > 0 {
				last := messages[len(messages)-1]
				if last.AuthorID == "agent_cuan" && !isServiceHealthRecoveryMessage(last.Content) {
					if now.Sub(last.CreatedAt) < serviceHealthCooldown {
						return last.CreatedAt
					}
					// The same condition is already on the record. Restating it
					// this often adds no information; only a changed reason (a new
					// or worse signal) or a long-overdue reminder warrants a post.
					if reason != "" && strings.Contains(last.Content, "Yang terdeteksi: "+reason+".") && now.Sub(last.CreatedAt) < serviceHealthReminderInterval {
						return last.CreatedAt
					}
				}
			}
		}
	}

	targetRoomID := ""
	if len(unresolved) > 0 {
		targetRoomID = unresolved[0].ID
	} else if len(resolved) > 0 {
		targetRoomID = resolved[0].ID
		if err := s.projectStudioRepo.SetRoomResolved(ctx, targetRoomID, nil); err != nil {
			targetRoomID = ""
		}
	}
	if targetRoomID == "" {
		targetRoomID = db.GenerateUUID()
		room := &db.ProjectRoom{
			ID:        targetRoomID,
			ProjectID: "default",
			Title:     serviceHealthRoomTitle,
			Topic:     serviceHealthRoomTopic,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
			return time.Time{}
		}
	}
	if !s.postMessageToHealthRoom(ctx, targetRoomID, content) {
		return time.Time{}
	}
	return now
}

// sampleServiceHealth reads host pressure and the service's own cgroup budget,
// then probes the database the same way /readyz does.
func (s *Server) sampleServiceHealth(ctx context.Context) (servicePressureSnapshot, time.Duration, error) {
	snap := servicePressureSnapshot{}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	snap.GoHeapAlloc = mem.HeapAlloc
	snap.GoHeapSys = mem.HeapSys
	snap.GoGoroutines = runtime.NumGoroutine()
	if some, full, ok := readMemoryPressure("/proc/pressure/memory"); ok {
		snap.Valid = true
		snap.PSISomeAvg10 = some
		snap.PSIFullAvg10 = full
	}
	if dir := serviceCgroupDir(); dir != "" {
		if current, ok := readCgroupUint(filepath.Join(dir, "memory.current")); ok {
			snap.Valid = true
			snap.CgroupCurrent = current
		}
		snap.CgroupAnon = readCgroupStat(filepath.Join(dir, "memory.stat"), "anon")
		snap.CgroupFile = readCgroupStat(filepath.Join(dir, "memory.stat"), "file")
		snap.CgroupKernel = readCgroupStat(filepath.Join(dir, "memory.stat"), "kernel")
		snap.CgroupTopProcess, snap.CgroupTopRSS = largestCgroupProcess(filepath.Join(dir, "cgroup.procs"), "/proc")
		if high, ok := readCgroupUint(filepath.Join(dir, "memory.high")); ok {
			snap.CgroupHighLimit = high
		}
		if max, ok := readCgroupUint(filepath.Join(dir, "memory.max")); ok {
			snap.CgroupMaxLimit = max
		}
		events := readCgroupEvents(filepath.Join(dir, "memory.events"))
		snap.CgroupHighEvents = events["high"]
		snap.CgroupOOMKills = events["oom_kill"]
	}
	agentsDir := terminal.WorkerSliceCgroupPath("cuan-agents.slice")
	if current, ok := readCgroupUint(filepath.Join(agentsDir, "memory.current")); ok {
		snap.AgentsCurrent = current
	}
	if max, ok := readCgroupUint(filepath.Join(agentsDir, "memory.max")); ok {
		snap.AgentsMaxLimit = max
	}
	snap.AgentsHighEvents = readCgroupEvents(filepath.Join(agentsDir, "memory.events"))["high"]

	latency := time.Duration(0)
	var dbErr error
	if s.db != nil {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		start := time.Now()
		dbErr = s.db.PingContext(pingCtx)
		latency = time.Since(start)
		cancel()
	}
	return snap, latency, dbErr
}

// largestCgroupProcess identifies the process with the largest resident set in
// a cgroup. The watchdog may run in the Inbox worker, so runtime.MemStats only
// describes that worker; this reads the service's member processes directly.
func largestCgroupProcess(cgroupProcsPath, procRoot string) (name string, rss uint64) {
	data, err := os.ReadFile(cgroupProcsPath)
	if err != nil {
		return "", 0
	}
	for _, rawPID := range strings.Fields(string(data)) {
		if _, err := strconv.ParseUint(rawPID, 10, 32); err != nil {
			continue
		}
		status, err := os.ReadFile(filepath.Join(procRoot, rawPID, "status"))
		if err != nil {
			continue
		}
		processName := ""
		var processRSS uint64
		scanner := bufio.NewScanner(strings.NewReader(string(status)))
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 2 {
				continue
			}
			switch fields[0] {
			case "Name:":
				processName = fields[1]
			case "VmRSS:":
				if len(fields) >= 3 && fields[2] == "kB" {
					if kib, parseErr := strconv.ParseUint(fields[1], 10, 64); parseErr == nil {
						processRSS = kib * 1024
					}
				}
			}
		}
		if processName != "" && processRSS > rss {
			name, rss = processName, processRSS
		}
	}
	return name, rss
}

// serviceCgroupDir resolves /proc/self/cgroup to the service's cgroup directory.
// serviceCgroupUnit is the API service's cgroup inside the unified hierarchy.
// The watchdog reports the API's budget, so it must read that unit even when it
// happens to run in the chat worker: reading /proc/self/cgroup made a
// production alert claim "Memori layanan aplikasi: 43.6 MiB dari batas 971.0
// MiB" (the Inbox worker's own small cgroup) while the API really had ~1 GiB of
// 2.3 GiB, which sends the reader to the wrong conclusion about capacity.
const serviceCgroupUnit = "system.slice/cuan.service"

func serviceCgroupDir() string {
	return serviceCgroupDirAt("/sys/fs/cgroup")
}

func serviceCgroupDirAt(root string) string {
	if st, err := os.Stat(filepath.Join(root, serviceCgroupUnit)); err == nil && st.IsDir() {
		return filepath.Join(root, serviceCgroupUnit)
	}
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "0::") {
			continue
		}
		path := strings.TrimPrefix(line, "0::")
		if path == "" || path == "/" {
			return root
		}
		cleanRoot := filepath.Clean(root)
		candidate := filepath.Join(cleanRoot, path)
		rel, relErr := filepath.Rel(cleanRoot, candidate)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return ""
		}
		return candidate
	}
	return ""
}

func readMemoryPressure(path string) (some, full float64, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "some":
			some, ok = parseAvg10(fields)
		case "full":
			full, _ = parseAvg10(fields)
		}
	}
	return some, full, ok
}

func parseAvg10(fields []string) (float64, bool) {
	for _, field := range fields {
		if !strings.HasPrefix(field, "avg10=") {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimPrefix(field, "avg10="), 64)
		if err != nil {
			return 0, false
		}
		return value, true
	}
	return 0, false
}

// readCgroupUint reads a single-number cgroup v2 file. "max" means unlimited.
func readCgroupUint(path string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "max" {
		return 0, true
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func readCgroupEvents(path string) map[string]uint64 {
	events := map[string]uint64{}
	data, err := os.ReadFile(path)
	if err != nil {
		return events
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		events[fields[0]] = value
	}
	return events
}
