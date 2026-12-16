package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestVerificationCapacityRecovery(t *testing.T) {
	for _, scenario := range []string{"ready", "recovery quota", "no account", "busy account", "cancelled", "wrong owner", "changed source", "offline runner", "preparation ready", "preparation old runner", "preparation changed source", "preparation cancelled", "preparation assertion", "preparation reported result", "preparation recovery quota", "snapshot ready", "snapshot cancelled", "snapshot legacy", "snapshot legacy no account", "php runtime ready", "php runtime legacy path", "php runtime legacy recovery", "php runtime already used", "php runtime no setting"} {
		t.Run(scenario, func(t *testing.T) {
			s, d, q := stalledReviewFixture(t, "completed")
			verificationCapacityRecoveryContract(t, s, d, q, scenario)
		})
	}
}

func TestVerificationCapacityRecoveryPostgres(t *testing.T) {
	for _, scenario := range []string{"ready", "preparation ready", "php runtime ready"} {
		t.Run(scenario, func(t *testing.T) {
			withPhasePostgres(t, func(database *sql.DB) {
				s, q, d := phaseLineageSetup(t, database)
				verificationCapacityRecoveryContract(t, s, d, q, scenario, runner.NewDBStore(database))
			})
		})
	}
}

func verificationCapacityRecoveryContract(t *testing.T, s *Server, d *task.TaskDetailResponse, q db.InboxRequest, scenario string, runtimeStores ...runner.Store) {
	t.Helper()
	ctx := context.Background()
	managedPHP := strings.HasPrefix(scenario, "php runtime ")
	scenario = strings.TrimPrefix(scenario, "php runtime ")
	preparation := strings.HasPrefix(scenario, "preparation ")
	scenario = strings.TrimPrefix(scenario, "preparation ")
	snapshot := strings.HasPrefix(scenario, "snapshot ")
	scenario = strings.TrimPrefix(scenario, "snapshot ")
	legacy := strings.HasPrefix(scenario, "legacy")
	cause := "capacity"
	if managedPHP {
		cause = task.VerificationPHPRecoveryCause
	} else if preparation {
		cause = "php_preparation"
	} else if snapshot {
		cause = "snapshot_unavailable"
	}
	verificationFollowupQueueContract(t, s, d, q)
	store := s.taskSvc.Store()
	_ = store.DeleteTask(ctx, "busy")
	_ = store.DeleteTask(ctx, "phase-blocker")
	d, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	job, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, d.LatestAttempt.ID)))
	if err != nil {
		t.Fatal(err)
	}
	claimedJob, err := store.(task.LaunchStore).ClaimLaunch(ctx, time.Now(), "capacity-original", job.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.taskSvc.CreateAttempt(ctx, d.ID, "owner", task.CreateAttemptRequest{RunnerID: "verifier", AgentName: d.AssignedAgent, RequestID: job.RequestID, OwnerAuthorized: true})
	if err != nil {
		t.Fatal(err)
	}
	var runnerStore runner.Store = runner.NewMemoryStore(store)
	if len(runtimeStores) > 0 {
		runnerStore = runtimeStores[0]
	}
	s.runnerSvc = runner.NewService(runnerStore, store, nil)
	s.runnerSvc.SetEventBus(runner.NewEventBus())
	if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "verifier"}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.runnerSvc.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "verifier"}, time.Minute); err != nil {
		t.Fatal(err)
	}
	failure := runner.CompleteAttemptRequest{RunnerID: "verifier", Status: task.AttemptStatusFailed, ExitCode: 75, ErrorMessage: "The AI provider reported a usage limit. The run was stopped; saved work is preserved."}
	if preparation {
		running, _ := store.GetAttempt(ctx, a.ID)
		started := time.Now().Add(-125 * time.Second)
		running.StartedAt = &started
		if err := store.UpdateAttempt(ctx, running); err != nil {
			t.Fatal(err)
		}
		failure.ExitCode = 1
		failure.ErrorMessage = task.InspectionDependencyFailurePrefix + ": PHP locked dependency preparation: - Downloading fixture/package (1.0)"
		if scenario == "assertion" {
			failure.ErrorMessage = "Source project checks did not pass"
		}
	}
	if snapshot {
		failure.ExitCode = 1
		failure.ErrorMessage = task.VerificationSnapshotUnavailableMessage
		if legacy {
			failure.ErrorMessage = "verification source repository is unavailable"
		}
	}
	if managedPHP {
		failure = runner.CompleteAttemptRequest{
			RunnerID: "verifier", Status: task.AttemptStatusSucceeded, VerifiedSourceCommit: d.CommitSHA,
			AgentReportRequired: true, AgentReportConfirmed: true,
			RepositoryVerification: &runner.RepositoryVerification{Baseline: strings.Repeat("b", 64), Final: strings.Repeat("b", 64)},
		}
		if scenario == "already used" || scenario == "legacy path" {
			failure.PHPVerificationVersion = task.ManagedVerificationPHPVersion
		}
		if scenario == "already used" {
			failure.PHPVerificationDelivery = task.ManagedPHPPathDelivery
		}
	}
	if _, err := s.runnerSvc.Complete(ctx, a.ID, failure); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.FinishLaunch(ctx, job.ID, claimedJob.LeaseToken, "stopped", time.Now().UTC(), ""); err != nil {
		t.Fatal(err)
	}
	d, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	parent, commit := d.LatestAttempt.ID, d.CommitSHA
	if managedPHP {
		projects := project.NewMemoryStore()
		settings := project.Settings{}
		if scenario != "no setting" {
			settings.Environment = project.VerificationPHPVersionSetting + "=" + task.ManagedVerificationPHPVersion
		}
		metadata, _ := json.Marshal(map[string]any{"cuan_settings": settings})
		if err := projects.CreateProject(ctx, &project.Project{ID: d.ProjectID, Name: "Fixture", Metadata: metadata}); err != nil {
			t.Fatal(err)
		}
		s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
		d.Status = task.TaskStatusBlocked
		if err := store.UpdateTask(ctx, &d.Task); err != nil {
			t.Fatal(err)
		}
		saved := inboxReviewEvaluation{
			Decision: "revise", RemainingWork: "verification", Finding: "The installer requires PHP 8.4.",
			Explanation: "The installation remains unverified.", Revision: "Verify the retained package using the requested runtime.",
		}
		if _, err := s.saveReviewAssessment(ctx, d, q, saved); err != nil {
			t.Fatal(err)
		}
	}
	if scenario == "reported result" {
		event := &task.TaskActivity{ID: "report:" + parent, TaskID: d.ID, AttemptID: &parent, ActivityType: "agent_report", Author: d.LatestAttempt.RunnerID, NewStatus: task.TaskStatusBlocked, Message: "real blocked findings", CreatedAt: time.Now().UTC()}
		if err := store.CreateActivity(ctx, event); err != nil {
			t.Fatal(err)
		}
		d, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	}
	prior, err := task.VerificationIntentForAttempt(ctx, store, &d.Task, parent)
	if err != nil || prior == nil {
		t.Fatal("missing verifier", err)
	}
	source := prior.SourceAttemptID
	var origin db.InboxRequest
	rows, _ := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, d.SourceRoomID)
	for _, row := range rows {
		if row.MessageID == d.SourceMessageID {
			origin = row
		}
	}
	if origin.RequestID == "" {
		t.Fatal("missing source authorization")
	}
	if scenario != "offline runner" {
		if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "verifier", DependencyPreparation: func() *task.DependencyPreparationRuntime {
			if !preparation || scenario == "old runner" {
				return nil
			}
			return &task.DependencyPreparationRuntime{Policy: task.PHPPreparationPolicy, CheckedAt: time.Now().UTC()}
		}()}, time.Minute); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := runnerStore.RegisterOrUpdateHeartbeat(ctx, &runner.RunnerInfo{ID: "verifier", Status: runner.StatusOffline}); err != nil {
			t.Fatal(err)
		}
	}
	// Recreate the service as a separate chat-worker process: readiness is in
	// the shared runner store, never in the API process's private map.
	s.runnerSvc = runner.NewService(runnerStore, store, nil)
	s.runnerSvc.SetEventBus(runner.NewEventBus())
	if scenario != "no account" && scenario != "legacy no account" {
		account, err := agent.CreateProviderAccount(origin.OwnerID, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		home, _ := agent.ProviderAccountHome(origin.OwnerID, account.ID)
		if err := os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte("fixture-only-credentials"), 0600); err != nil {
			t.Fatal(err)
		}
		metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", account.ID, "account.json")
		raw, _ := os.ReadFile(metaPath)
		var meta map[string]any
		json.Unmarshal(raw, &meta)
		meta["state"] = "verified"
		raw, _ = json.Marshal(meta)
		os.WriteFile(metaPath, raw, 0600)
		if scenario == "busy account" {
			t.Setenv("CUAN_ACCOUNT_MAX_SESSIONS", "1")
			release, err := agent.TryLeaseProviderAccount(origin.OwnerID, account.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
		}
	}
	if scenario == "cancelled" {
		d.Status = "cancelled"
	}
	if scenario == "wrong owner" {
		origin.OwnerID = "another-owner"
	}
	if scenario == "changed source" {
		d.CommitSHA = strings.Repeat("c", 40)
	}
	if err := store.CreateTask(ctx, &task.Task{ID: "capacity-busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatal(err)
	}
	before := len(d.Attempts)
	want := scenario == "ready" || scenario == "recovery quota" || scenario == "legacy" || scenario == "legacy path" || scenario == "legacy recovery"
	if legacy {
		assessment := inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "verification", Finding: "Snapshot unavailable", Explanation: "The saved implementation still needs independent verification.", Revision: "Verify the retained source using an available snapshot.", ManagerAction: "replan", ManagerReason: "Retry verification with the same source."}
		if _, err := s.saveReviewAssessment(ctx, d, q, assessment); err != nil {
			t.Fatal(err)
		}
		s.orchestrateBlockedInboxTasks(ctx)
		if !want {
			latest, err := s.taskSvc.LatestLaunch(ctx, d.ID)
			if err != nil || latest.ID != job.ID || latest.State != "stopped" {
				t.Fatalf("verification without capacity reopened execution: %+v %v", latest, err)
			}
		}
	} else if got := s.recoverSourceVerifier(ctx, d, origin); got != want {
		runtime := s.runnerSvc.DependencyPreparationRuntime(ctx, d.LatestAttempt.RunnerID)
		_, sourceErr := task.ValidateVerificationSource(ctx, store, &d.Task, d.LatestAttempt.ID)
		t.Fatalf("recovery=%v scenario=%s setup=%v infrastructure=%v runtime=%+v source=%v status=%s latest=%+v", got, scenario, task.PHPPreparationStoppedVerification(d.LatestAttempt, d.Activities), task.InspectionInfrastructureFailure(d.LatestAttempt, d.Activities), runtime, sourceErr, d.Status, d.LatestAttempt)
	}
	if !want {
		return
	}
	for i := 0; i < 2; i++ {
		if !s.recoverSourceVerifier(ctx, d, origin) {
			t.Fatal("lost idempotent pending recovery")
		}
	}
	queued, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRecoveryRequestID(d.ID, commit)))
	if err != nil || queued.State != "queued" {
		t.Fatal("missing durable recovery", err)
	}
	if legacy && !strings.Contains(queued.Revision, "already executed and passed the registered project check suite") {
		t.Fatal("typed recovery lost the original runner verification evidence")
	}
	proof, err := task.VerificationIntentForLaunch(&d.Task, queued)
	if err != nil || proof.RecoveryCause != cause || proof.RecoveryAttemptID != parent || proof.SourceAttemptID != source || proof.SourceCommit != commit || proof.RuntimeFingerprint != "" {
		t.Fatal("recovery changed source or cause", err)
	}
	current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	validate := task.ValidateVerificationCapacityRecovery
	if managedPHP {
		validate = task.ValidateVerificationPHPRecovery
	} else if preparation {
		validate = task.ValidateVerificationPreparationRecovery
	} else if snapshot {
		validate = task.ValidateVerificationSnapshotRecovery
	}
	if err := validate(ctx, store, &d.Task, proof, current.Activities); err != nil {
		t.Fatal("native admission receipt lost", err)
	}
	for _, fault := range []string{"agent receipt", "wrong owner receipt", "future receipt", "old receipt", "missing receipt", "wrong policy receipt"} {
		var events []*task.TaskActivity
		for _, event := range current.Activities {
			copyEvent := *event
			if event.ActivityType == task.ActivityVerificationCapacityRecovery || event.ActivityType == task.ActivityVerificationPreparationRecovery || event.ActivityType == task.ActivityVerificationSnapshotRecovery || event.ActivityType == task.ActivityVerificationPHPRecovery {
				if fault == "missing receipt" {
					continue
				}
				var receipt task.VerificationCapacity
				json.Unmarshal([]byte(event.Message), &receipt)
				switch fault {
				case "wrong policy receipt":
					receipt.PreparationPolicy = "invalid-policy"
				case "agent receipt":
					copyEvent.Author = "agent"
				case "wrong owner receipt":
					receipt.OwnerID = "different"
				case "future receipt":
					receipt.CheckedAt = time.Now().Add(time.Hour)
				case "old receipt":
					receipt.CheckedAt = d.LatestAttempt.FinishedAt.Add(-time.Second)
				}
				raw, _ := json.Marshal(receipt)
				copyEvent.Message = string(raw)
			}
			events = append(events, &copyEvent)
		}
		if validate(ctx, store, &d.Task, proof, events) == nil {
			t.Fatal("invalid admission evidence accepted", fault)
		}
	}
	if len(current.Attempts) != before || current.CommitSHA != commit {
		t.Fatal("queue bypassed lane or changed result")
	}
	if err := store.DeleteTask(ctx, "capacity-busy"); err != nil {
		t.Fatal(err)
	}
	recoveryLaunch, err := store.(task.LaunchStore).ClaimLaunch(ctx, time.Now(), "capacity-recovery", queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := s.taskSvc.CreateAttempt(ctx, d.ID, "owner", task.CreateAttemptRequest{RunnerID: "verifier", AgentName: d.AssignedAgent, RequestID: queued.RequestID, OwnerAuthorized: true})
	if err != nil {
		t.Fatal(err)
	}
	if preparation || managedPHP {
		old, err := s.runnerSvc.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "old-verifier"}, time.Minute)
		if err != nil || old.Claimed {
			t.Fatal("old runner claimed changed preparation policy", err)
		}
	}
	claim, err := s.runnerSvc.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "verifier", SupportsManagedPHPVerification: managedPHP, SupportsManagedPHPRuntimePath: managedPHP}, time.Minute)
	if err != nil || !claim.Claimed || claim.Verification == nil || !claim.PublicationLimits.ReadOnlyRepository || !claim.PublicationLimits.DenyDeploy || !claim.PublicationLimits.DenyPush {
		t.Fatal("claim lost original verifier scope", err)
	}
	completion := runner.CompleteAttemptRequest{RunnerID: "verifier", Status: task.AttemptStatusSucceeded, ExitCode: 0, VerifiedSourceCommit: commit, AgentReportRequired: true, AgentReportConfirmed: true, RepositoryVerification: &runner.RepositoryVerification{Baseline: strings.Repeat("b", 64), Final: strings.Repeat("b", 64)}}
	if managedPHP {
		if claim.PHPVerificationVersion != task.ManagedVerificationPHPVersion {
			t.Fatal("recovery lost the configured PHP runtime")
		}
		completion.PHPVerificationVersion = claim.PHPVerificationVersion
		completion.PHPVerificationDelivery = task.ManagedPHPPathDelivery
	}
	if scenario == "recovery quota" {
		completion.Status = task.AttemptStatusFailed
		completion.ExitCode = 75
		completion.ErrorMessage = "The AI provider reported a usage limit. The run was stopped; saved work is preserved."
	}
	if scenario == "legacy recovery" {
		// Simulate the historical runner that prepared PHP but completed without
		// putting it on the agent's PATH. New runners cannot emit that completion.
		previous, err := store.GetAttempt(ctx, recovered.ID)
		if err != nil {
			t.Fatal(err)
		}
		finished := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Second)
		previous.Status, previous.FinishedAt = task.AttemptStatusSucceeded, &finished
		if err := store.UpdateAttempt(ctx, previous); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: "Read-only source check", PHPVerificationVersion: task.ManagedVerificationPHPVersion})
		if err := store.CreateActivity(ctx, &task.TaskActivity{
			ID: "verification:" + previous.ID, TaskID: d.ID, AttemptID: &previous.ID,
			ActivityType: task.ActivityTypeRunnerVerification, Author: previous.RunnerID,
			Message: string(raw), CreatedAt: finished,
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.taskSvc.FinishLaunch(ctx, recoveryLaunch.ID, recoveryLaunch.LeaseToken, "stopped", time.Now().UTC(), ""); err != nil {
			t.Fatal(err)
		}
		current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		current.Status = task.TaskStatusBlocked
		if err := store.UpdateTask(ctx, &current.Task); err != nil {
			t.Fatal(err)
		}
		if _, err := s.saveReviewAssessment(ctx, current, q, inboxReviewEvaluation{
			Decision: "revise", RemainingWork: "verification", Explanation: "The agent used the host PHP.",
			Revision: "Inspect the same installation with managed PHP 8.4.",
		}); err != nil {
			t.Fatal(err)
		}
		if !s.recoverSourceVerifier(ctx, current, origin) {
			t.Fatal("legacy misrouted PHP attempt stranded the saved verification")
		}
		retryID := task.VerificationRecoveryRequestID(d.ID, commit, previous.ID)
		retry, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, retryID))
		if err != nil || retry == nil || (retry.State != "queued" && retry.State != "claimed" && retry.State != "started") {
			t.Fatalf("missing one-time delivery repair: launch=%+v err=%v", retry, err)
		}
		next, err := task.VerificationIntentForLaunch(&d.Task, retry)
		if err != nil || next.RecoveryAttemptID != previous.ID || next.SourceCommit != commit || next.SourceAttemptID != source {
			t.Fatal("delivery repair changed the verified source or history", err)
		}
		return
	}
	_, err = s.runnerSvc.Complete(ctx, recovered.ID, completion)
	if err != nil {
		t.Fatal(err)
	}
	current, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	old, _ := store.GetAttempt(ctx, parent)
	expectedStatus := task.TaskStatusReview
	if scenario == "recovery quota" {
		expectedStatus = task.TaskStatusBlocked
	}
	if old.Status != failure.Status || current.Status != expectedStatus || current.LatestAttempt.ID != recovered.ID {
		t.Fatalf("recovery rewrote history or bypassed review: previous=%s task=%s latest=%s", old.Status, current.Status, current.LatestAttempt.ID)
	}
	if managedPHP && task.AttemptVerificationEvidence(current).PHPVerificationVersion != task.ManagedVerificationPHPVersion {
		t.Fatal("recovery did not record the verified runtime")
	}
	if s.recoverSourceVerifier(ctx, current, origin) {
		t.Fatal("chained capacity recovery")
	}
}

func TestVerificationReportingAndTransportRecovery(t *testing.T) {
	for _, cause := range []string{"reporting_timeout", "provider_transport"} {
		t.Run(cause, func(t *testing.T) {
			s, d, q := stalledReviewFixture(t, "completed")
			ctx := context.Background()
			verificationFollowupQueueContract(t, s, d, q)
			store := s.taskSvc.Store()
			_ = store.DeleteTask(ctx, "busy")
			_ = store.DeleteTask(ctx, "phase-blocker")
			d, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
			job, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, d.LatestAttempt.ID)))
			if err != nil {
				t.Fatal(err)
			}
			claimedJob, err := store.(task.LaunchStore).ClaimLaunch(ctx, time.Now(), "recovery-fixture", job.ID)
			if err != nil {
				t.Fatal(err)
			}
			a, err := s.taskSvc.CreateAttempt(ctx, d.ID, "owner", task.CreateAttemptRequest{RunnerID: "verifier", AgentName: d.AssignedAgent, RequestID: job.RequestID, OwnerAuthorized: true})
			if err != nil {
				t.Fatal(err)
			}
			runnerStore := runner.NewMemoryStore(store)
			s.runnerSvc = runner.NewService(runnerStore, store, nil)
			s.runnerSvc.SetEventBus(runner.NewEventBus())
			if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "verifier"}, time.Minute); err != nil {
				t.Fatal(err)
			}
			if _, err := s.runnerSvc.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "verifier"}, time.Minute); err != nil {
				t.Fatal(err)
			}
			if att, err := store.GetAttempt(ctx, a.ID); err == nil && att != nil {
				started := time.Now().UTC().Add(-10 * time.Second)
				att.StartedAt = &started
				_ = store.UpdateAttempt(ctx, att)
			}
			completion := runner.CompleteAttemptRequest{
				RunnerID:     "verifier",
				Status:       task.AttemptStatusFailed,
				ExitCode:     1,
				ErrorMessage: "model execution failed: stream failed: unexpected EOF",
			}
			if cause == "reporting_timeout" {
				completion.ExitCode = 124
				completion.ErrorMessage = task.InspectionReportingTimeout
				completion.RepositoryVerification = &runner.RepositoryVerification{
					Baseline: strings.Repeat("b", 64),
					Final:    strings.Repeat("b", 64),
				}
			}
			if _, err := s.runnerSvc.Complete(ctx, a.ID, completion); err != nil {
				t.Fatal(err)
			}
			if err := s.taskSvc.FinishLaunch(ctx, job.ID, claimedJob.LeaseToken, "stopped", time.Now().UTC(), ""); err != nil {
				t.Fatal(err)
			}
			d, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
			var origin db.InboxRequest
			rows, _ := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, d.SourceRoomID)
			for _, row := range rows {
				if row.MessageID == d.SourceMessageID {
					origin = row
				}
			}
			account, err := agent.CreateProviderAccount(origin.OwnerID, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			home, _ := agent.ProviderAccountHome(origin.OwnerID, account.ID)
			if err := os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte("fixture-only-credentials"), 0600); err != nil {
				t.Fatal(err)
			}
			metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", account.ID, "account.json")
			raw, _ := os.ReadFile(metaPath)
			var meta map[string]any
			_ = json.Unmarshal(raw, &meta)
			meta["state"] = "verified"
			raw, _ = json.Marshal(meta)
			_ = os.WriteFile(metaPath, raw, 0600)
			if err := store.CreateTask(ctx, &task.Task{ID: "capacity-busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
				t.Fatal(err)
			}

			if !s.recoverSourceVerifier(ctx, d, origin) {
				t.Fatalf("expected recoverSourceVerifier to succeed for cause=%s", cause)
			}
			queued, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRecoveryRequestID(d.ID, d.CommitSHA)))
			if err != nil || queued == nil || queued.State != "queued" {
				t.Fatalf("missing queued recovery launch for cause=%s: launch=%+v err=%v", cause, queued, err)
			}
			proof, err := task.VerificationIntentForLaunch(&d.Task, queued)
			if err != nil || proof.RecoveryCause != cause || proof.RecoveryAttemptID != a.ID {
				t.Fatalf("unexpected recovery intent for cause=%s: proof=%+v err=%v", cause, proof, err)
			}
			current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if cause == "provider_transport" {
				if err := task.ValidateVerificationTransportRecovery(ctx, store, &d.Task, proof, current.Activities); err != nil {
					t.Fatalf("ValidateVerificationTransportRecovery failed: %v", err)
				}
			} else {
				if err := task.ValidateVerificationReportingRecovery(ctx, store, &d.Task, proof, current.Activities); err != nil {
					t.Fatalf("ValidateVerificationReportingRecovery failed: %v", err)
				}
			}
		})
	}
}

func TestVerificationCapacityValidationAllowsBYOKAccount(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	now := time.Now().UTC()
	started := now.Add(-15 * time.Second)
	finished := now.Add(-5 * time.Second)
	exitCode := 124
	roomID := "88888888-8888-4888-8888-888888888890"
	instrHash := task.LaunchInstructionsHash("")
	verifHash := strings.Repeat("c", 64)
	taskObj := &task.Task{ID: "task-byok", ProjectID: "proj-1", SourceRoomID: roomID, Status: task.TaskStatusBlocked}
	if err := store.CreateTask(ctx, taskObj); err != nil {
		t.Fatal(err)
	}
	baseProof := &task.VerificationIntent{
		OwnerID:                "owner-1",
		RoomID:                 roomID,
		SourceRequestID:        "src-req-byok",
		AssessmentRequestID:    "assess-req-byok",
		SourceCommit:           strings.Repeat("a", 40),
		SourceAttemptID:        "att-source",
		InstructionsHash:       instrHash,
		SourceVerificationHash: verifHash,
	}
	rawBaseProof, _ := json.Marshal(baseProof)
	parentReqID := task.VerificationRequestID("task-byok", baseProof.SourceCommit, baseProof.SourceAttemptID)
	launchID := task.LaunchID("task-byok", parentReqID)
	if _, err := store.SaveLaunch(ctx, task.TaskLaunch{
		ID:               launchID,
		TaskID:           "task-byok",
		RequestID:        parentReqID,
		ProjectID:        "proj-1",
		OwnerID:          "owner-1",
		RoomID:           roomID,
		SourceRequestID:  "src-req-byok",
		AgentID:          "agent_cuan",
		InstructionsHash: instrHash,
		Revision:         task.VerificationIntentMarker + string(rawBaseProof) + "\nScope: read-only",
		State:            "queued",
		CreatedAt:        started.Add(-2 * time.Second),
		AvailableAt:      started.Add(-2 * time.Second),
		ExpiresAt:        now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimLaunch(ctx, now, "byok-claim", launchID); err != nil {
		t.Fatal(err)
	}
	tSvc := task.NewService(store, nil)
	parent, err := tSvc.CreateAttempt(ctx, "task-byok", "owner-1", task.CreateAttemptRequest{
		RunnerID:        "verifier",
		AgentName:       "agent_cuan",
		RequestID:       parentReqID,
		OwnerAuthorized: true,
	})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	parent.Status = task.AttemptStatusFailed
	parent.ExitCode = &exitCode
	parent.ErrorMessage = task.InspectionReportingTimeout
	parent.StartedAt = &started
	parent.FinishedAt = &finished
	if err := store.UpdateAttempt(ctx, parent); err != nil {
		t.Fatal(err)
	}
	rawRepo, _ := json.Marshal(struct {
		Baseline string `json:"baseline"`
		Final    string `json:"final"`
	}{Baseline: strings.Repeat("b", 64), Final: strings.Repeat("b", 64)})
	rawVerif, _ := json.Marshal(task.RunnerVerificationRecord{})
	rawReceipt, _ := json.Marshal(task.VerificationCapacity{
		OwnerID:   "owner-1",
		AccountID: "byok_opencode",
		CheckedAt: finished.Add(time.Second),
	})
	events := []*task.TaskActivity{
		{ID: "repository-observation:" + parent.ID, TaskID: "task-byok", AttemptID: &parent.ID, ActivityType: "repository_scope_observed", Author: "verifier", NewStatus: task.AttemptStatusFailed, Message: string(rawRepo), CreatedAt: finished},
		{ID: "verification:" + parent.ID, TaskID: "task-byok", AttemptID: &parent.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: "verifier", Message: string(rawVerif), CreatedAt: finished},
		{ID: "attempt-transition", TaskID: "task-byok", AttemptID: &parent.ID, ActivityType: task.ActivityTypeAttempt, Author: "verifier", OldStatus: task.TaskStatusDoing, NewStatus: task.TaskStatusBlocked, Message: "selesai dengan status 'failed' (exit code: 124, durasi: 10s)", CreatedAt: finished},
		{ID: "reporting-recovery:" + parent.ID, TaskID: "task-byok", AttemptID: &parent.ID, ActivityType: task.ActivityVerificationReportingRecovery, Author: "coordinator", NewStatus: "ready", Message: string(rawReceipt), CreatedAt: finished.Add(2 * time.Second)},
	}
	proof := *baseProof
	proof.RecoveryAttemptID = parent.ID
	proof.RecoveryCause = "reporting_timeout"
	if err := task.ValidateVerificationReportingRecovery(ctx, store, taskObj, &proof, events); err != nil {
		t.Fatalf("expected byok_ account receipt to validate, got: %v", err)
	}
}
