package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"unicode/utf8"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func TestQueuedLaunchRecoversAfterRouteReleaseAndReconstruction(t *testing.T) {
	for _, scenario := range []string{"resume", "cancel", "scope-changed"} {
		t.Run(scenario, func(t *testing.T) { runQueuedLaunchScenario(t, scenario, nil) })
	}
}
func TestLegacySavedLaunchRecoversCanonicalAssistantReservation(t *testing.T) {
	runQueuedLaunchScenario(t, "legacy-agent", nil)
}
func runQueuedLaunchScenario(t *testing.T, scenario string, database *sql.DB) {
	if testing.Short() {
		t.Skip("skipping slow queued launch integration test in short mode")
	}
	s, token, call, _ := inboxFixture(t)
	ctx := context.Background()
	owner, _ := s.authSvc.ValidateToken(ctx, token)
	var tasks task.Store = task.NewMemoryStore()
	if database != nil {
		tasks = task.NewDBStore(database)
		s.projectStudioRepo = db.NewSQLProjectStudioRepository(database)
		if _, e := database.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES('default','Default',''),('queued-project','Queued project','')`); e != nil {
			t.Fatal(e)
		}
	}
	s.taskSvc = task.NewService(tasks, nil)
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "queued-project", Name: "Queued project"})
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	account, e := agent.CreateProviderAccount(owner.ID, "queued fixture")
	if e != nil {
		t.Fatal(e)
	}
	home, _ := agent.ProviderAccountHome(owner.ID, account.ID)
	os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
	os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte("fixture-credential"), 0600)
	if w := call("POST", "/api/v1/agents/connect-cli", `{"name":"@queued","handle":"@queued","provider":"agy","account_id":"`+account.ID+`"}`); w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if reg, err := s.agentRepo.GetAgentByID(ctx, "agent_queued"); err == nil && reg != nil {
		reg.ModelID = "claude-sonnet-test"
		_ = s.agentRepo.UpdateAgent(ctx, reg)
	}
	_ = s.agentRepo.DeleteAgent(ctx, "agent_lifecycle")
	metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", account.ID, "account.json")
	raw, _ := os.ReadFile(metaPath)
	var meta map[string]any
	json.Unmarshal(raw, &meta)
	meta["state"] = "unknown"
	raw, _ = json.Marshal(meta)
	os.WriteFile(metaPath, raw, 0600)
	available := false
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(context.Context, string, string) agent.AccountModelUsage {
		remaining := 0.0
		if available {
			remaining = 80
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "claude-sonnet-test", Remaining: remaining}}}
	}
	script := `#!/bin/sh
echo started >> "$HOME/queued-executions"
"$CUAN_TASK_EXECUTABLE" task report --state done --summary 'Queued work complete' --complete-note 'Verified one execution after route release' >/dev/null || exit 21
while :;do sleep 1;done
`
	os.WriteFile(filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "agy"), []byte(script), 0700)
	room := s.resolveConversationContext(ctx, "agent_queued", "")
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_queued", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour), PayloadHash: "authorized"}
	_, _, e = s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: "Run a read-only audit. Do not deploy.", CreatedAt: now})
	if e != nil {
		t.Fatal(e)
	}
	d := inboxDelegation{Title: "Read-only audit", Description: "Audit and report evidence. Do not deploy.", ProjectID: "queued-project", AuthorizationID: q.MessageID}
	raw, _ = json.Marshal(d)
	content := "```cuan-delegate\n" + string(raw) + "\n```"
	if out := s.applyInboxDelegation(ctx, q, content); !strings.Contains(out, "waiting") {
		t.Fatal(out)
	}
	list, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if len(list) != 1 {
		t.Fatal("task not retained")
	}
	id := list[0].ID
	detail, _ := s.taskSvc.GetTaskDetail(ctx, id)
	if len(detail.Attempts) != 0 || detail.Launch == nil || detail.Launch.State != "queued" {
		t.Fatal("attempt started before route available")
	}
	if scenario == "legacy-agent" {
		current, err := s.agentRepo.GetAgentByID(ctx, "agent_queued")
		if err != nil {
			t.Fatal(err)
		}
		current.ID = db.AgentIDCuan
		current.Name = "@teman"
		current.ConnectionID = ""
		if err := s.agentRepo.CreateAgent(ctx, current); err != nil {
			t.Fatal(err)
		}
		alias := "agent_sm"
		if _, err := s.taskSvc.UpdateTask(ctx, id, "coordinator", task.UpdateTaskRequest{AssignedAgent: &alias}); err != nil {
			t.Fatal(err)
		}
		if err := s.taskSvc.FinishTaskLaunches(ctx, id, "stopped"); err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC()
		job, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: id, ProjectID: detail.ProjectID, OwnerID: q.OwnerID, RoomID: q.RoomID, RequestID: db.GenerateUUID(), SourceRequestID: q.RequestID, AgentID: alias, Revision: "Verify original audit only. Do not deploy.", InstructionsHash: task.LaunchInstructionsHash(detail.Instructions), CreatedAt: at, AvailableAt: at, ExpiresAt: at.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := s.taskSvc.ClaimLaunch(ctx, at, db.GenerateUUID(), job.ID)
		if err != nil || claimed == nil {
			t.Fatal(err)
		}
		if err := s.taskSvc.FinishLaunch(ctx, job.ID, claimed.LeaseToken, "stopped", at, "create attempt: Invalid task input"); err != nil {
			t.Fatal(err)
		}
		s.deliverInboxTaskUpdates(ctx)
		recovered, err := s.taskSvc.GetLaunch(ctx, job.ID)
		if err != nil || recovered.State != "queued" {
			t.Fatal("known pre-launch failure not recovered", err)
		}
		available = true
		s.drainTaskLaunches(ctx, time.Now().UTC())
		result, err := s.taskSvc.GetTaskDetail(ctx, id)
		if err != nil || len(result.Attempts) != 1 || result.LatestAttempt.AgentName != db.AgentIDCuan || result.AssignedAgent != db.AgentIDCuan {
			t.Fatal("canonical reservation rejected", result, err)
		}
		s.drainTaskLaunches(ctx, time.Now().UTC())
		result, _ = s.taskSvc.GetTaskDetail(ctx, id)
		if len(result.Attempts) != 1 {
			t.Fatal("duplicate canonical reservation")
		}
		return
	}
	if scenario == "cancel" {
		w := call("POST", "/api/v1/tasks/"+id+"/cancel", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if scenario == "scope-changed" {
		changed := "Different scope"
		s.taskSvc.UpdateTask(ctx, id, "owner", task.UpdateTaskRequest{Instructions: &changed})
	}
	// Reconstruct service/manager/server over the same persisted stores. No in-memory pending list is reused.
	recovered, _ := setupTestChatServer(t)
	recovered.cfg.Environment = "staging"
	recovered.authSvc = s.authSvc
	recovered.projectStudioRepo = s.projectStudioRepo
	if database != nil {
		recovered.projectStudioRepo = db.NewSQLProjectStudioRepository(database)
	}
	recovered.projectSvc = s.projectSvc
	recovered.taskSvc = task.NewService(tasks, nil)
	if database != nil {
		recovered.taskSvc = task.NewService(task.NewDBStore(database), nil)
	}
	recovered.SetAgentRepository(s.agentRepo)
	recovered.SetTerminalManager(terminal.NewManager(terminal.ManagerConfig{WorkspacesDir: t.TempDir()}))
	t.Cleanup(func() { recovered.terminalManager.CloseAll() })
	api := httptest.NewServer(recovered.Router())
	defer api.Close()
	recovered.taskAgentURL = api.URL
	available = true
	recovered.drainTaskLaunches(ctx, now.Add(time.Minute))
	job, e := recovered.taskSvc.LatestLaunch(ctx, id)
	if e != nil || job == nil {
		t.Fatal(job, e)
	}
	if scenario == "cancel" {
		if job.State != "cancelled" {
			t.Fatal("cancelled job revived")
		}
		return
	}
	if scenario == "scope-changed" {
		if job.State != "stopped" || !strings.Contains(job.SafeError, "scope has changed") {
			t.Fatal(job)
		}
		if _, e := os.Stat(filepath.Join(home, "queued-executions")); !os.IsNotExist(e) {
			t.Fatal("changed scope executed")
		}
		return
	}
	if job.State != "started" {
		t.Fatal("dispatcher did not start work", job)
	}

	result := waitWorkspaceTask(t, recovered, id, "succeeded")
	if result.Status != "review" || len(result.Attempts) != 1 {
		t.Fatal(result.Status, len(result.Attempts))
	}
	if out := recovered.applyInboxDelegation(ctx, q, content); !strings.Contains(out, "already handled") {
		t.Fatal(out)
	}
	calls, _ := os.ReadFile(filepath.Join(home, "queued-executions"))
	if string(calls) != "started\n" {
		t.Fatal("duplicate queued execution", string(calls))
	}
	messages, _ := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	starts := 0
	for _, m := range messages {
		// The launch outcome link uses the canonical project task path
		// (taskWebPath); counting only the legacy /tasks/<id> form would miss
		// the one notification the reconstructed dispatcher published.
		if strings.Contains(m.Content, "[View work]("+taskWebPath(detail.ProjectID, id)+")") && strings.Contains(m.Content, "Started working") || (strings.Contains(m.Content, "[View work]("+taskWebPath(detail.ProjectID, id)+")") && strings.Contains(m.Content, "mulai dikerjakan")) {
			starts++
		}
	}
	if starts != 1 {
		t.Fatal("missing or duplicate launch notification", starts)
	}
}

// An approved task must resume without the owner approving it again. The launch
// store rejects a revision above its limit, so the platform-composed binding of
// approved scope plus correction feedback has to fit before it is written.
// Production rejected it at 6844 runes against a 6000 limit and fell back to an
// owner card for work that was already approved.
func TestBoundContinuationRevisionFitsTheLaunchLimit(t *testing.T) {
	basis := strings.Repeat("approved scope line\n", 400)  // ~7.6k runes
	feedback := strings.Repeat("correction detail\n", 200) // ~3.2k runes
	got := boundContinuationRevision(basis, feedback)

	if n := utf8.RuneCountInString(got); n > task.MaxTaskFeedbackRunes {
		t.Fatalf("composed revision has %d runes, limit %d", n, task.MaxTaskFeedbackRunes)
	}
	if !strings.HasPrefix(got, continuationBindingHeader) {
		t.Fatal("the approved-scope binding must stay first")
	}
	if !strings.Contains(got, continuationFeedbackLabel) {
		t.Fatal("the correction feedback must keep its label")
	}
	tail := got[strings.Index(got, continuationFeedbackLabel):]
	if strings.TrimSpace(strings.TrimPrefix(tail, continuationFeedbackLabel)) == "" {
		t.Fatal("the correction feedback must not be dropped: it is this turn's instruction")
	}

	small := boundContinuationRevision("Ship the audit", "Fix the failing check")
	if small != continuationBindingHeader+"Ship the audit"+continuationFeedbackLabel+"Fix the failing check" {
		t.Fatalf("a short continuation must be passed through unchanged: %q", small)
	}
}
