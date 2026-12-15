package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/terminal"
)

// The handoff summary is assembled by the server from material it already
// holds (retained attempt log, git status, task instructions) because the
// outgoing brain is typically at ~1% quota and cannot be asked to summarize
// itself. These tests pin the rendered sections and the store semantics the
// two spawn paths rely on.
func TestBuildBrainHandoffSummaryText(t *testing.T) {
	summary := buildBrainHandoffSummaryText(brainHandoffInputs{
		previousLabel:     "Codex Personal",
		previousModel:     "gpt-6.2-sol",
		taskTitle:         "Perbaiki checkout",
		taskInstructions:  strings.Repeat("instruksi ", 200),
		branch:            "feature/checkout",
		gitStatusLines:    []string{" M web/src/App.tsx", "?? catatan.txt"},
		recentCommits:     "abc1234 fix: cart",
		sessionLogExcerpt: "baris log terakhir",
	})
	for _, want := range []string{
		"[Handoff sesi terminal Cuan]",
		"Codex Personal · gpt-6.2-sol",
		"Perbaiki checkout",
		"Branch: feature/checkout",
		"Commit terakhir:",
		" M web/src/App.tsx",
		"baris log terakhir",
		"bukan ingatan penuh",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, strings.Repeat("instruksi ", 100)) {
		t.Fatal("task instructions were not truncated")
	}

	clean := buildBrainHandoffSummaryText(brainHandoffInputs{})
	if !strings.Contains(clean, "Status: bersih") {
		t.Fatalf("empty git status must read as clean:\n%s", clean)
	}
}

func TestBrainHandoffStorePeekTakeClear(t *testing.T) {
	srv := &Server{}
	key := terminal.ProjectSessionKey("proj1", "task1")
	if got := srv.peekBrainHandoff(key); got != "" {
		t.Fatalf("empty store peeked %q", got)
	}
	srv.storeBrainHandoff(key, "ringkasan")
	if got := srv.peekBrainHandoff(key); got != "ringkasan" {
		t.Fatalf("peek = %q", got)
	}
	if got := srv.takeBrainHandoff(key); got != "ringkasan" {
		t.Fatalf("take = %q", got)
	}
	if got := srv.takeBrainHandoff(key); got != "" {
		t.Fatalf("second take = %q, want consumed", got)
	}
	srv.storeBrainHandoff(key, "kedua")
	srv.clearBrainHandoff(key)
	if got := srv.peekBrainHandoff(key); got != "" {
		t.Fatalf("after clear peek = %q", got)
	}
}

// Production scenario (2026-12-14): Owner at 1% quota on the active brain
// picks another brain from the terminal header and expects the new session
// to continue in the same workdir with context. Rotate must park the
// assembled summary under the session key the next spawn consumes.
func TestRotateBrainWithHandoffStoresSummary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("validate token: %v", err)
	}

	tempBase := t.TempDir()
	srv.cfg.WorkspacesDir = tempBase
	projSvc := project.NewService(project.NewMemoryStore(), nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc
	projID := "proj_handoff_drill"
	if err := projSvc.Store().CreateProject(context.Background(), &project.Project{ID: projID, Name: "Handoff Project", LocalPath: tempBase}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	makeBrain := func(label string) *agent.ProviderAccount {
		t.Helper()
		p, err := agent.CreateProviderAccount(owner.ID, label)
		if err != nil {
			t.Fatalf("CreateProviderAccount: %v", err)
		}
		home, _ := agent.ProviderAccountHome(owner.ID, p.ID)
		_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
		_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-valid-test-token"}`), 0600)
		file := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
		data, err := os.ReadFile(file)
		if err == nil {
			var meta map[string]interface{}
			if json.Unmarshal(data, &meta) == nil {
				meta["state"] = "unknown"
				updated, _ := json.Marshal(meta)
				_ = os.WriteFile(file, updated, 0600)
			}
		}
		p, _ = agent.GetProviderAccount(owner.ID, p.ID)
		return p
	}
	target := makeBrain("backup-healthy")

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	reqBody := strings.NewReader(`{"account_id":"` + target.ID + `","handoff":true,"task_id":""}`)
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/projects/"+projID+"/terminal/rotate-brain", reqBody)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("rotate request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var rotated struct {
		Status    string `json:"status"`
		AccountID string `json:"account_id"`
		Handoff   bool   `json:"handoff"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rotated); err != nil {
		t.Fatalf("decode rotate response: %v", err)
	}
	if rotated.Status != "rotated" || rotated.AccountID != target.ID || !rotated.Handoff {
		t.Fatalf("unexpected rotate response: %+v", rotated)
	}

	key := terminal.ProjectSessionKey(projID)
	summary := srv.peekBrainHandoff(key)
	if !strings.Contains(summary, "[Handoff sesi terminal Cuan]") {
		t.Fatalf("parked summary missing handoff header: %q", summary)
	}
	if got := srv.takeBrainHandoff(key); got != summary {
		t.Fatalf("take must return the parked summary exactly once")
	}
	if got := srv.takeBrainHandoff(key); got != "" {
		t.Fatalf("summary must be consumed after one spawn, got %q", got)
	}
}

func TestGetProjectTerminalStatusUsesTaskScopedSessionBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, token := setupTestChatServer(t)
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("validate token: %v", err)
	}

	projDir := t.TempDir()
	srv.cfg.WorkspacesDir = projDir
	projSvc := project.NewService(project.NewMemoryStore(), nil, "fixture-secret", projDir)
	srv.projectSvc = projSvc
	const projID = "proj_scoped_status"
	const taskID = "task_scoped_status"
	if err := projSvc.Store().CreateProject(context.Background(), &project.Project{ID: projID, Name: "Scoped Status Project", LocalPath: projDir}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	projBrain, err := agent.CreateProviderAccount(owner.ID, "Project Wide")
	if err != nil {
		t.Fatalf("create projBrain: %v", err)
	}
	taskBrain, err := agent.CreateProviderAccount(owner.ID, "@dm")
	if err != nil {
		t.Fatalf("create taskBrain: %v", err)
	}
	srv.recordProjectTerminalBrain(projID, projBrain, "gpt-project")

	sessionKey := terminal.ProjectSessionKey(projID, taskID)
	srv.recordProjectTerminalBrain(sessionKey, taskBrain, "")
	sessCtx := terminal.WithProjectOwnerTask(context.Background(), taskID)
	if _, err := srv.terminalManager.GetOrCreateProjectSession(sessCtx, projID, projDir, "/bin/sh", 80, 24); err != nil {
		t.Fatalf("create scoped session: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.terminalManager.CloseProjectSession(sessionKey)
	})

	req := httptest.NewRequest("GET", "/api/v1/projects/"+projID+"/terminal/status?task_id="+taskID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Session struct {
			Active bool `json:"active"`
		} `json:"session"`
		Brain *struct {
			AccountID    string `json:"account_id"`
			AccountLabel string `json:"account_label"`
		} `json:"brain"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !payload.Session.Active {
		t.Fatal("expected scoped task terminal session to report active=true")
	}
	if payload.Brain == nil || payload.Brain.AccountID != taskBrain.ID || payload.Brain.AccountLabel != "@dm" {
		t.Fatalf("expected task-scoped brain %s (@dm), got %+v", taskBrain.ID, payload.Brain)
	}
}
