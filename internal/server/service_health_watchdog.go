package server

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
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

	serviceHealthCooldown      = 15 * time.Minute
	serviceHealthResolveAfter  = 10 * time.Minute
	serviceHealthPSIFullFire   = 5.0  // percent of wall time fully stalled
	serviceHealthPSISomeFire   = 25.0 // percent of wall time partly stalled
	serviceHealthCgroupHighPct = 95.0 // percent of MemoryHigh consumed
	serviceHealthHighEventFire = 100  // cgroup throttle events between samples
	serviceHealthDBLatencyFire = 2 * time.Second
)

// servicePressureSnapshot is one sample of the signals that predicted the
// outage. A zero Valid means the host does not expose them (non-Linux), so only
// the database probe is evaluated.
type servicePressureSnapshot struct {
	Valid bool

	PSISomeAvg10 float64
	PSIFullAvg10 float64

	CgroupCurrent    uint64
	CgroupHighLimit  uint64 // 0 when unlimited
	CgroupMaxLimit   uint64 // 0 when unlimited
	CgroupHighEvents uint64
	CgroupOOMKills   uint64

	AgentsCurrent    uint64
	AgentsMaxLimit   uint64 // 0 when unlimited
	AgentsHighEvents uint64
}

type serviceHealthState struct {
	mu           sync.Mutex
	firing       bool
	lastFired    time.Time
	healthySince time.Time
	prev         servicePressureSnapshot
}

var serviceHealthAlert serviceHealthState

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
		if cur.CgroupHighLimit > 0 && float64(cur.CgroupCurrent)*100 >= float64(cur.CgroupHighLimit)*serviceHealthCgroupHighPct {
			signals = append(signals, fmt.Sprintf("memori layanan %s mendekati batas %s", formatBytes(cur.CgroupCurrent), formatBytes(cur.CgroupHighLimit)))
		}
		if prev.Valid && cur.CgroupHighEvents > prev.CgroupHighEvents && cur.CgroupHighEvents-prev.CgroupHighEvents >= serviceHealthHighEventFire {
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
	fire, reason := evaluateServiceHealth(st.prev, snap, dbLatency, dbErr)
	st.prev = snap

	if !fire {
		if st.firing {
			if st.healthySince.IsZero() {
				st.healthySince = now
			}
			if now.Sub(st.healthySince) >= serviceHealthResolveAfter {
				st.firing = false
				st.healthySince = time.Time{}
				st.mu.Unlock()
				if roomID := s.postServiceHealthMessage(ctx, "Server kembali normal. Tekanan memori dan respons database sudah berada di batas aman."); roomID != "" {
					// Close the alert conversation once the host is calm again;
					// a new alert message reopens it.
					now := time.Now().UTC()
					if err := s.projectStudioRepo.SetRoomResolved(ctx, roomID, &now); err == nil {
						s.publishInbox(roomID)
					}
				}
				return
			}
		}
		st.mu.Unlock()
		// Persisted state, not process memory: a room left open by an alert
		// before a restart or deploy must still be closed once the host is
		// calm, otherwise that conversation can never be done.
		s.closeRecoveredHealthRoom(ctx)
		return
	}

	st.healthySince = time.Time{}
	if st.firing && now.Sub(st.lastFired) < serviceHealthCooldown {
		st.mu.Unlock()
		return
	}
	st.firing = true
	st.lastFired = now
	st.mu.Unlock()

	s.postServiceHealthMessage(ctx, serviceHealthMessage(reason, snap))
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
		b.WriteString(fmt.Sprintf("- Pekerja agent & build: %s\n", formatBytes(snap.AgentsCurrent)))
	}
	b.WriteString("\nPekerja agent dan build sudah dipisahkan ke cgroup tersendiri agar aplikasi tetap mendapat prioritas. Jika peringatan ini muncul berulang, eksekusi tugas sebaiknya dipindahkan ke runner kedua atau kapasitas server ditambah.")
	return b.String()
}

// closeRecoveredHealthRoom resolves a health conversation whose alert is over.
// It reads the room's last message instead of in-memory alert state, so a
// restart between the alert and the recovery cannot strand the room.
func (s *Server) closeRecoveredHealthRoom(ctx context.Context) {
	if s.projectStudioRepo == nil {
		return
	}
	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil {
		return
	}
	for _, room := range rooms {
		if room.Topic != serviceHealthRoomTopic || room.ResolvedAt != nil {
			continue
		}
		messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room.ID)
		if err != nil || len(messages) == 0 {
			continue
		}
		last := messages[len(messages)-1]
		if last.AuthorID != "agent_cuan" {
			continue
		}
		if !strings.Contains(last.Content, "kembali normal") {
			if time.Since(last.CreatedAt) < serviceHealthResolveAfter {
				continue
			}
			if roomID := s.postServiceHealthMessage(ctx, "Server kembali normal. Tekanan memori dan respons database sudah berada di batas aman."); roomID == "" {
				continue
			}
		}
		now := time.Now().UTC()
		if err := s.projectStudioRepo.SetRoomResolved(ctx, room.ID, &now); err == nil {
			s.publishInbox(room.ID)
		}
	}
}

// postServiceHealthMessage reuses one room so repeated alerts do not clutter
// the Inbox.
func (s *Server) postServiceHealthMessage(ctx context.Context, content string) string {
	if s.projectStudioRepo == nil || strings.TrimSpace(content) == "" {
		return ""
	}
	targetRoomID := ""
	projID := "default"
	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err == nil {
		for _, r := range rooms {
			if r.ResolvedAt != nil || s.isCustomerRoom(ctx, r.ID) {
				continue
			}
			if r.Topic == serviceHealthRoomTopic || r.Title == serviceHealthRoomTitle {
				targetRoomID = r.ID
				if r.ProjectID != "" {
					projID = r.ProjectID
				}
				break
			}
		}
	}
	if targetRoomID == "" {
		now := time.Now().UTC()
		targetRoomID = db.GenerateUUID()
		room := &db.ProjectRoom{
			ID:        targetRoomID,
			ProjectID: projID,
			Title:     serviceHealthRoomTitle,
			Topic:     serviceHealthRoomTopic,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
			return ""
		}
	}
	msg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     targetRoomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "Cuan Watchdog",
		Content:    content,
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
		return ""
	}
	s.publishInbox(targetRoomID)
	return targetRoomID
}

// sampleServiceHealth reads host pressure and the service's own cgroup budget,
// then probes the database the same way /readyz does.
func (s *Server) sampleServiceHealth(ctx context.Context) (servicePressureSnapshot, time.Duration, error) {
	snap := servicePressureSnapshot{}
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

// serviceCgroupDir resolves /proc/self/cgroup to the service's cgroup directory.
func serviceCgroupDir() string {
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
			return "/sys/fs/cgroup"
		}
		return filepath.Join("/sys/fs/cgroup", path)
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
