package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestInterruptionRecoveryExcludesCancellationAndUnrelatedFailures(t *testing.T) {
	for _, name := range []string{"interrupted", "user-cancelled", "cancellation-recorded", "running", "completed", "committed", "other-exit", "missing-exit", "retry-limit"} {
		t.Run(name, func(t *testing.T) {
			exit := 137
			d := &task.TaskDetailResponse{LatestAttempt: &task.TaskAttempt{Status: task.AttemptStatusFailed, ExitCode: &exit}}
			d.Status = task.TaskStatusBlocked
			switch name {
			case "user-cancelled":
				d.LatestAttempt.CancelRequested = true
			case "cancellation-recorded":
				now := time.Now()
				d.LatestAttempt.CanceledAt = &now
			case "running":
				d.LatestAttempt.Status = task.AttemptStatusRunning
			case "completed":
				d.Status = task.TaskStatusDone
			case "committed":
				d.CommitSHA = "1b0f00ae0bb49ddc0512868b54df35dcbb77d976"
			case "other-exit":
				exit = 3
			case "missing-exit":
				d.LatestAttempt.ExitCode = nil
			case "retry-limit":
				d.Attempts = []*task.TaskAttempt{{}, {}, {}}
			}
			if got := interruptedInboxTaskCanResume(d); got != (name == "interrupted") {
				t.Fatalf("recovery eligible=%t", got)
			}
		})
	}
	if interruptedInboxTaskCanResume(nil) || interruptedInboxTaskCanResume(&task.TaskDetailResponse{}) {
		t.Fatal("missing canonical attempt accepted")
	}
}

func TestProgressStallIsResumableWithoutSpendingBudget(t *testing.T) {
	stalled := 124
	attempt := func(id string) *task.TaskAttempt {
		return &task.TaskAttempt{ID: id, Status: task.AttemptStatusFailed, ExitCode: &stalled, ErrorMessage: task.ProgressStalledMessage}
	}
	a := attempt("a1")
	d := &task.TaskDetailResponse{
		Task:          task.Task{Status: task.TaskStatusBlocked},
		LatestAttempt: a,
		Attempts:      []*task.TaskAttempt{a},
	}
	if !interruptedInboxTaskCanResume(d) {
		t.Fatal("a progress-watchdog stall must continue its saved progress")
	}
	if got := taskRevisionAttemptCount(d); got != 0 {
		t.Fatalf("stall spent business revision budget: %d", got)
	}
	// The independent infrastructure bound still stops an endless stall loop.
	for i := 0; i < 4; i++ {
		next := attempt(fmt.Sprintf("s%d", i))
		d.Attempts = append(d.Attempts, next)
		d.LatestAttempt = next
	}
	if interruptedInboxTaskCanResume(d) {
		t.Fatal("the infrastructure recovery bound was bypassed")
	}
}

// Regression: a coding task that already committed in an earlier succeeded
// attempt carries a task-level CommitSHA. When a later revision attempt is
// stopped by the progress watchdog (recorded as interrupted with exit 124),
// that historical commit is the baseline the saved workspace continues from —
// it must not permanently block the automatic resume that the stall message
// promises. Production evidence: a gallery revision sat blocked for ~19
// minutes until an operator nudged the room by hand.
func TestProgressStallWithHistoricalCommitResumes(t *testing.T) {
	stalled := 124
	ok := 0
	doneAttempt := &task.TaskAttempt{ID: "a1", Status: task.AttemptStatusSucceeded, ExitCode: &ok}
	verification := &task.TaskAttempt{ID: "a2", Kind: "verification", Status: task.AttemptStatusSucceeded, ExitCode: &ok}
	stall := &task.TaskAttempt{ID: "a3", Status: task.AttemptStatusInterrupted, ExitCode: &stalled, ErrorMessage: task.ProgressStalledMessage}
	d := &task.TaskDetailResponse{
		Task:          task.Task{Status: task.TaskStatusBlocked, CommitSHA: "b92ab4bd56f27afd41094d7ae047b84c0c18cfee"},
		LatestAttempt: stall,
		Attempts:      []*task.TaskAttempt{doneAttempt, verification, stall},
	}
	if !interruptedInboxTaskCanResume(d) {
		t.Fatal("a watchdog stall after a historical commit must resume its saved progress")
	}
	if got := taskRevisionAttemptCount(d); got != 1 {
		t.Fatalf("only the succeeded execution may spend budget: %d", got)
	}
	// A plain server-restart interruption is likewise unfinished: the
	// historical commit belongs to the earlier succeeded attempt.
	stall.ErrorMessage = "Execution was interrupted during server restart."
	if !interruptedInboxTaskCanResume(d) {
		t.Fatal("an interrupted attempt must not be blocked by a historical commit")
	}
	// The historical-commit guard still applies to a finished failed attempt:
	// that work goes through review, not silent execution replay.
	killed := &task.TaskAttempt{ID: "a4", Status: task.AttemptStatusFailed, ExitCode: &ok, ErrorMessage: "generic failure"}
	exit137 := 137
	killed.ExitCode = &exit137
	d.LatestAttempt = killed
	d.Attempts = append(d.Attempts, killed)
	if interruptedInboxTaskCanResume(d) {
		t.Fatal("a committed failed attempt must not bypass the historical-commit guard")
	}
}

func TestOwnerLaunchedTaskResumesFromRecordedProvenance(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	now := time.Now().UTC()
	stalled := 124
	roomID := db.GenerateUUID()
	item := &task.Task{
		ID:                "routine-maintenance-task",
		ProjectID:         "default",
		SourceRoomID:      roomID,
		AssignedAgent:     "agent_lifecycle",
		Title:             "Pemeliharaan Rutin",
		Instructions:      "Run the routine maintenance checks.",
		ExecutionCategory: task.ExecutionCategoryCode,
		Status:            task.TaskStatusBlocked,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	attempt := &task.TaskAttempt{ID: "routine-stall-attempt", TaskID: item.ID, RunnerID: "cuan-runner", AgentName: item.AssignedAgent, Status: task.AttemptStatusFailed, ExitCode: &stalled, ErrorMessage: task.ProgressStalledMessage, CreatedAt: now}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, RequestID: db.GenerateUUID(), SourceRequestID: db.GenerateUUID(), OwnerID: "owner_admin", RoomID: roomID, AgentID: item.AssignedAgent, InstructionsHash: task.LaunchInstructionsHash(item.Instructions), CreatedAt: now.Add(-time.Hour), AvailableAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	origin := db.InboxRequest{OwnerID: "owner_admin", AgentID: item.AssignedAgent, RoomID: roomID}
	if !interruptedInboxTaskCanResume(detail) || taskRevisionAttemptCount(detail) != 0 {
		t.Fatal("a stall must be resumable without spending the correction budget")
	}
	if !s.inboxContinuationRecoveryAuthorized(ctx, detail, origin) {
		t.Fatal("the recorded owner launch did not authorize the resume")
	}
	foreign := origin
	foreign.OwnerID = "someone_else"
	if s.inboxContinuationRecoveryAuthorized(ctx, detail, foreign) {
		t.Fatal("a foreign owner inherited a resume it never authorized")
	}
	changed := detail.Task
	changed.Instructions = item.Instructions + " and also rewrite billing"
	if s.ownerLaunchedProvenance(ctx, &task.TaskDetailResponse{Task: changed}, origin) != nil {
		t.Fatal("changed instructions were resumed as the old approved scope")
	}
	// Provenance authorizes continuation, but the resume must still go through a
	// real launcher; without one it must not claim success.
	savedTerminalManager := s.terminalManager
	s.terminalManager = nil
	if s.resumeOwnerLaunchedTask(ctx, detail, delegationMessageID("task-progress-recovery:"+attempt.ID), "continue", "notice") {
		t.Fatal("resume claimed success without an execution launcher")
	}
	s.terminalManager = savedTerminalManager
}

func TestServerRestartInterruptionRecovery(t *testing.T) {
	d := &task.TaskDetailResponse{
		Status: task.TaskStatusBlocked,
		LatestAttempt: &task.TaskAttempt{
			Status:       task.AttemptStatusInterrupted,
			ErrorMessage: "Execution was interrupted during server restart.",
		},
	}
	if !interruptedInboxTaskCanResume(d) {
		t.Fatal("expected server restart interrupted attempt to be eligible for auto-resume")
	}
}

func TestTaskRevisionBudgetExcludesCancelledAttempts(t *testing.T) {
	d := &task.TaskDetailResponse{Attempts: []*task.TaskAttempt{
		{Status: task.AttemptStatusFailed},
		{Status: task.AttemptStatusCanceled},
		{Status: task.AttemptStatusFailed, CancelRequested: true},
	}}
	if got := taskRevisionAttemptCount(d); got != 1 {
		t.Fatal("cancellation exhausted correction budget", got)
	}
	d.Attempts = append(d.Attempts, &task.TaskAttempt{Status: task.AttemptStatusSucceeded}, &task.TaskAttempt{Status: task.AttemptStatusFailed})
	if got := taskRevisionAttemptCount(d); got != 3 {
		t.Fatal("ordinary attempts escaped retry limit", got)
	}
}

func TestProviderLimitRecoveryRequiresRecordedStoppedFailure(t *testing.T) {
	for _, scenario := range []string{"quota", "region", "unknown", "cancelled", "active", "limit"} {
		t.Run(scenario, func(t *testing.T) {
			d := &task.TaskDetailResponse{Status: task.TaskStatusBlocked, LatestAttempt: &task.TaskAttempt{Status: task.AttemptStatusFailed, ErrorMessage: "The AI provider reported a usage limit. The run was stopped; inspect saved progress."}}
			switch scenario {
			case "region":
				d.LatestAttempt.ErrorMessage = "The AI provider reported a location restriction. The run was stopped; inspect saved progress."
			case "unknown":
				d.LatestAttempt.ErrorMessage = "generic failure"
			case "cancelled":
				d.LatestAttempt.CancelRequested = true
			case "active":
				d.LatestAttempt.Status = task.AttemptStatusRunning
			case "limit":
				d.Attempts = []*task.TaskAttempt{{Status: task.AttemptStatusFailed}, {Status: task.AttemptStatusFailed}, {Status: task.AttemptStatusFailed}}
			}
			if got := providerLimitedInboxTaskCanResume(d); got != (scenario == "quota" || scenario == "region") {
				t.Fatal("unsafe provider recovery eligibility", scenario, got)
			}
		})
	}
}

// Repeated silence deaths (watchdog stall after watchdog stall, or a
// wall-clock timeout into the same hang) must space automatic resumes
// instead of leasing the hung route again one second later. A single stall
// and any non-stall latest attempt keep the immediate resume.
func TestStallResumeBackoffCountsConsecutiveSilenceDeaths(t *testing.T) {
	base := time.Now().UTC()
	mk := func(id string, num int, status string, exit int, msg string) *task.TaskAttempt {
		return &task.TaskAttempt{
			ID: id, TaskID: "t", AttemptNumber: num, Status: status,
			ExitCode: &exit, ErrorMessage: msg,
			CreatedAt: base.Add(time.Duration(num) * time.Minute),
		}
	}
	timeoutMsg := "Execution timed out after adaptive timeout (59m59s)"
	stall := func(id string, num int) *task.TaskAttempt {
		return mk(id, num, task.AttemptStatusFailed, 124, task.ProgressStalledMessage)
	}
	timeout := func(id string, num int) *task.TaskAttempt {
		return mk(id, num, task.AttemptStatusFailed, 124, timeoutMsg)
	}
	cancelledStall := stall("c2", 2)
	cancelledStall.CancelRequested = true

	cases := []struct {
		name string
		list []*task.TaskAttempt
		want time.Duration
	}{
		{"single stall resumes immediately", []*task.TaskAttempt{stall("a1", 1)}, 0},
		{"timeout then stall backs off 10m", []*task.TaskAttempt{timeout("a1", 1), stall("a2", 2)}, 10 * time.Minute},
		{"three silence deaths back off 15m", []*task.TaskAttempt{timeout("a1", 1), stall("a2", 2), stall("a3", 3)}, 15 * time.Minute},
		{"shuffled attempt order still counts trailing deaths", []*task.TaskAttempt{stall("a3", 3), timeout("a1", 1), stall("a2", 2)}, 15 * time.Minute},
		{"latest success resets the run", []*task.TaskAttempt{stall("a1", 1), mk("a2", 2, task.AttemptStatusSucceeded, 0, "")}, 0},
		{"latest ordinary failure resets the run", []*task.TaskAttempt{stall("a1", 1), mk("a2", 2, task.AttemptStatusFailed, 1, "build failed")}, 0},
		{"owner-cancelled stall earns no backoff", []*task.TaskAttempt{timeout("a1", 1), cancelledStall}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			latest := tc.list[0]
			for _, a := range tc.list {
				if a.AttemptNumber > latest.AttemptNumber {
					latest = a
				}
			}
			d := &task.TaskDetailResponse{Attempts: tc.list, LatestAttempt: latest}
			if got := stallResumeBackoff(d); got != tc.want {
				t.Fatalf("stallResumeBackoff=%v, want %v", got, tc.want)
			}
		})
	}
	if got := stallResumeBackoff(nil); got != 0 {
		t.Fatalf("nil detail backoff=%v", got)
	}
}

func TestTaskInfrastructureAttemptCountIncludesSnapshotPrepFailures(t *testing.T) {
	exitOne := 1
	msg := "read-only audit snapshot could not be prepared: saved verification snapshot changed or could not be verified; existing files were preserved"
	var attempts []*task.TaskAttempt
	for i := 1; i <= 5; i++ {
		attempts = append(attempts, &task.TaskAttempt{
			ID:            fmt.Sprintf("att_%d", i),
			TaskID:        "msg_ops_loop",
			AttemptNumber: i,
			Status:        task.AttemptStatusFailed,
			ExitCode:      &exitOne,
			ErrorMessage:  msg,
		})
	}
	d := &task.TaskDetailResponse{Attempts: attempts, LatestAttempt: attempts[len(attempts)-1]}
	if got := taskInfrastructureAttemptCount(d); got != 5 {
		t.Fatalf("taskInfrastructureAttemptCount=%d, want 5", got)
	}
}

// A pinned task waits out its own brain's recorded cooldown even while
// another brain on the account is healthy: the any-brain earliest-retry
// would report ready now and relaunch into the cooling route every cycle.
func TestAssignedBrainRetryAtUsesPinnedBrainCooldown(t *testing.T) {
	s, _, registered, p, _, _, _ := setupFailoverFixture(t)
	owner := p.OwnerID
	d := &task.TaskDetailResponse{Task: task.Task{AssignedAgent: registered.ID}}
	if _, ok := s.assignedBrainRetryAt(context.Background(), owner, d); ok {
		t.Fatal("retry reported before any cooldown was recorded")
	}
	if err := agent.RecordProviderRouteStall(owner, p.ID, "", 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	retryAt, ok := s.assignedBrainRetryAt(context.Background(), owner, d)
	if !ok {
		t.Fatal("pinned brain cooldown not reported")
	}
	if until := time.Until(retryAt); until < 14*time.Minute || until > 15*time.Minute {
		t.Fatalf("pinned brain retry in %v, want ~15m", until)
	}
	if _, ok := s.assignedBrainRetryAt(context.Background(), owner, &task.TaskDetailResponse{}); ok {
		t.Fatal("unassigned task reported a pinned brain retry")
	}
}

// Production regression (CV / Media / eliminasi tasks, 2026-12-11): launches
// pinned to a cooling brain with failover off requeued every 30s forever
// because the capacity branch in finishQueuedTaskLaunch only consulted
// any-brain health — other brains were healthy, so the pinned brain's own
// window never applied. The requeue must wait out the assigned brain's
// cooldown, capped at 15m like launch creation.
func TestFinishQueuedLaunchBacksOffPinnedBrainCooldown(t *testing.T) {
	s, _, registered, p, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	owner := p.OwnerID
	if err := agent.RecordProviderRouteStall(owner, p.ID, "", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	item := &task.Task{ID: "pinned-backoff", ProjectID: "default", AssignedAgent: registered.ID, SourceRoomID: room.RoomID, Title: "Pinned work", Instructions: "Wait for brain", Status: task.TaskStatusQueued, CreatedAt: now, UpdatedAt: now}
	if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	j, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, RequestID: db.GenerateUUID(), SourceRequestID: db.GenerateUUID(), OwnerID: owner, RoomID: room.RoomID, AgentID: registered.ID, InstructionsHash: task.LaunchInstructionsHash(item.Instructions), CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.taskSvc.ClaimLaunch(ctx, now, "pinned-dispatcher", j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease == nil {
		t.Fatal("launch not claimable")
	}
	before := time.Now().UTC()
	s.finishQueuedTaskLaunch(ctx, *lease, false, "queued", agent.ErrBrainCapacity.Error())
	saved, err := s.taskSvc.GetLaunch(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.State != "queued" {
		t.Fatalf("launch state=%s, want queued", saved.State)
	}
	wait := saved.AvailableAt.Sub(before)
	if wait < 14*time.Minute || wait > 15*time.Minute+30*time.Second {
		t.Fatalf("pinned requeue available in %v, want ~15m cap (not the 30s any-brain spin)", wait)
	}
}

// Production shape behind the 30s spin: the SQL agents table has no
// connection_id column, so GetAgentByID derives ConnectionID only from a
// legacy conn_ ModelID encoding. agent_cuan's row carries none, while the
// @pin5 account binding lives account-side (AgentID + conn_profile_...).
// The exact connection match therefore missed in production even though
// memory-store fixtures (agents always carry the derived connection)
// passed. Resolution must fall back to the unique account-side binding.
func TestAssignedBrainRetryAtResolvesAccountWithoutAgentConnection(t *testing.T) {
	s, _, registered, p, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	owner := p.OwnerID
	fresh, err := s.agentRepo.GetAgentByID(ctx, registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	fresh.ModelID = "auto"
	fresh.ConnectionID = ""
	if err := s.agentRepo.UpdateAgent(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if err := agent.RecordProviderRouteStall(owner, p.ID, "", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	d := &task.TaskDetailResponse{Task: task.Task{AssignedAgent: registered.ID}}
	retryAt, ok := s.assignedBrainRetryAt(ctx, owner, d)
	if !ok {
		t.Fatal("pinned brain retry not resolved from the account-side binding")
	}
	if until := time.Until(retryAt); until < time.Hour || until > 2*time.Hour {
		t.Fatalf("pinned brain retry in %v, want ~2h stall window", until)
	}
}

// When the assigned account itself opted into failover and an allowed backup
// brain is healthy, launch requeue must not wait out the assigned window:
// the runner continues the same attempt on the backup. Cooling every opted-in
// backup restores the pinned wait.
func TestAssignedBrainRetryAtSkipsCooldownWhenFailoverBrainHealthy(t *testing.T) {
	s, _, registered, p, b, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	owner := p.OwnerID
	if err := agent.RecordProviderRouteStall(owner, p.ID, "", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	d := &task.TaskDetailResponse{Task: task.Task{AssignedAgent: registered.ID}}
	if _, ok := s.assignedBrainRetryAt(ctx, owner, d); !ok {
		t.Fatal("pinned cooldown not reported before failover was enabled")
	}
	if _, err := agent.SetProviderAccountFailover(owner, p.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountFailover(owner, b.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.assignedBrainRetryAt(ctx, owner, d); ok {
		t.Fatal("pinned cooldown still waited out while an allowed healthy backup exists")
	}
	if err := agent.RecordProviderRouteStall(owner, b.ID, "", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.assignedBrainRetryAt(ctx, owner, d); !ok {
		t.Fatal("pinned cooldown not reported once every allowed backup is cooling")
	}
}

// A queued task whose equivalent already completed in the same conversation
// (the coordinator re-delegated the same ask while the first copy waited) is
// a duplicate: the launch path closes it instead of burning another run. A
// task queued after the twin completed is a fresh ask and stays eligible.
func TestCompletedEquivalentTaskIDDetectsQueuedDuplicate(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	store := s.taskSvc.Store()
	twin := &task.Task{ID: "twin-done", ProjectID: "proj", SourceRoomID: "room-dedup", SourceMessageID: "source-request-1", Title: "Same Work", Instructions: "Do this exact work.", Status: task.TaskStatusDone, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-time.Hour)}
	if err := store.CreateTask(ctx, twin); err != nil {
		t.Fatal(err)
	}
	// The memory store stamps UpdatedAt=CreatedAt on create, so the twin's
	// completion marker is its CreatedAt (now-2h) below.
	queued := &task.TaskDetailResponse{Task: task.Task{ID: "queued-dup", ProjectID: "proj", SourceRoomID: "room-dedup", SourceMessageID: "source-request-1", Title: "same work", Instructions: "Do this exact work.", Status: task.TaskStatusQueued, CreatedAt: now.Add(-3 * time.Hour), UpdatedAt: now.Add(-3 * time.Hour)}}
	if id, ok := s.completedEquivalentTaskID(ctx, queued); !ok || id != "twin-done" {
		t.Fatalf("queued duplicate not detected: %q %v", id, ok)
	}
	fresh := &task.TaskDetailResponse{Task: task.Task{ID: "fresh-ask", ProjectID: "proj", SourceRoomID: "room-dedup", SourceMessageID: "source-request-2", Title: "Same Work", Instructions: "Do this exact work.", Status: task.TaskStatusQueued, CreatedAt: now.Add(-30 * time.Minute), UpdatedAt: now.Add(-30 * time.Minute)}}
	if id, ok := s.completedEquivalentTaskID(ctx, fresh); ok {
		t.Fatalf("fresh re-ask after completion wrongly deduped to %q", id)
	}
	changedScope := &task.TaskDetailResponse{Task: task.Task{ID: "changed-scope", ProjectID: "proj", SourceRoomID: "room-dedup", SourceMessageID: "source-request-1", Title: "Same Work", Instructions: "Do a different version of this work.", Status: task.TaskStatusQueued, CreatedAt: now.Add(-3 * time.Hour), UpdatedAt: now.Add(-3 * time.Hour)}}
	if id, ok := s.completedEquivalentTaskID(ctx, changedScope); ok {
		t.Fatalf("changed instructions wrongly deduped to %q", id)
	}
	scheduled := &task.TaskDetailResponse{Task: task.Task{ID: "scheduled-repeat", ProjectID: "proj", SourceRoomID: "room-dedup", Title: "Same Work", Instructions: "Do this exact work.", Status: task.TaskStatusQueued, CreatedAt: now.Add(-3 * time.Hour), UpdatedAt: now.Add(-3 * time.Hour)}}
	if id, ok := s.completedEquivalentTaskID(ctx, scheduled); ok {
		t.Fatalf("scheduled task without source-message identity wrongly deduped to %q", id)
	}
	other := &task.TaskDetailResponse{Task: task.Task{ID: "other-work", ProjectID: "proj", SourceRoomID: "room-dedup", SourceMessageID: "source-request-1", Title: "Different Work", Instructions: "Do this exact work.", Status: task.TaskStatusQueued, CreatedAt: now.Add(-3 * time.Hour), UpdatedAt: now.Add(-3 * time.Hour)}}
	if id, ok := s.completedEquivalentTaskID(ctx, other); ok {
		t.Fatalf("different title wrongly deduped to %q", id)
	}
}

// patchAccountAgentID rebinds a fixture account account-side, the way
// production @pin5 binds to agent_cuan (the agents table carries no
// connection_id for the SQL repository to derive).
func patchAccountAgentID(t *testing.T, p *agent.ProviderAccount, agentID string) {
	t.Helper()
	metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	meta["agent_id"] = agentID
	raw, _ = json.Marshal(meta)
	if err := os.WriteFile(metaPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

// The public @cuan identity is a pool facade: a claimed @cuan task must stay
// unpinned so the runner leases the healthy pool, while a dedicated agent's
// task pins to its bound brain (resolved account-side, not only by the exact
// connection match production SQL cannot derive).
func TestAssignedAccountForClaimFacadeUnpinnedDedicatedPinned(t *testing.T) {
	_, _, registered, p, _, _, _ := setupFailoverFixture(t)
	owner := p.OwnerID
	if got := assignedAccountForClaim(owner, registered); got != p.ID {
		t.Fatalf("dedicated claim pin=%q, want bound account %q", got, p.ID)
	}
	patchAccountAgentID(t, p, db.AgentIDCuan)
	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan"}
	if acc := assignedBrainAccount(owner, facade); acc == nil || acc.ID != p.ID {
		t.Fatalf("setup: facade-bound account not resolvable: %+v", acc)
	}
	if got := assignedAccountForClaim(owner, facade); got != "" {
		t.Fatalf("facade claim pinned to %q, want pooled (empty)", got)
	}
}

// A cooling bound account must not park @cuan facade launches: pool timing
// governs them. The dedicated control keeps the pinned wait.
func TestAssignedBrainRetryAtFacadeLaunchesArePoolTimed(t *testing.T) {
	s, _, registered, p, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	owner := p.OwnerID
	facade, err := s.agentRepo.GetAgentByID(ctx, db.AgentIDCuan)
	if err != nil || facade == nil {
		facade = &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Harness: "agy", Provider: "agy", Enabled: true, Status: db.AgentStatusActive}
		if err := s.agentRepo.CreateAgent(ctx, facade); err != nil {
			t.Fatal(err)
		}
	}
	if err := agent.RecordProviderRouteStall(owner, p.ID, "", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	dMain := &task.TaskDetailResponse{Task: task.Task{AssignedAgent: registered.ID}}
	if _, ok := s.assignedBrainRetryAt(ctx, owner, dMain); !ok {
		t.Fatal("dedicated pinned cooldown not reported (control)")
	}
	patchAccountAgentID(t, p, db.AgentIDCuan)
	dFacade := &task.TaskDetailResponse{Task: task.Task{AssignedAgent: db.AgentIDCuan}}
	if _, ok := s.assignedBrainRetryAt(ctx, owner, dFacade); ok {
		t.Fatal("facade launch parked on its bound account's cooldown instead of pool timing")
	}
}

func TestInfrastructureRecoveryHasIndependentFiniteLimit(t *testing.T) {
	d := &task.TaskDetailResponse{Task: task.Task{Status: task.TaskStatusBlocked}}
	for i := 0; i < 5; i++ {
		a := &task.TaskAttempt{ID: fmt.Sprint(i), Status: task.AttemptStatusInterrupted, ErrorMessage: runner.StorageInterruptionMessage}
		d.Attempts = append(d.Attempts, a)
		d.LatestAttempt = a
		if got := interruptedInboxTaskCanResume(d); got != (i < 4) {
			t.Fatalf("interruption %d recovery=%t", i+1, got)
		}
	}
	if taskRevisionAttemptCount(d) != 0 {
		t.Fatal("storage interruption spent business correction budget")
	}
	d.LatestAttempt.CancelRequested = true
	if interruptedInboxTaskCanResume(d) {
		t.Fatal("cancellation bypassed")
	}
}

// A quota-dead read-only inspection must reach its single-use capacity
// recovery even after the implementation cycles spent the business budget:
// the inspection never spends that budget itself. An ordinary execution
// attempt in the same position stays gated (production Menu Media,
// 2026-12-12: exit-75 native inspection parked blocked at revision count 3).
func TestProviderLimitedReadOnlyInspectionIgnoresRevisionBudget(t *testing.T) {
	now := time.Now().UTC()
	exit75 := 75
	quotaMsg := "The AI provider reported a usage limit. The run was stopped; saved work will be continued when capacity is available."
	work := func(id string) *task.TaskAttempt {
		return &task.TaskAttempt{ID: id, TaskID: "task", Status: task.AttemptStatusSucceeded, ExitCode: &exit75, FinishedAt: &now}
	}
	mk := func(latest *task.TaskAttempt) *task.TaskDetailResponse {
		return &task.TaskDetailResponse{
			Task:          task.Task{ID: "task", Status: task.TaskStatusBlocked},
			LatestAttempt: latest,
			Attempts:      []*task.TaskAttempt{work("w1"), work("w2"), work("w3"), latest},
		}
	}
	inspection := &task.TaskAttempt{ID: "insp", TaskID: "task", Kind: "inspection", Status: task.AttemptStatusFailed, ExitCode: &exit75, FinishedAt: &now, ErrorMessage: quotaMsg}
	if d := mk(inspection); taskRevisionAttemptCount(d) != 3 {
		t.Fatalf("fixture revision count=%d, want 3", taskRevisionAttemptCount(d))
	}
	if !providerLimitedInboxTaskCanResume(mk(inspection)) {
		t.Fatal("quota-dead inspection blocked by spent revision budget")
	}
	verification := &task.TaskAttempt{ID: "ver", TaskID: "task", Kind: "verification", Status: task.AttemptStatusFailed, ExitCode: &exit75, FinishedAt: &now, ErrorMessage: quotaMsg}
	if !providerLimitedInboxTaskCanResume(mk(verification)) {
		t.Fatal("quota-dead verification blocked by spent revision budget")
	}
	ordinary := &task.TaskAttempt{ID: "ord", TaskID: "task", Kind: "execution", Status: task.AttemptStatusFailed, ExitCode: &exit75, FinishedAt: &now, ErrorMessage: quotaMsg}
	if providerLimitedInboxTaskCanResume(mk(ordinary)) {
		t.Fatal("ordinary execution bypassed spent revision budget")
	}
}

func TestProviderTransportRecoveryRequiresTransientStreamError(t *testing.T) {
	now := time.Now().UTC()
	exitOne := 1
	exitZero := 0
	for _, tc := range []struct {
		name string
		err  string
		exit *int
		want bool
	}{
		{"dns_lookup", `anthropic stream failed: Post "https://proxy.example.test/messages": dial tcp: lookup proxy.example.test: no such host`, &exitOne, true},
		{"conn_refused", `openai stream failed: Post "http://127.0.0.1:9/v1": dial tcp 127.0.0.1:9: connection refused`, &exitOne, true},
		{"auth_error", `anthropic stream failed: HTTP 401 unauthorized`, &exitOne, false},
		{"exit_zero", `anthropic stream failed: dial tcp: no such host`, &exitZero, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &task.TaskDetailResponse{
				Task: task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					Status:       task.AttemptStatusFailed,
					ExitCode:     tc.exit,
					FinishedAt:   &now,
					ErrorMessage: tc.err,
				},
			}
			if got := providerLimitedInboxTaskCanResume(d); got != tc.want {
				t.Fatalf("providerLimitedInboxTaskCanResume=%t want %t (err=%q)", got, tc.want, tc.err)
			}
		})
	}
}
