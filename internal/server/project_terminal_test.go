package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/diagnostics"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func setupTestProjectRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	source := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", source}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=tester@example.com", "GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=tester@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--initial-branch=main")
	_ = os.WriteFile(filepath.Join(source, "README.md"), []byte("# Project Root\n"), 0644)
	run("add", "README.md")
	run("commit", "-m", "Initial commit")
	run("update-ref", "refs/remotes/origin/main", "HEAD")
	return source, run
}

func TestProjectTerminal_WorktreeIsolationAndUpstreamDetection(t *testing.T) {
	source, gitRun := setupTestProjectRepo(t)
	tempBase := t.TempDir()

	cfg := &config.Config{
		WorkspacesDir: tempBase,
		AppMode:       "studio",
	}

	srv := NewServer(cfg, nil)
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := "proj_terminal_worktree_drill"
	err := projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:            projID,
		Name:          "Lifeline Rescue Project",
		RepoURL:       "https://github.com/buchin/test-repo.git",
		LocalPath:     source,
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("create project failed: %v", err)
	}

	proj, err := projSvc.Get(context.Background(), projID)
	if err != nil {
		t.Fatalf("get project failed: %v", err)
	}

	// 1. Prepare Dedicated Project Terminal Workspace
	workDir, err := projSvc.ProjectTerminalWorkspace(context.Background(), projID, proj)
	if err != nil {
		t.Fatalf("ProjectTerminalWorkspace failed: %v", err)
	}

	if !strings.Contains(workDir, "terminal-workspaces") {
		t.Fatalf("expected workDir to be inside terminal-workspaces, got %s", workDir)
	}

	// Verify dedicated branch name
	out, err := exec.Command("git", "-C", workDir, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil {
		t.Fatalf("get branch failed: %v", err)
	}
	expectedBranch := "cuan/terminal-" + projID
	if strings.TrimSpace(string(out)) != expectedBranch {
		t.Fatalf("expected branch %s, got %s", expectedBranch, strings.TrimSpace(string(out)))
	}

	// 2. Write uncommitted scratch files in dedicated terminal worktree
	scratchFile := filepath.Join(workDir, "rescue_scratch.py")
	if err := os.WriteFile(scratchFile, []byte("print('uncommitted rescue logic')\n"), 0644); err != nil {
		t.Fatalf("write scratch file failed: %v", err)
	}

	// 3. Inspect initial upstream status (should be in sync)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/projects/"+projID+"/terminal/status", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET terminal status failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var initialStatus struct {
		BranchState   string             `json:"branch_state"`
		DefaultBranch string             `json:"default_branch"`
		Upstream      GitIntegrityReport `json:"upstream"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&initialStatus); err != nil {
		t.Fatalf("decode status failed: %v", err)
	}
	resp.Body.Close()

	if initialStatus.Upstream.BehindCount != 0 {
		t.Fatalf("expected behind_count 0 initially, got %d", initialStatus.Upstream.BehindCount)
	}
	// Production 2026-12-14: a long-lived terminal silently sat on an old
	// feature branch for months, so work never landed on the default
	// branch. Status must classify the workspace branch against the
	// project default and flag drift loudly.
	if initialStatus.BranchState != "terminal" || initialStatus.DefaultBranch != "main" {
		t.Fatalf("expected branch_state=terminal default_branch=main, got state=%q default=%q", initialStatus.BranchState, initialStatus.DefaultBranch)
	}
	if out, err := exec.Command("git", "-C", workDir, "checkout", "-b", "feature/drift-fixture").CombinedOutput(); err != nil {
		t.Fatalf("drift checkout failed: %v\n%s", err, out)
	}
	driftReq, _ := http.NewRequest("GET", ts.URL+"/api/v1/projects/"+projID+"/terminal/status", nil)
	driftResp, err := http.DefaultClient.Do(driftReq)
	if err != nil {
		t.Fatalf("GET drifted terminal status failed: %v", err)
	}
	var driftStatus struct {
		BranchState string             `json:"branch_state"`
		Upstream    GitIntegrityReport `json:"upstream"`
	}
	if err := json.NewDecoder(driftResp.Body).Decode(&driftStatus); err != nil {
		t.Fatalf("decode drifted status failed: %v", err)
	}
	driftResp.Body.Close()
	if driftStatus.BranchState != "other" {
		t.Fatalf("expected branch_state=other on drifted branch, got %q", driftStatus.BranchState)
	}
	foundDriftWarning := false
	for _, warning := range driftStatus.Upstream.Warnings {
		if strings.Contains(warning, "WORKSPACE BRANCH") && strings.Contains(warning, "feature/drift-fixture") {
			foundDriftWarning = true
		}
	}
	if !foundDriftWarning {
		t.Fatalf("expected WORKSPACE BRANCH drift warning, got %v", driftStatus.Upstream.Warnings)
	}
	if out, err := exec.Command("git", "-C", workDir, "checkout", expectedBranch).CombinedOutput(); err != nil {
		t.Fatalf("restore terminal branch failed: %v\n%s", err, out)
	}

	// 4. Simulate a new commit pushed to upstream (origin/main)
	_ = os.WriteFile(filepath.Join(source, "feature.txt"), []byte("new upstream feature\n"), 0644)
	gitRun("add", "feature.txt")
	gitRun("commit", "-m", "Remote upstream commit")
	gitRun("update-ref", "refs/remotes/origin/main", "HEAD")

	// 5. Trigger non-destructive sync-upstream
	syncReq, _ := http.NewRequest("POST", ts.URL+"/api/v1/projects/"+projID+"/terminal/sync-upstream", nil)
	syncResp, err := http.DefaultClient.Do(syncReq)
	if err != nil {
		t.Fatalf("POST sync-upstream failed: %v", err)
	}
	if syncResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from sync-upstream, got %d", syncResp.StatusCode)
	}
	var syncData struct {
		Status   string             `json:"status"`
		Upstream GitIntegrityReport `json:"upstream"`
	}
	if err := json.NewDecoder(syncResp.Body).Decode(&syncData); err != nil {
		t.Fatalf("decode sync response failed: %v", err)
	}
	syncResp.Body.Close()

	// 6. Verify upstream tracking detected the new upstream commit
	if syncData.Upstream.BehindCount != 1 {
		t.Fatalf("expected behind_count 1 after upstream commit, got %d (sync_status: %s)", syncData.Upstream.BehindCount, syncData.Upstream.SyncStatus)
	}
	if !strings.Contains(syncData.Upstream.SyncStatus, "behind by 1") {
		t.Fatalf("expected sync_status to indicate 'behind by 1', got %s", syncData.Upstream.SyncStatus)
	}

	// 7. Verify uncommitted scratch file was preserved safely without auto-overwrite
	scratchBytes, err := os.ReadFile(scratchFile)
	if err != nil {
		t.Fatalf("scratch file was lost or deleted: %v", err)
	}
	if !strings.Contains(string(scratchBytes), "uncommitted rescue logic") {
		t.Fatalf("scratch file content was corrupted: %s", string(scratchBytes))
	}
}

func TestProjectTerminal_WebSocketPersistenceAndReattach(t *testing.T) {
	source, _ := setupTestProjectRepo(t)
	tempBase := t.TempDir()

	cfg := &config.Config{
		WorkspacesDir: tempBase,
		AppMode:       "studio",
	}

	srv := NewServer(cfg, nil)
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := "proj_persistent_ws_drill"
	_ = projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:            projID,
		Name:          "Persistence WS Project",
		RepoURL:       "https://github.com/buchin/test-repo.git",
		LocalPath:     source,
		DefaultBranch: "main",
	})

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/projects/" + projID + "/terminal"

	// 1. Client 1 connects to persistent project terminal
	conn1, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial project terminal failed: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101, got %d", resp.StatusCode)
	}

	// Read initial connected handshake message
	_, payload, err := conn1.ReadMessage()
	if err != nil {
		t.Fatalf("read handshake from conn1 failed: %v", err)
	}
	var hs terminal.TerminalMessage
	_ = json.Unmarshal(payload, &hs)
	if hs.Type != "connected" {
		t.Fatalf("expected connected type, got %s", hs.Type)
	}

	// Send echo command from Client 1
	_ = conn1.WriteJSON(terminal.TerminalMessage{
		Type: "input",
		Data: "echo 'PERSISTENCE_DRILL_TOKEN_1'\n",
	})

	// Read binary PTY output until token appears
	var captured strings.Builder
	timeout := time.After(3 * time.Second)
	found := false
	for !found {
		select {
		case <-timeout:
			t.Fatalf("timed out waiting for echo from conn1, got: %s", captured.String())
		default:
			_ = conn1.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			msgType, data, err := conn1.ReadMessage()
			if err != nil {
				if strings.Contains(err.Error(), "timeout") {
					continue
				}
				t.Fatalf("conn1.ReadMessage error: %v", err)
			}
			if msgType == websocket.BinaryMessage {
				captured.Write(data)
				if strings.Contains(captured.String(), "PERSISTENCE_DRILL_TOKEN_1") {
					found = true
				}
			}
		}
	}

	// 2. Client 1 disconnects (closes browser tab)
	_ = conn1.Close()

	// Verify that the backend persistent session is still alive in terminalManager or via SocketBridge!
	sess, exists := srv.terminalManager.GetProjectSession(projID)
	if (!exists || sess == nil || sess.IsClosed()) && !terminal.ProjectSocketExists(projID) {
		t.Fatal("expected project terminal session to remain running in background after client disconnect")
	}

	// 3. Client 2 reconnects (re-attaches)
	conn2, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("re-attach dial failed: %v", err)
	}
	defer conn2.Close()

	// Read handshake
	_, _, err = conn2.ReadMessage()
	if err != nil {
		t.Fatalf("read handshake from conn2 failed: %v", err)
	}

	// Next frame should be binary scrollback history containing PERSISTENCE_DRILL_TOKEN_1
	msgType, histData, err := conn2.ReadMessage()
	if err != nil {
		t.Fatalf("read history buffer from conn2 failed: %v", err)
	}
	if msgType != websocket.BinaryMessage || !strings.Contains(string(histData), "PERSISTENCE_DRILL_TOKEN_1") {
		t.Fatalf("expected history buffer to contain 'PERSISTENCE_DRILL_TOKEN_1', got type=%d data=%q", msgType, string(histData))
	}

	// Send new command to reconnected session
	_ = conn2.WriteJSON(terminal.TerminalMessage{
		Type: "input",
		Data: "echo 'PERSISTENCE_DRILL_TOKEN_2'\n",
	})

	var captured2 strings.Builder
	deadline2 := time.Now().Add(4 * time.Second)
	_ = conn2.SetReadDeadline(deadline2)
	found2 := false
	for !found2 && time.Now().Before(deadline2) {
		msgType, data, err := conn2.ReadMessage()
		if err != nil {
			t.Fatalf("conn2.ReadMessage error: %v (captured: %q)", err, captured2.String())
		}
		if msgType == websocket.BinaryMessage {
			captured2.Write(data)
			if strings.Contains(captured2.String(), "PERSISTENCE_DRILL_TOKEN_2") {
				found2 = true
			}
		}
	}
	if !found2 {
		t.Fatalf("timed out waiting for second echo, got: %s", captured2.String())
	}

	// Clean up project terminal session explicitly via DELETE endpoint
	delReq, _ := http.NewRequest("DELETE", ts.URL+"/api/v1/projects/"+projID+"/terminal", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/v1/projects/{id}/terminal failed: %v (code %d)", err, delResp.StatusCode)
	}

	if _, exists := srv.terminalManager.GetProjectSession(projID); exists {
		t.Fatal("expected project session to be removed after explicit DELETE")
	}
}

func TestProjectTerminal_BrainFailoverRotation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("failed to validate token: %v", err)
	}

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := "proj_failover_drill"
	_ = projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "Brain Failover Project",
		LocalPath: tempBase,
	})

	// Pre-create persistent terminal session
	sess, err := srv.terminalManager.GetOrCreateProjectSession(context.Background(), projID, tempBase, "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	defer func() { _ = srv.terminalManager.CloseAll() }()

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// Helper to create working mock brain account
	makeBrain := func(label, model string) *agent.ProviderAccount {
		t.Helper()
		p, err := agent.CreateProviderAccount(owner.ID, label)
		if err != nil {
			t.Fatalf("CreateProviderAccount failed: %v", err)
		}
		home, _ := agent.ProviderAccountHome(owner.ID, p.ID)
		_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
		_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600)

		file := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
		data, err := os.ReadFile(file)
		if err == nil {
			var meta map[string]interface{}
			if err := json.Unmarshal(data, &meta); err == nil {
				meta["state"] = "unknown"
				if model != "" {
					meta["model_id"] = model
				}
				updated, _ := json.Marshal(meta)
				_ = os.WriteFile(file, updated, 0600)
			}
		}
		p, _ = agent.GetProviderAccount(owner.ID, p.ID)
		return p
	}

	acct1 := makeBrain("primary-limited", "gemini-1.5-pro")
	acct2 := makeBrain("backup-healthy", "gemini-1.5-flash")

	// Mark primary as quota limited
	if err := agent.RecordProviderAccountQuotaWithDuration(owner.ID, acct1.ID, 15*time.Minute, ""); err != nil {
		t.Fatalf("RecordProviderAccountQuotaWithDuration failed: %v", err)
	}

	// Call rotate-brain endpoint with authenticated session
	rotateReq, _ := http.NewRequest("POST", ts.URL+"/api/v1/projects/"+projID+"/terminal/rotate-brain", nil)
	rotateReq.Header.Set("Authorization", "Bearer "+token)

	rotateResp, err := http.DefaultClient.Do(rotateReq)
	if err != nil {
		t.Fatalf("rotate-brain request failed: %v", err)
	}
	defer rotateResp.Body.Close()

	if rotateResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from rotate-brain, got %d", rotateResp.StatusCode)
	}

	var rotateData struct {
		Status    string `json:"status"`
		AccountID string `json:"account_id"`
		ModelID   string `json:"model_id"`
	}
	if err := json.NewDecoder(rotateResp.Body).Decode(&rotateData); err != nil {
		t.Fatalf("decode rotate-brain response failed: %v", err)
	}

	if rotateData.Status != "rotated" {
		t.Fatalf("expected status 'rotated', got %s", rotateData.Status)
	}
	if rotateData.AccountID != acct2.ID {
		t.Fatalf("expected rotation to %s, got %s", acct2.ID, rotateData.AccountID)
	}

	// Verify that rotating brain terminates the old PTY session so the next connect
	// starts a clean session with the newly selected healthy brain.
	if !sess.IsClosed() {
		t.Fatal("expected old terminal session to be closed on brain rotation so next connect uses the new brain")
	}
	if _, ok := srv.terminalManager.GetProjectSession(projID); ok {
		t.Fatal("expected old project session to be removed from manager on brain rotation")
	}
	if activeBrain := srv.activeProjectTerminalBrain(projID); activeBrain == nil || activeBrain.AccountID != acct2.ID {
		t.Fatalf("expected active/preferred brain to be %s, got %+v", acct2.ID, activeBrain)
	}
}

func TestProjectTerminalUnavailableExplicitBrainDoesNotSilentlyUsePool(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)
	defer func() { _ = srv.terminalManager.CloseAll() }()
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("ValidateToken failed: %v", err)
	}

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	// A missing runner keeps this fixture in-process if a regression reaches
	// terminal startup; the correct explicit-account refusal returns first.
	srv.cfg.RunnerBinPath = filepath.Join(tempBase, "missing-cuan-runner")
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc
	projID := "proj_explicit_unavailable_brain"
	if err := projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "Explicit Brain Selection",
		LocalPath: tempBase,
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	// Leave one healthy Gemini account in the project pool. The pool may also
	// contain OpenRouter in production, but an explicit missing selection must
	// never silently fall through to any unrelated brain.
	backup, err := agent.CreateProviderAccount(owner.ID, "healthy pool fallback")
	if err != nil {
		t.Fatalf("CreateProviderAccount failed: %v", err)
	}
	backupHome, err := agent.ProviderAccountHome(owner.ID, backup.ID)
	if err != nil {
		t.Fatalf("ProviderAccountHome failed: %v", err)
	}
	if err := os.MkdirAll(agent.AntigravityConfigDirPath(backupHome), 0700); err != nil {
		t.Fatalf("create Gemini account directory: %v", err)
	}
	if err := os.WriteFile(agent.AntigravityCredentialsFilePath(backupHome), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600); err != nil {
		t.Fatalf("write Gemini account credentials: %v", err)
	}
	accountFile := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", backup.ID, "account.json")
	accountData, err := os.ReadFile(accountFile)
	if err != nil {
		t.Fatalf("read Gemini account metadata: %v", err)
	}
	var metadata map[string]any
	if err := json.Unmarshal(accountData, &metadata); err != nil {
		t.Fatalf("decode Gemini account metadata: %v", err)
	}
	metadata["state"] = "unknown"
	metadata["model_id"] = "gemini-1.5-flash"
	accountData, err = json.Marshal(metadata)
	if err != nil {
		t.Fatalf("encode Gemini account metadata: %v", err)
	}
	if err := os.WriteFile(accountFile, accountData, 0600); err != nil {
		t.Fatalf("update Gemini account metadata: %v", err)
	}
	backup, err = agent.GetProviderAccount(owner.ID, backup.ID)
	if err != nil {
		t.Fatalf("GetProviderAccount failed: %v", err)
	}
	_, pooled, release, err := agent.LeaseHealthyBrainForProjectWithOffset(owner.ID, projID, 0, nil)
	if err != nil || pooled == nil || pooled.ID != backup.ID {
		if release != nil {
			release()
		}
		t.Fatalf("fixture did not expose the healthy Gemini account as the available pool fallback: brain=%v err=%v", pooled, err)
	}
	release()
	existingSession, err := srv.terminalManager.GetOrCreateProjectSession(context.Background(), projID, tempBase, "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("create existing Project Terminal session: %v", err)
	}
	srv.recordProjectTerminalBrain(projID, backup, backup.ModelID)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/terminal?account_id=acct_missing_explicit_selection", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("explicit unavailable account should return 409 instead of silently using %s; got %d: %s", backup.Provider, rec.Code, rec.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode provider-capacity response: %v", err)
	}
	if response["code"] != "provider_capacity" {
		t.Fatalf("unexpected unavailable-account response: %+v", response)
	}
	if current, ok := srv.terminalManager.GetProjectSession(projID); !ok || current == nil || current.ID() != existingSession.ID() || current.IsClosed() {
		t.Fatal("the live Project Terminal session was replaced before the requested account was verified")
	}
	if active := srv.activeProjectTerminalBrain(projID); active == nil || active.AccountID != backup.ID {
		t.Fatalf("refusing the unavailable selection changed the active brain: %+v", active)
	}
}

func TestProjectTerminal_DedicatedTaskWebSocketAutoRoute(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := fmt.Sprintf("proj_auto_route_%d", time.Now().UnixNano())
	_ = terminal.TerminateProjectWorker(projID)
	defer terminal.TerminateProjectWorker(projID)

	_ = projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "AutoRoute Project",
		LocalPath: tempBase,
	})

	// Create task directly in task store without starting any runner
	createdTask, err := srv.taskSvc.CreateTask(context.Background(), "owner", task.CreateTaskRequest{
		Title:        "Terminal · AutoRoute Project",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		Instructions: "Interactive terminal session",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// Connect to /api/v1/tasks/{id}/terminal
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/tasks/" + createdTask.ID + "/terminal"

	dialer := websocket.DefaultDialer
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)

	conn, resp, err := dialer.Dial(wsURL, headers)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("dial project terminal ws via task route failed: %v, status: %d, body: %s", err, resp.StatusCode, string(body))
		}
		t.Fatalf("dial project terminal ws via task route failed: %v", err)
	}
	defer conn.Close()

	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got %d", resp.StatusCode)
	}

	// Send binary command: 0x00 echo 'PROJECT_TERMINAL_AUTO_ROUTE_OK'\n
	cmd := append([]byte{0x00}, []byte("echo 'PROJECT_TERMINAL_AUTO_ROUTE_OK'\n")...)
	if err := conn.WriteMessage(websocket.BinaryMessage, cmd); err != nil {
		t.Fatalf("write command failed: %v", err)
	}

	found := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		_, payload, err := conn.ReadMessage()
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			break
		}
		if strings.Contains(string(payload), "PROJECT_TERMINAL_AUTO_ROUTE_OK") {
			found = true
			break
		}
	}

	if !found {
		t.Fatal("expected PROJECT_TERMINAL_AUTO_ROUTE_OK in output stream")
	}

	// Opening a terminal activates the workspace, but it is not work: an attempt
	// is only created by an explicit launch that owns a process. Attaching used
	// to fabricate a "running" attempt with no process behind it, so the board
	// reported progress that never happened.
	detail, err := srv.taskSvc.GetTaskDetail(context.Background(), createdTask.ID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}
	if detail.Status != task.TaskStatusDoing {
		t.Fatalf("expected task status doing, got %s", detail.Status)
	}
	if detail.LatestAttempt != nil {
		t.Fatalf("a viewer attach must not create an attempt, got %v", detail.LatestAttempt)
	}
	if len(detail.Attempts) != 0 {
		t.Fatalf("a viewer attach must not create attempts, got %d", len(detail.Attempts))
	}
}

func TestProjectTerminal_DedicatedTaskDoneAutoReopensOnWebSocketConnect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := fmt.Sprintf("proj_reopen_%d", time.Now().UnixNano())
	_ = terminal.TerminateProjectWorker(projID)
	defer terminal.TerminateProjectWorker(projID)

	_ = projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "Reopen Project",
		LocalPath: tempBase,
	})

	// Create task directly in task store
	createdTask, err := srv.taskSvc.CreateTask(context.Background(), "owner", task.CreateTaskRequest{
		Title:        "Terminal · Reopen Project",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		Instructions: "Interactive terminal session",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Mark task as DONE in store (simulating an exit code 0 or completed command attempt)
	tObj, err := srv.taskSvc.Store().GetTask(context.Background(), createdTask.ID)
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	tObj.Status = task.TaskStatusDone
	if err := srv.taskSvc.Store().UpdateTask(context.Background(), tObj); err != nil {
		t.Fatalf("failed to mark task done in store: %v", err)
	}

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// Connect to /api/v1/tasks/{id}/terminal
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/tasks/" + createdTask.ID + "/terminal"

	dialer := websocket.DefaultDialer
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)

	conn, resp, err := dialer.Dial(wsURL, headers)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("dial project terminal ws on done task failed: %v, status: %d, body: %s", err, resp.StatusCode, string(body))
		}
		t.Fatalf("dial project terminal ws on done task failed: %v", err)
	}
	defer conn.Close()

	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got %d", resp.StatusCode)
	}

	// Verify task detail status was auto-reactivated to doing
	detail, err := srv.taskSvc.GetTaskDetail(context.Background(), createdTask.ID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}
	if detail.Status != task.TaskStatusDoing {
		t.Fatalf("expected task status doing, got %s", detail.Status)
	}
}

func TestProjectTerminal_DedicatedTaskBrainTargetedLaunch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)

	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("failed to validate token: %v", err)
	}

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := fmt.Sprintf("proj_brain_launch_%d", time.Now().UnixNano())
	_ = terminal.TerminateProjectWorker(projID)
	defer terminal.TerminateProjectWorker(projID)

	_ = projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "Brain Launch Project",
		LocalPath: tempBase,
	})

	// Configure a test provider account
	acct, err := agent.CreateProviderAccount(owner.ID, "Google Antigravity Brain")
	if err != nil {
		t.Fatalf("CreateProviderAccount failed: %v", err)
	}
	home, _ := agent.ProviderAccountHome(owner.ID, acct.ID)
	_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
	_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600)

	// Create task directly in task store
	createdTask, err := srv.taskSvc.CreateTask(context.Background(), owner.ID, task.CreateTaskRequest{
		Title:        "Terminal · Google Antigravity Brain",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		Instructions: "Interactive AI Brain terminal session",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// Launch via POST /api/v1/tasks/{id}/run-agent with account_id and runner_id=local_terminal
	runPayload := map[string]any{
		"request_id": "80000000-0000-4000-8000-000000000001",
		"runner_id":  "local_terminal",
		"account_id": acct.ID,
	}
	bodyBytes, _ := json.Marshal(runPayload)

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/tasks/"+createdTask.ID+"/run-agent", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("run-agent request failed: %v", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", resp.StatusCode, string(respBody))
	}

	var res map[string]any
	if err := json.Unmarshal(respBody, &res); err != nil {
		t.Fatalf("failed to unmarshal run-agent response: %v", err)
	}

	if res["status"] != "running" {
		t.Fatalf("expected status 'running', got %v", res["status"])
	}
}

func TestProjectTerminal_AgentReportDoesNotCloseInteractiveSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, _ := setupTestChatServer(t)

	// Create project in store
	projID := "proj_term_persistent_test"
	err := srv.projectSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "Persistent Project",
		LocalPath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("failed to create project: %v", err)
	}

	// Create task directly in task store
	createdTask, err := srv.taskSvc.CreateTask(context.Background(), "owner", task.CreateTaskRequest{
		Title:        "Terminal · Persistent Project",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		Instructions: "Interactive terminal session",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Set task status to doing
	doing := task.TaskStatusDoing
	_, err = srv.taskSvc.UpdateTask(context.Background(), createdTask.ID, "owner", task.UpdateTaskRequest{
		Status: &doing,
	})
	if err != nil {
		t.Fatalf("failed to set task status to doing: %v", err)
	}

	// Create attempt
	att, err := srv.taskSvc.CreateAttempt(context.Background(), createdTask.ID, "runner", task.CreateAttemptRequest{
		RunnerID:  "local_terminal",
		AgentName: "agent_cuan",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	// Start attempt
	_, err = srv.taskSvc.UpdateAttemptStatus(context.Background(), att.ID, "runner", task.UpdateAttemptRequest{
		Status: task.AttemptStatusRunning,
	})
	if err != nil {
		t.Fatalf("failed to set attempt running: %v", err)
	}

	// Issue task agent grant
	_, _, agentToken, cleanup, err := srv.issueTaskAgent(context.Background(), createdTask.ID, att.ID, "agent_cuan")
	if err != nil {
		t.Fatalf("issueTaskAgent failed: %v", err)
	}
	defer cleanup()

	// Submit an agent report with state "done"
	payload, _ := json.Marshal(map[string]any{
		"state":         "done",
		"summary":       "Finished inspection turn",
		"complete_note": "Observed live health and state",
		"dod_checklist": []map[string]any{
			{"text": "Verify the result", "completed": true, "evidence": "Live output verified"},
		},
	})
	req := httptest.NewRequest("POST", "/api/v1/task-agent/"+createdTask.ID, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+agentToken)
	w := httptest.NewRecorder()
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("agent report failed with code %d: %s", w.Code, w.Body.String())
	}

	// ReconcileLocalTask should NOT change task status to done
	err = srv.taskSvc.ReconcileLocalTask(context.Background(), createdTask.ID, att.ID)
	if err != nil {
		t.Fatalf("ReconcileLocalTask failed: %v", err)
	}

	detail, err := srv.taskSvc.GetTaskDetail(context.Background(), createdTask.ID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}

	if detail.Status == task.TaskStatusDone {
		t.Fatalf("expected dedicated terminal task status to remain active (not 'done'), got %s", detail.Status)
	}
}

func TestProjectTerminalGitCredentialsEndpoint(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	ctx := context.Background()

	// Seed shared repository token resolver on projectSvc
	srv.projectSvc.SetSharedRepositoryAccess(func(context.Context) (string, error) {
		return "ghp_live_owner_token_123", nil
	})
	projID := "proj_terminal_git_creds"
	if err := srv.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:            projID,
		Name:          "Terminal Git Creds Test",
		LocalPath:     t.TempDir(),
		RepoURL:       "https://github.com/example/repo",
		DefaultBranch: "dev",
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	env := srv.projectTerminalGitEnv(nil, projID, "owner_1")
	var askpassToken string
	for _, entry := range env {
		if strings.HasPrefix(entry, "CUAN_GIT_ASKPASS_TOKEN=") {
			askpassToken = strings.TrimPrefix(entry, "CUAN_GIT_ASKPASS_TOKEN=")
		}
		if strings.Contains(entry, "ghp_live_owner_token_123") {
			t.Fatalf("raw GitHub token must never appear in terminal env: %s", entry)
		}
	}
	if askpassToken == "" {
		t.Fatalf("expected CUAN_GIT_ASKPASS_TOKEN in projectTerminalGitEnv, got %v", env)
	}

	// 1. Valid scoped token returns the repository token
	req := httptest.NewRequest("GET", "/api/v1/projects/"+projID+"/terminal/git-credentials", nil)
	req.Header.Set("Authorization", "Bearer "+askpassToken)
	w := httptest.NewRecorder()
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Token != "ghp_live_owner_token_123" {
		t.Fatalf("unexpected credential response: %+v err=%v", resp, err)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}

	// 2. Wrong project ID must be rejected
	reqWrongProj := httptest.NewRequest("GET", "/api/v1/projects/other-proj/terminal/git-credentials", nil)
	reqWrongProj.Header.Set("Authorization", "Bearer "+askpassToken)
	wWrong := httptest.NewRecorder()
	srv.Router().ServeHTTP(wWrong, reqWrongProj)
	if wWrong.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for mismatched project, got %d", wWrong.Code)
	}

	// 3. Missing or tampered token must be rejected
	reqBad := httptest.NewRequest("GET", "/api/v1/projects/"+projID+"/terminal/git-credentials", nil)
	reqBad.Header.Set("Authorization", "Bearer tampered.token")
	wBad := httptest.NewRecorder()
	srv.Router().ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for tampered token, got %d", wBad.Code)
	}
}

func TestProjectTerminalFileUploadResolvesProjectWorkspace(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	ctx := context.Background()
	localRepo := t.TempDir()
	projID := "proj_terminal_upload_ws"
	if err := srv.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        projID,
		Name:      "Terminal Upload Test",
		LocalPath: localRepo,
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	taskID, workDir, err := srv.resolveTaskExecutionWorkspace(ctx, terminal.ProjectSessionKey(projID))
	if err != nil {
		t.Fatalf("resolveTaskExecutionWorkspace failed: %v", err)
	}
	if taskID != terminal.ProjectSessionKey(projID) {
		t.Fatalf("unexpected taskID: %s", taskID)
	}
	expectedDir, _ := srv.projectSvc.ProjectTerminalWorkspace(ctx, projID, &project.ProjectResponse{ID: projID, LocalPath: localRepo})
	if expectedDir == "" {
		expectedDir = localRepo
	}
	if workDir != expectedDir {
		t.Fatalf("expected ProjectTerminalWorkspace %q, got %q", expectedDir, workDir)
	}
}

func TestCancelTaskDoesNotKillProjectTerminal(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()
	projID := "proj_keep_terminal_alive"
	if err := srv.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        projID,
		Name:      "Keep Terminal Alive",
		LocalPath: t.TempDir(),
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	// Simulate an active in-process project terminal session
	sess, err := srv.terminalManager.GetOrCreateProjectSession(ctx, projID, t.TempDir(), "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("GetOrCreateProjectSession failed: %v", err)
	}
	defer srv.terminalManager.CloseProjectSession(projID)

	createdTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    projID,
		Title:        "Unrelated task to cancel",
		Instructions: "echo hi",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "att_cancel_keep_proj_term",
		TaskID:        createdTask.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusRunning,
		CreatedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("CreateAttempt failed: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/v1/tasks/"+createdTask.ID+"/cancel", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("cancel task failed with %d: %s", w.Code, w.Body.String())
	}

	reqClose := httptest.NewRequest("DELETE", "/api/v1/tasks/"+createdTask.ID+"/terminal", nil)
	reqClose.Header.Set("Authorization", "Bearer "+token)
	wClose := httptest.NewRecorder()
	srv.Router().ServeHTTP(wClose, reqClose)
	if wClose.Code != http.StatusOK {
		t.Fatalf("close task terminal failed with %d: %s", wClose.Code, wClose.Body.String())
	}

	got, ok := srv.terminalManager.GetProjectSession(projID)
	if !ok || got == nil || got.ID() != sess.ID() || got.IsClosed() {
		t.Fatalf("cancelling a task must NOT kill the interactive Project Terminal session")
	}
}

func TestTaskDoneAndRunnerCompleteDoNotKillProjectTerminal(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()
	projID := "proj_keep_terminal_on_done"
	if err := srv.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        projID,
		Name:      "Keep Terminal On Done",
		LocalPath: t.TempDir(),
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	// Simulate an active in-process project terminal session
	sess, err := srv.terminalManager.GetOrCreateProjectSession(ctx, projID, t.TempDir(), "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("GetOrCreateProjectSession failed: %v", err)
	}
	defer srv.terminalManager.CloseProjectSession(projID)

	// 1. Mark a normal task as done via PATCH /api/v1/tasks/{id}
	doneTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    projID,
		Title:        "Normal task marked done",
		Instructions: "echo done",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	doing := task.TaskStatusDoing
	if _, err := srv.taskSvc.UpdateTask(ctx, doneTask.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatalf("UpdateTask doing failed: %v", err)
	}

	reqReview := httptest.NewRequest("PATCH", "/api/v1/tasks/"+doneTask.ID, strings.NewReader(`{"status":"review"}`))
	reqReview.Header.Set("Authorization", "Bearer "+token)
	reqReview.Header.Set("Content-Type", "application/json")
	wReview := httptest.NewRecorder()
	srv.Router().ServeHTTP(wReview, reqReview)
	if wReview.Code != http.StatusOK {
		t.Fatalf("PATCH task review failed with %d: %s", wReview.Code, wReview.Body.String())
	}

	gotReview, okReview := srv.terminalManager.GetProjectSession(projID)
	if !okReview || gotReview == nil || gotReview.ID() != sess.ID() || gotReview.IsClosed() {
		t.Fatalf("moving a task to review must NOT kill the interactive Project Terminal session")
	}

	reqDone := httptest.NewRequest("PATCH", "/api/v1/tasks/"+doneTask.ID, strings.NewReader(`{"status":"done","complete_note":"Verified and done","summary":"Task completed"}`))
	reqDone.Header.Set("Authorization", "Bearer "+token)
	reqDone.Header.Set("Content-Type", "application/json")
	wDone := httptest.NewRecorder()
	srv.Router().ServeHTTP(wDone, reqDone)
	if wDone.Code != http.StatusOK {
		t.Fatalf("PATCH task done failed with %d: %s", wDone.Code, wDone.Body.String())
	}

	got, ok := srv.terminalManager.GetProjectSession(projID)
	if !ok || got == nil || got.ID() != sess.ID() || got.IsClosed() {
		t.Fatalf("marking a task done must NOT kill the interactive Project Terminal session")
	}

	// 2. Complete a runner attempt via POST /api/v1/runners/attempts/{id}/complete
	runnerTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    projID,
		Title:        "Runner task completed",
		Instructions: "echo complete",
	})
	if err != nil {
		t.Fatalf("CreateTask runnerTask failed: %v", err)
	}
	if _, err := srv.taskSvc.UpdateTask(ctx, runnerTask.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatalf("UpdateTask doing failed: %v", err)
	}
	att := &task.TaskAttempt{
		ID:            "att_complete_keep_proj_term",
		TaskID:        runnerTask.ID,
		RunnerID:      "cuan-runner",
		AttemptNumber: 1,
		Status:        task.AttemptStatusRunning,
		CreatedAt:     time.Now().UTC(),
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatalf("CreateAttempt failed: %v", err)
	}

	reqComplete := httptest.NewRequest("POST", "/api/v1/runner/attempts/"+att.ID+"/complete", strings.NewReader(`{"runner_id":"cuan-runner","status":"succeeded","exit_code":0,"summary":"All done"}`))
	reqComplete.Header.Set("Authorization", "Bearer "+token)
	reqComplete.Header.Set("Content-Type", "application/json")
	wComplete := httptest.NewRecorder()
	srv.Router().ServeHTTP(wComplete, reqComplete)
	if wComplete.Code != http.StatusOK {
		t.Fatalf("runner complete failed with %d: %s", wComplete.Code, wComplete.Body.String())
	}

	got2, ok2 := srv.terminalManager.GetProjectSession(projID)
	if !ok2 || got2 == nil || got2.ID() != sess.ID() || got2.IsClosed() {
		t.Fatalf("completing a runner attempt must NOT kill the interactive Project Terminal session")
	}
}

func TestZombieReaper_NormalTaskDoesNotAliasOrKillProjectTerminal(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()
	projID := "proj_no_alias_leak"
	if err := srv.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        projID,
		Name:      "No Alias Leak",
		LocalPath: t.TempDir(),
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	sess, err := srv.terminalManager.GetOrCreateProjectSession(ctx, projID, t.TempDir(), "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("GetOrCreateProjectSession failed: %v", err)
	}
	defer srv.terminalManager.CloseProjectSession(projID)

	normalTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    projID,
		Title:        "Normal background task",
		Instructions: "echo work",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}

	if srv.isTaskActiveOnHost(normalTask.ID) {
		t.Fatalf("isTaskActiveOnHost must return false for a normal task with no active runner session even when project terminal is open")
	}

	_ = srv.terminalManager.CloseSession(normalTask.ID)

	got, ok := srv.terminalManager.GetProjectSession(projID)
	if !ok || got == nil || got.ID() != sess.ID() || got.IsClosed() {
		t.Fatalf("CloseSession on a normal task must NOT kill the interactive Project Terminal session")
	}
}

func TestCancelDedicatedProjectTerminalTask_ResetsSessionAndRotatesBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("ValidateToken failed: %v", err)
	}

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := "proj_cancel_reset_rotate"
	if err := projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "Cancel Reset Rotate",
		LocalPath: tempBase,
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	makeBrain := func(label, model string) *agent.ProviderAccount {
		t.Helper()
		p, err := agent.CreateProviderAccount(owner.ID, label)
		if err != nil {
			t.Fatalf("CreateProviderAccount failed: %v", err)
		}
		home, _ := agent.ProviderAccountHome(owner.ID, p.ID)
		_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
		_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600)
		file := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
		if data, err := os.ReadFile(file); err == nil {
			var meta map[string]interface{}
			if json.Unmarshal(data, &meta) == nil {
				meta["state"] = "unknown"
				meta["model_id"] = model
				if updated, mErr := json.Marshal(meta); mErr == nil {
					_ = os.WriteFile(file, updated, 0600)
				}
			}
		}
		p, _ = agent.GetProviderAccount(owner.ID, p.ID)
		return p
	}

	acct1 := makeBrain("brain-alpha", "gemini-1.5-pro")
	acct2 := makeBrain("brain-beta", "gemini-1.5-flash")

	// Start an active session and record acct1 as active brain
	sess1, err := srv.terminalManager.GetOrCreateProjectSession(context.Background(), projID, tempBase, "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("GetOrCreateProjectSession failed: %v", err)
	}
	defer func() { _ = srv.terminalManager.CloseAll() }()
	srv.recordProjectTerminalBrain(projID, acct1, acct1.ModelID)

	// Status endpoint must report active session + active brain
	statusReq := httptest.NewRequest("GET", "/api/v1/projects/"+projID+"/terminal/status", nil)
	statusReq.Header.Set("Authorization", "Bearer "+token)
	statusW := httptest.NewRecorder()
	srv.Router().ServeHTTP(statusW, statusReq)
	if statusW.Code != http.StatusOK {
		t.Fatalf("expected 200 from terminal status, got %d: %s", statusW.Code, statusW.Body.String())
	}
	var statusBody struct {
		Session struct {
			Active bool `json:"active"`
		} `json:"session"`
		Brain struct {
			AccountID    string `json:"account_id"`
			AccountLabel string `json:"account_label"`
			ModelID      string `json:"model_id"`
		} `json:"brain"`
	}
	if err := json.Unmarshal(statusW.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("decode status failed: %v", err)
	}
	if !statusBody.Session.Active || statusBody.Brain.AccountID != acct1.ID || statusBody.Brain.AccountLabel != "brain-alpha" {
		t.Fatalf("unexpected status response: %+v", statusBody)
	}

	// Create dedicated terminal task and cancel it
	termTask, err := srv.taskSvc.CreateTask(context.Background(), owner.ID, task.CreateTaskRequest{
		ProjectID:    projID,
		Title:        "Terminal · Cancel Reset Rotate",
		Instructions: "Interactive terminal",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	att, err := srv.taskSvc.CreateAttempt(context.Background(), termTask.ID, "owner", task.CreateAttemptRequest{
		RunnerID: "local_terminal",
	})
	if err != nil {
		t.Fatalf("CreateAttempt failed: %v", err)
	}
	_, _ = srv.taskSvc.UpdateAttemptStatus(context.Background(), att.ID, "runner", task.UpdateAttemptRequest{
		Status: task.AttemptStatusRunning,
	})

	cancelReq := httptest.NewRequest("POST", "/api/v1/tasks/"+termTask.ID+"/cancel", nil)
	cancelReq.Header.Set("Authorization", "Bearer "+token)
	cancelW := httptest.NewRecorder()
	srv.Router().ServeHTTP(cancelW, cancelReq)
	if cancelW.Code != http.StatusOK {
		t.Fatalf("cancel failed with %d: %s", cancelW.Code, cancelW.Body.String())
	}

	// Verify old session was terminated and removed
	if !sess1.IsClosed() {
		t.Fatal("cancelling a dedicated project terminal task MUST close the active project terminal session")
	}
	if _, ok := srv.terminalManager.GetProjectSession(projID); ok {
		t.Fatal("cancelling a dedicated project terminal task MUST remove the project session from manager")
	}

	// Verify next brain selection rotates away from acct1 to acct2
	pref, lastStopped, offset := srv.consumeProjectTerminalPreference(projID)
	if pref != "" || lastStopped != acct1.ID {
		t.Fatalf("expected lastStopped=%s, got pref=%q lastStopped=%q", acct1.ID, pref, lastStopped)
	}
	_, nextBrain, rel, err := agent.LeaseHealthyBrainForProjectWithOffset(owner.ID, projID, offset, map[string]bool{lastStopped: true})
	if err != nil || nextBrain == nil {
		t.Fatalf("expected healthy fallback brain, got err=%v", err)
	}
	rel()
	if nextBrain.ID != acct2.ID {
		t.Fatalf("expected rotated brain %s after stop, got %s", acct2.ID, nextBrain.ID)
	}
}

// Reopening a dedicated terminal must never fabricate work. Every reconnect used
// to create (or revive) a "running" attempt with no process behind it, inflating
// the board and renewing a lease for a run that did not exist.
func TestProjectTerminal_RepeatedAttachCreatesNoAttempts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projSvc := project.NewService(project.NewMemoryStore(), nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := fmt.Sprintf("proj_no_fabrication_%d", time.Now().UnixNano())
	_ = terminal.TerminateProjectWorker(projID)
	defer terminal.TerminateProjectWorker(projID)

	if err := projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "No Fabrication Project",
		LocalPath: tempBase,
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	createdTask, err := srv.taskSvc.CreateTask(context.Background(), "owner", task.CreateTaskRequest{
		Title:        "Terminal · No Fabrication",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		Instructions: "Interactive terminal session",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/tasks/" + createdTask.ID + "/terminal"

	openTerminal := func() {
		headers := http.Header{}
		headers.Set("Authorization", "Bearer "+token)
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err != nil {
			if resp != nil {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("dial terminal failed: %v, status: %d, body: %s", err, resp.StatusCode, string(body))
			}
			t.Fatalf("dial terminal failed: %v", err)
		}
		defer conn.Close()

		cmd := append([]byte{0x00}, []byte("echo 'ATTACH_WORKS'\n")...)
		if err := conn.WriteMessage(websocket.BinaryMessage, cmd); err != nil {
			t.Fatalf("write command failed: %v", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			_, payload, err := conn.ReadMessage()
			if err != nil {
				var netErr net.Error
				if errors.As(err, &netErr) && netErr.Timeout() {
					continue
				}
				break
			}
			if strings.Contains(string(payload), "ATTACH_WORKS") {
				return
			}
		}
		t.Fatal("terminal did not echo the command; the PTY must still open on attach")
	}

	openTerminal()
	openTerminal()
	openTerminal()

	detail, err := srv.taskSvc.GetTaskDetail(context.Background(), createdTask.ID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}
	if detail.LatestAttempt != nil {
		t.Fatalf("attach created a fabricated attempt: %v", detail.LatestAttempt)
	}
	if len(detail.Attempts) != 0 {
		t.Fatalf("attach fabricated %d attempts", len(detail.Attempts))
	}
}

func TestBrainTerminal_ArchivedPersonaFallsBackToPublicAssistant(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\nsleep 1\n"), 0700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	projID := "proj_archived_persona_term"
	if err := srv.projectSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "cuan",
		LocalPath: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.agentRepo.GetAgentByID(context.Background(), db.AgentIDCuan); err != nil {
		if err := srv.agentRepo.CreateAgent(context.Background(), &db.Agent{
			ID:       db.AgentIDCuan,
			Name:     "@cuan",
			Harness:  "agy",
			Provider: "agy",
			Enabled:  true,
			Status:   db.AgentStatusActive,
		}); err != nil {
			t.Fatal(err)
		}
	}
	archivedAgent := &db.Agent{
		ID:           "agent_tim5",
		Name:         "@tim5",
		Harness:      "agy",
		Provider:     "agy",
		ConnectionID: "conn_profile_tim5",
		Enabled:      false,
		Status:       db.AgentStatusArchived,
	}
	if err := srv.agentRepo.CreateAgent(context.Background(), archivedAgent); err != nil {
		t.Fatal(err)
	}

	acct, err := agent.CreateProviderAccount(owner.ID, "@tim5")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := agent.ProviderAccountHome(owner.ID, acct.ID)
	_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
	_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600)
	acctPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", acct.ID, "account.json")
	rawAcct, _ := os.ReadFile(acctPath)
	var meta map[string]any
	_ = json.Unmarshal(rawAcct, &meta)
	meta["credentials_present"] = true
	meta["state"] = "verified"
	meta["agent_id"] = "agent_tim5"
	meta["connection_id"] = "conn_profile_tim5"
	updatedAcct, _ := json.Marshal(meta)
	_ = os.WriteFile(acctPath, updatedAcct, 0600)

	createdTask, err := srv.taskSvc.CreateTask(context.Background(), owner.ID, task.CreateTaskRequest{
		Title:         "Terminal · @tim5",
		ProjectID:     projID,
		ProjectIDs:    []string{projID},
		Instructions:  "Interactive terminal session to test and evaluate AI brain: @tim5.",
		AssignedAgent: "agent_tim5",
	})
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()
	bodyBytes, _ := json.Marshal(map[string]any{
		"request_id": "81000000-0000-4000-8000-000000000001",
		"agent_id":   "agent_tim5",
		"account_id": acct.ID,
		"runner_id":  "local_terminal",
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/tasks/"+createdTask.ID+"/run-agent", bytes.NewReader(bodyBytes))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for archived persona brain terminal, got %d: %s", resp.StatusCode, string(respBody))
	}
	_ = srv.terminalManager.CloseSession(createdTask.ID)
}

func TestDedicatedProjectTerminalGrantsOwnerMCPAndKeepsInboxTasksIsolated(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	binDir := t.TempDir()
	fakeCLI := "#!/bin/sh\nwhile read line; do printf '%s\\n' \"$line\"; done\n"
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte(fakeCLI), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	srv, token := setupTestChatServer(t)
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("failed to validate token: %v", err)
	}

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projectStore := project.NewMemoryStore()
	projSvc := project.NewService(projectStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	projID := fmt.Sprintf("proj_cloke_%d", time.Now().UnixNano())
	_ = terminal.TerminateProjectWorker(projID)
	defer terminal.TerminateProjectWorker(projID)
	_ = projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "cloke",
		LocalPath: tempBase,
	})

	acct, err := agent.CreateProviderAccount(owner.ID, "Cloke AGY Brain")
	if err != nil {
		t.Fatalf("CreateProviderAccount failed: %v", err)
	}
	home, _ := agent.ProviderAccountHome(owner.ID, acct.ID)
	_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
	_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600)

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()
	srv.cfg.ServerPort = strings.TrimPrefix(ts.Listener.Addr().String(), "127.0.0.1:")

	// 1. Dedicated project terminal ("Terminal · cloke") launched by Owner via run-agent.
	termTask, err := srv.taskSvc.CreateTask(context.Background(), owner.ID, task.CreateTaskRequest{
		Title:        "Terminal · cloke",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		Instructions: "Interactive terminal workspace session with AI agent for cloke.",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.terminalManager.CloseSession(termTask.ID) })

	launch := func(taskID, reqID string) {
		t.Helper()
		bodyBytes, _ := json.Marshal(map[string]any{
			"request_id": reqID,
			"runner_id":  "local_terminal",
			"account_id": acct.ID,
		})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/tasks/"+taskID+"/run-agent", bytes.NewReader(bodyBytes))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("run-agent failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("run-agent %s failed (%d): %s", taskID, resp.StatusCode, string(body))
		}
	}

	launch(termTask.ID, "91000000-0000-4000-8000-000000000001")

	mcpCfgPath := filepath.Join(home, ".gemini", "antigravity-cli", "mcp_config.json")
	rawCfg, err := os.ReadFile(mcpCfgPath)
	if err != nil {
		t.Fatalf("expected mcp_config.json for dedicated terminal: %v", err)
	}
	var mcpCfg struct {
		MCPServers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(rawCfg, &mcpCfg); err != nil {
		t.Fatal(err)
	}
	termEnv := mcpCfg.MCPServers["cuan-inspect"].Env
	if termEnv["CUAN_TASK_CAPABILITY_FILE"] != "" || termEnv["CUAN_TASK_CAPABILITY_JSON"] != "" {
		t.Fatalf("dedicated Owner terminal must not carry CUAN_TASK_CAPABILITY_*: %+v", termEnv)
	}
	if termEnv["CUAN_AUTH_TOKEN"] == "" || termEnv["CUAN_PROJECT_TERMINAL_ID"] != projID || termEnv["CUAN_PROJECT_TERMINAL_GIT"] != "1" {
		t.Fatalf("dedicated Owner terminal missing full Owner/Git MCP env: %+v", termEnv)
	}
	if validated, vErr := srv.authSvc.ValidateToken(context.Background(), termEnv["CUAN_AUTH_TOKEN"]); vErr != nil || validated == nil || validated.ID != owner.ID {
		t.Fatalf("expected valid ephemeral Owner token in MCP env, got owner=%v err=%v", validated, vErr)
	}

	// Verify actual cuan-inspect MCP tools/list under that exact terminal env exposes Owner & Git tools.
	for _, k := range []string{"CUAN_TASK_CAPABILITY_FILE", "CUAN_TASK_CAPABILITY_JSON"} {
		t.Setenv(k, "")
	}
	for k, v := range termEnv {
		t.Setenv(k, v)
	}
	listResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/list", map[string]any{})
	if err != nil {
		t.Fatalf("tools/list failed: %v", err)
	}
	listJSON := mustMarshalTestJSON(listResp)
	for _, wantTool := range []string{"list_inbox_conversations", "get_inbox_messages", "send_inbox_message", "update_project_deployment_config", "push_project_branch", "create_project_branch"} {
		if !strings.Contains(listJSON, `"`+wantTool+`"`) {
			t.Fatalf("expected Owner terminal tools/list to expose %q; got: %s", wantTool, listJSON)
		}
	}

	// 2. Security boundary: an Inbox-originated task titled "Terminal · Spoof" must stay isolated.
	inboxTask, err := srv.taskSvc.CreateTask(context.Background(), owner.ID, task.CreateTaskRequest{
		Title:        "Terminal · Spoof",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		SourceRoomID: "room_inbox_origin",
		Instructions: "Task delegated from Inbox",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.terminalManager.CloseSession(inboxTask.ID) })

	launch(inboxTask.ID, "91000000-0000-4000-8000-000000000002")

	rawInboxCfg, err := os.ReadFile(mcpCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var inboxMCPCfg struct {
		MCPServers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(rawInboxCfg, &inboxMCPCfg); err != nil {
		t.Fatal(err)
	}
	inboxEnv := inboxMCPCfg.MCPServers["cuan-inspect"].Env
	if inboxEnv["CUAN_TASK_CAPABILITY_FILE"] == "" {
		t.Fatalf("Inbox-originated task must remain bound with CUAN_TASK_CAPABILITY_FILE: %+v", inboxEnv)
	}
	if inboxEnv["CUAN_AUTH_TOKEN"] != "" || inboxEnv["CUAN_PROJECT_TERMINAL_GIT"] != "" {
		t.Fatalf("Inbox-originated task must not receive Owner terminal credentials: %+v", inboxEnv)
	}
}

func TestDedicatedProjectTerminalRunAgent_SurvivesServerRestartAndReattaches(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	binDir := t.TempDir()
	fakeCLI := "#!/bin/sh\necho 'DETACHED_CLI_BOOTED'\nwhile read line; do printf '%s\\n' \"$line\"; done\n"
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte(fakeCLI), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	srv1, token := setupTestChatServer(t)
	owner, err := srv1.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("failed to validate token: %v", err)
	}

	tempBase := t.TempDir()
	srv1.cfg.WorkspacesDir = tempBase
	projSvc := project.NewService(project.NewMemoryStore(), nil, "fixture-secret", tempBase)
	srv1.projectSvc = projSvc

	projID := fmt.Sprintf("proj_restart_survive_%d", time.Now().UnixNano())
	_ = terminal.TerminateProjectWorker(projID)
	defer terminal.TerminateProjectWorker(projID)

	if err := projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:        projID,
		Name:      "Restart Survive Project",
		LocalPath: tempBase,
	}); err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	acct, err := agent.CreateProviderAccount(owner.ID, "Survive AGY Brain")
	if err != nil {
		t.Fatalf("CreateProviderAccount failed: %v", err)
	}
	home, _ := agent.ProviderAccountHome(owner.ID, acct.ID)
	_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
	_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600)

	termTask, err := srv1.taskSvc.CreateTask(context.Background(), owner.ID, task.CreateTaskRequest{
		Title:        "Terminal · Restart Survive",
		ProjectID:    projID,
		ProjectIDs:   []string{projID},
		Instructions: "Interactive terminal workspace session with AI agent for Restart Survive.",
	})
	if err != nil {
		t.Fatal(err)
	}

	ts1 := httptest.NewServer(srv1.Router())
	bodyBytes, _ := json.Marshal(map[string]any{
		"request_id": "92000000-0000-4000-8000-000000000001",
		"runner_id":  "local_terminal",
		"account_id": acct.ID,
	})
	req, _ := http.NewRequest(http.MethodPost, ts1.URL+"/api/v1/tasks/"+termTask.ID+"/run-agent", bytes.NewReader(bodyBytes))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		ts1.Close()
		t.Fatalf("run-agent failed: %v", err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		ts1.Close()
		t.Fatalf("expected 200 OK, got %d: %s", resp.StatusCode, string(respBody))
	}

	var runRes map[string]any
	if err := json.Unmarshal(respBody, &runRes); err != nil {
		ts1.Close()
		t.Fatalf("decode run-agent response failed: %v", err)
	}
	expectedSessionKey := terminal.ProjectSessionKey(projID, termTask.ID)
	if detached, _ := runRes["detached"].(bool); !detached {
		ts1.Close()
		t.Fatalf("expected detached=true for dedicated Owner terminal, got: %s", string(respBody))
	}
	if runRes["session_id"] != expectedSessionKey {
		ts1.Close()
		t.Fatalf("expected session_id %q, got %v", expectedSessionKey, runRes["session_id"])
	}
	if active := srv1.terminalManager.ActiveSessions(); len(active) != 0 {
		ts1.Close()
		t.Fatalf("expected no in-process session in server terminalManager, got %d", len(active))
	}
	if !terminal.ProjectSocketExists(projID, termTask.ID) {
		ts1.Close()
		t.Fatalf("expected detached project socket %q to exist", expectedSessionKey)
	}

	// Simulate cuan-server graceful shutdown during deploy (calls CloseAll on in-memory sessions).
	srv1.PrepareGracefulShutdown(0)
	ts1.Close()

	if !terminal.ProjectSocketExists(projID, termTask.ID) {
		t.Fatalf("detached project terminal socket %q was killed during server shutdown", expectedSessionKey)
	}

	// Boot a fresh Server instance (post-deploy cuan-server with empty in-memory terminalManager).
	srv2 := NewServer(srv1.cfg, nil, srv1.authSvc)
	srv2.projectSvc = srv1.projectSvc
	srv2.taskSvc = srv1.taskSvc
	srv2.agentRepo = srv1.agentRepo
	srv2.SetProjectStudioRepository(srv1.projectStudioRepo)
	defer func() { _ = srv2.terminalManager.CloseSession(termTask.ID) }()

	if !srv2.isTaskActiveOnHost(termTask.ID) {
		t.Fatalf("expected restarted server to recognize active detached terminal via persisted alias + live socket")
	}
	srv2.taskSvc.SetLocalAttemptActiveChecker(srv2.isTaskActiveOnHost)
	if err := srv2.taskSvc.RecoverStartupLocalAttempts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := srv2.ReconcileZombies(context.Background()); err != nil {
		t.Fatal(err)
	}
	activeTask, err := srv2.taskSvc.GetTaskDetail(context.Background(), termTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if activeTask.Status != task.TaskStatusDoing || activeTask.LatestAttempt.Status != task.AttemptStatusRunning ||
		activeTask.LatestAttempt.LeaseExpiresAt == nil || !activeTask.LatestAttempt.LeaseExpiresAt.After(time.Now()) {
		t.Fatalf("restart did not preserve the task and its running attempt: status=%s attempt=%+v", activeTask.Status, activeTask.LatestAttempt)
	}
	if srv2.projectTerminalBelongsToAnotherBrain(expectedSessionKey, acct.ID) {
		t.Fatalf("expected restarted server to prove brain ownership from worker metadata on disk")
	}

	ts2 := httptest.NewServer(srv2.Router())
	defer ts2.Close()

	// Re-calling run-agent while the detached worker is alive must not overwrite it.
	dupBody, _ := json.Marshal(map[string]any{
		"request_id": "92000000-0000-4000-8000-000000000002",
		"runner_id":  "local_terminal",
		"account_id": acct.ID,
	})
	dupReq, _ := http.NewRequest(http.MethodPost, ts2.URL+"/api/v1/tasks/"+termTask.ID+"/run-agent", bytes.NewReader(dupBody))
	dupReq.Header.Set("Authorization", "Bearer "+token)
	dupReq.Header.Set("Content-Type", "application/json")
	dupResp, err := http.DefaultClient.Do(dupReq)
	if err != nil {
		t.Fatalf("duplicate run-agent request failed: %v", err)
	}
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when detached session is already live, got %d", dupResp.StatusCode)
	}

	// Attach over WebSocket on the restarted server and prove the surviving worker still answers.
	wsURL := "ws" + strings.TrimPrefix(ts2.URL, "http") + "/api/v1/tasks/" + termTask.ID + "/terminal?account_id=" + acct.ID
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	conn, wsResp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		if wsResp != nil {
			b, _ := io.ReadAll(wsResp.Body)
			t.Fatalf("ws dial after restart failed: %v (status %d): %s", err, wsResp.StatusCode, string(b))
		}
		t.Fatalf("ws dial after restart failed: %v", err)
	}
	defer conn.Close()

	cmd := append([]byte{0x00}, []byte("SURVIVED_DEPLOY_TOKEN\n")...)
	if err := conn.WriteMessage(websocket.BinaryMessage, cmd); err != nil {
		t.Fatalf("ws write failed: %v", err)
	}

	var captured strings.Builder
	deadline := time.Now().Add(5 * time.Second)
	foundBoot := false
	foundEcho := false
	for time.Now().Before(deadline) && (!foundBoot || !foundEcho) {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		_, msg, rErr := conn.ReadMessage()
		if rErr != nil {
			var netErr net.Error
			if errors.As(rErr, &netErr) && netErr.Timeout() {
				continue
			}
			break
		}
		captured.Write(msg)
		text := captured.String()
		if strings.Contains(text, "DETACHED_CLI_BOOTED") {
			foundBoot = true
		}
		if strings.Contains(text, "SURVIVED_DEPLOY_TOKEN") {
			foundEcho = true
		}
	}
	if !foundBoot || !foundEcho {
		t.Fatalf("expected surviving detached worker scrollback + live echo after restart; got: %q", captured.String())
	}

	// Explicit CloseSession on the dedicated task stops the scoped detached worker.
	if err := srv2.terminalManager.CloseSession(termTask.ID); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	if terminal.ProjectSocketExists(projID, termTask.ID) {
		t.Fatalf("expected CloseSession to terminate task-scoped detached worker socket %q", expectedSessionKey)
	}
}
