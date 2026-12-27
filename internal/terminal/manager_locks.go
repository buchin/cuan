package terminal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
)

func (m *Manager) taskLockPath(taskID string) (string, error) {
	if !validTaskIDRegex.MatchString(taskID) {
		return "", ErrInvalidTaskID
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, taskID+".lock"), nil
}
func (m *Manager) TaskExecutionActive(taskID string) (bool, error) {
	path, err := m.taskLockPath(taskID)
	if err != nil {
		return false, err
	}
	return taskprocess.Active(path)
}

func (m *Manager) projectLockPath(projectID string) (string, error) {
	if !validTaskIDRegex.MatchString(projectID) {
		return "", fmt.Errorf("invalid project ID: %s", projectID)
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "project_"+projectID+".lock"), nil
}

func (m *Manager) projectOpsLockPath(projectID string) (string, error) {
	if !validTaskIDRegex.MatchString(projectID) {
		return "", fmt.Errorf("invalid project ID: %s", projectID)
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "project_"+projectID+"_ops.lock"), nil
}

func (m *Manager) projectMigrationLockPath(projectID string) (string, error) {
	if !validTaskIDRegex.MatchString(projectID) {
		return "", fmt.Errorf("invalid project ID: %s", projectID)
	}
	root, err := filepath.Abs(filepath.Join(m.cfg.WorkspacesDir, ".task-execution-locks"))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "project_"+projectID+"_migration.lock"), nil
}

func (m *Manager) ProjectLaneActive(projectID string, lane string) (bool, error) {
	if projectID == "" {
		return false, nil
	}
	normalizedLane := task.NormalizeExecutionCategory(lane)
	if normalizedLane == "" {
		normalizedLane = task.ExecutionCategoryCode
	}

	// Active schema migration blocks ALL lanes
	migPath, err := m.projectMigrationLockPath(projectID)
	if err == nil {
		if active, aErr := taskprocess.Active(migPath); aErr == nil && active {
			return true, nil
		}
	}

	if normalizedLane == task.ExecutionCategoryReadOnly {
		// Readonly lane only blocked by active schema migration
		return false, nil
	}

	if normalizedLane == task.ExecutionCategoryOps {
		// Ops lane: check ops lock
		opsPath, err := m.projectOpsLockPath(projectID)
		if err != nil {
			return false, err
		}
		return taskprocess.Active(opsPath)
	}

	// Code lane: check git deployment lock
	m.mu.RLock()
	if activeTaskID, exists := m.projectSessions[projectID]; exists && activeTaskID != "" && !strings.HasPrefix(activeTaskID, "project-term-") {
		if sess, ok := m.sessions[activeTaskID]; ok && !sess.IsClosed() {
			m.mu.RUnlock()
			return true, nil
		}
	}
	m.mu.RUnlock()
	path, err := m.projectLockPath(projectID)
	if err != nil {
		return false, err
	}
	return taskprocess.Active(path)
}

func (m *Manager) ProjectExecutionActive(projectID string) (bool, error) {
	return m.ProjectLaneActive(projectID, task.ExecutionCategoryCode)
}

func (m *Manager) AcquireProjectExecutionLease(projectID string) (io.Closer, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	path, err := m.projectLockPath(projectID)
	if err != nil {
		return nil, err
	}
	return taskprocess.Acquire(path)
}

// AcquireTaskExecutionLease prevents a provider process starting during cleanup.
// The caller must close the lease; active or uncertain ownership refuses cleanup.
func (m *Manager) AcquireTaskExecutionLease(taskID string) (io.Closer, error) {
	path, err := m.taskLockPath(taskID)
	if err != nil {
		return nil, err
	}
	return taskprocess.Acquire(path)
}

type ProjectActiveRunner struct {
	ProjectID    string    `json:"project_id"`
	TaskID       string    `json:"task_id"`
	PID          int       `json:"pid,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastActivity time.Time `json:"last_activity"`
	RecentOutput string    `json:"recent_output,omitempty"`
}

func (m *Manager) GetProjectActiveRunner(projectID string) *ProjectActiveRunner {
	if projectID == "" {
		return nil
	}
	m.mu.Lock()
	activeTaskID, exists := m.projectSessions[projectID]
	if !exists || activeTaskID == "" || strings.HasPrefix(activeTaskID, "project-term-") {
		m.mu.Unlock()
		return nil
	}
	sess, ok := m.sessions[activeTaskID]
	if !ok || sess.IsClosed() {
		delete(m.projectSessions, projectID)
		m.mu.Unlock()
		return nil
	}
	var pid int
	if sess.PTY() != nil {
		pid = sess.PTY().PID()
		if pid <= 0 || (syscall.Kill(pid, 0) != nil && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)) {
			delete(m.projectSessions, projectID)
			delete(m.sessions, activeTaskID)
			_ = sess.Close()
			m.mu.Unlock()
			return nil
		}
	}
	var output string
	if buf := sess.historyBuffer; buf != nil {
		b := buf.Bytes()
		if len(b) > 2000 {
			output = string(b[len(b)-2000:])
		} else {
			output = string(b)
		}
	}
	createdAt := sess.CreatedAt()
	lastActivity := sess.LastActivity()
	m.mu.Unlock()

	return &ProjectActiveRunner{
		ProjectID:    projectID,
		TaskID:       activeTaskID,
		PID:          pid,
		CreatedAt:    createdAt,
		LastActivity: lastActivity,
		RecentOutput: output,
	}
}

// ActiveProjectRunners returns a snapshot of all active project runners with live processes.
func (m *Manager) ActiveProjectRunners() []*ProjectActiveRunner {
	m.mu.RLock()
	var projects []string
	for pID := range m.projectSessions {
		projects = append(projects, pID)
	}
	m.mu.RUnlock()

	var result []*ProjectActiveRunner
	for _, pID := range projects {
		if active := m.GetProjectActiveRunner(pID); active != nil {
			result = append(result, active)
		}
	}
	return result
}

// ensureResourceGuardrailEnv delegates to taskprocess.EnsureResourceGuardrailEnv
// so task supervisors and project terminals share one adaptive resource policy.
func ensureResourceGuardrailEnv(env []string) []string {
	return taskprocess.EnsureResourceGuardrailEnv(env)
}
