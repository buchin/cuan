package terminal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Task aliases live in memory today, so a web or runner restart forgets that a
// "Terminal ·" task is attached to a live project worker. The zombie reaper uses
// that alias as its proof of attachment (zombie_reaper.go isTaskActiveOnHost), so
// losing it retires an attempt that is still streaming — production task
// task_508f5175ea78 shows five attempts marked failed with no end time and no
// error, while its project terminal kept serving frames.
//
// The mapping is small, stable and documentary, so it is persisted beside the
// socket it describes and read back on demand. A stale alias costs nothing: the
// reader still checks that the target session/socket is alive.
func (m *Manager) aliasFilePath() string {
	return filepath.Join(socketDir(), "cuan-task-aliases.json")
}

// persistTaskAliases writes the current mapping. Failures are ignored: an
// unwritable spool must not break terminal attach.
func (m *Manager) persistTaskAliases() {
	m.mu.RLock()
	snapshot := make(map[string]string, len(m.taskAliases))
	for taskID, key := range m.taskAliases {
		snapshot[taskID] = key
	}
	m.mu.RUnlock()
	if len(snapshot) == 0 {
		return
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	tmp := m.aliasFilePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, m.aliasFilePath())
	}
}

// loadTaskAliases restores a persisted mapping into memory. Only entries whose
// target still exists are kept, so a stale file cannot resurrect a dead session.
func (m *Manager) loadTaskAliases() {
	data, err := os.ReadFile(m.aliasFilePath())
	if err != nil {
		return
	}
	restored := map[string]string{}
	if err := json.Unmarshal(data, &restored); err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.taskAliases == nil {
		m.taskAliases = make(map[string]string)
	}
	for taskID, key := range restored {
		taskID, key = strings.TrimSpace(taskID), strings.TrimSpace(key)
		if taskID == "" || key == "" {
			continue
		}
		if _, exists := m.taskAliases[taskID]; exists {
			continue
		}
		m.taskAliases[taskID] = key
	}
}
