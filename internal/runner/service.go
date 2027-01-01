package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/taskfsm"
)

type ProjectFinder interface {
	Get(ctx context.Context, id string) (*project.ProjectResponse, error)
	TaskContext(ctx context.Context, id, instructions string) (*project.ProjectResponse, error)
}

type RunnerService struct {
	store           Store
	taskStore       task.Store
	projectFinder   ProjectFinder
	dodEvaluator    *DoDEvaluator
	chatNotifier    BusinessChatNotifier
	eventBus        *EventBus
	steerMu         sync.Mutex
	pendingSteering map[string][]SteeringDirective
	steerHandlers   map[string]func(attemptID, prompt string) error
	cancelMu        sync.Mutex
	pendingCancels  map[string]bool
	cancelHandlers  map[string]func(attemptID string) error
}

func NewService(store Store, taskStore task.Store, projectFinder ...ProjectFinder) *RunnerService {
	var pf ProjectFinder
	if len(projectFinder) > 0 {
		pf = projectFinder[0]
	}
	return &RunnerService{
		store:           store,
		taskStore:       taskStore,
		projectFinder:   pf,
		dodEvaluator:    NewDoDEvaluator(),
		eventBus:        GlobalEventBus,
		pendingSteering: make(map[string][]SteeringDirective),
		steerHandlers:   make(map[string]func(attemptID, prompt string) error),
		pendingCancels:  make(map[string]bool),
		cancelHandlers:  make(map[string]func(attemptID string) error),
	}
}

func (s *RunnerService) SetProjectFinder(f ProjectFinder) {
	s.projectFinder = f
}

func (s *RunnerService) SetDoDEvaluator(eval *DoDEvaluator) {
	s.dodEvaluator = eval
}

func (s *RunnerService) SetChatNotifier(notifier BusinessChatNotifier) {
	s.chatNotifier = notifier
}

func (s *RunnerService) SetEventBus(bus *EventBus) {
	s.eventBus = bus
}

// EventBus returns the registered EventBus, or nil if none is set.
func (s *RunnerService) EventBus() *EventBus {
	return s.eventBus
}

// Store returns the underlying runner store.
func (s *RunnerService) Store() Store {
	return s.store
}

// ValidateTaskTransition checks if a task status transition is permitted by the state machine.
func (s *RunnerService) ValidateTaskTransition(fromStatus, toStatus string) error {
	fromState, err := taskfsm.FromCuanTaskStatus(fromStatus)
	if err != nil {
		return err
	}
	toState, err := taskfsm.FromCuanTaskStatus(toStatus)
	if err != nil {
		return err
	}
	return taskfsm.ValidateTransition(fromState, toState)
}

// Heartbeat processes heartbeat and lease renewal from a runner daemon.
func (s *RunnerService) Heartbeat(ctx context.Context, req HeartbeatRequest, leaseDuration time.Duration) (*HeartbeatResponse, error) {
	if req.RunnerID == "" {
		return nil, fmt.Errorf("runner_id is required")
	}

	info := &RunnerInfo{
		ID:               req.RunnerID,
		Name:             req.RunnerID,
		Hostname:         req.Hostname,
		CurrentAttemptID: req.CurrentAttemptID,
		CPUPercent:       req.CPUPercent,
		MemoryUsedBytes:  req.MemoryUsedBytes,
		MemoryTotalBytes: req.MemoryTotalBytes,
		DiskUsedBytes:    req.DiskUsedBytes,
		DiskTotalBytes:   req.DiskTotalBytes,
	}
	if req.CurrentAttemptID != "" {
		info.Status = StatusBusy
	} else {
		info.Status = StatusIdle
	}

	if req.DependencyPreparation.Fresh(time.Now()) {
		copy := *req.DependencyPreparation
		info.RuntimeEvidence.DependencyPreparation = &copy
	}
	if req.BrowserRuntime.Fresh(time.Now()) {
		copy := *req.BrowserRuntime
		info.RuntimeEvidence.BrowserRuntime = &copy
	}
	if req.ScopeAudit.Fresh(time.Now()) {
		copy := *req.ScopeAudit
		info.RuntimeEvidence.ScopeAudit = &copy
	}
	if err := s.store.RegisterOrUpdateHeartbeat(ctx, info); err != nil {
		return nil, err
	}

	shouldCancel := false
	var canceledIDs []string
	var extendedDeadlines map[string]time.Time
	activeProgressSet := make(map[string]bool, len(req.ActiveProgressAttemptIDs))
	for _, id := range req.ActiveProgressAttemptIDs {
		if id != "" {
			activeProgressSet[id] = true
		}
	}
	deadlineExtension := task.ProgressIdleTimeout() + leaseDuration
	if deadlineExtension < 2*leaseDuration {
		deadlineExtension = 2 * leaseDuration
	}
	maxCeiling := task.MaxAdaptiveExecutionTimeout()

	attemptIDsToCheck := req.ActiveAttemptIDs
	if len(attemptIDsToCheck) == 0 && req.CurrentAttemptID != "" {
		attemptIDsToCheck = []string{req.CurrentAttemptID}
	}
	for _, attID := range attemptIDsToCheck {
		if attID == "" {
			continue
		}
		var (
			canceled         bool
			extendedDeadline *time.Time
			err              error
		)
		if renewer, ok := s.store.(ActivityLeaseRenewer); ok {
			canceled, extendedDeadline, err = renewer.RenewLeaseWithActivity(ctx, attID, req.RunnerID, leaseDuration, activeProgressSet[attID], deadlineExtension, maxCeiling)
		} else {
			canceled, err = s.store.RenewLease(ctx, attID, req.RunnerID, leaseDuration)
		}
		if extendedDeadline != nil {
			if extendedDeadlines == nil {
				extendedDeadlines = make(map[string]time.Time)
			}
			extendedDeadlines[attID] = *extendedDeadline
		}
		s.cancelMu.Lock()
		pendingCancel := s.pendingCancels != nil && s.pendingCancels[attID]
		if pendingCancel {
			delete(s.pendingCancels, attID)
		}
		s.cancelMu.Unlock()
		if err != nil && !errors.Is(err, task.ErrAttemptFinal) {
			// A transient database/connection error during a 3s heartbeat must
			// never instruct a healthy detached worker to SIGKILL itself.
			log.Printf("[RunnerService] transient lease renewal error for attempt %s runner %s: %v", attID, req.RunnerID, err)
			continue
		}
		if errors.Is(err, task.ErrAttemptFinal) || canceled || pendingCancel {
			shouldCancel = true
			canceledIDs = append(canceledIDs, attID)
		}
	}

	s.steerMu.Lock()
	var directives []SteeringDirective
	for _, attID := range attemptIDsToCheck {
		if pending, ok := s.pendingSteering[attID]; ok && len(pending) > 0 {
			directives = append(directives, pending...)
			delete(s.pendingSteering, attID)
		}
	}
	s.steerMu.Unlock()

	return &HeartbeatResponse{
		Status:             "ok",
		LeaseDurationSec:   int(leaseDuration.Seconds()),
		ShouldCancel:       shouldCancel,
		CanceledAttemptIDs: canceledIDs,
		SteeringDirectives: directives,
		ExtendedDeadlines:  extendedDeadlines,
	}, nil
}

// RegisterCancelHandler connects an in-process or local runner's cancel dispatcher.
func (s *RunnerService) RegisterCancelHandler(runnerID string, handler func(attemptID string) error) {
	s.cancelMu.Lock()
	defer s.cancelMu.Unlock()
	s.cancelHandlers[runnerID] = handler
}

// CancelAttempt delivers a cancellation directive immediately to the runner or queues it for heartbeat.
func (s *RunnerService) CancelAttempt(ctx context.Context, attemptID string) error {
	s.cancelMu.Lock()
	if s.pendingCancels == nil {
		s.pendingCancels = make(map[string]bool)
	}
	s.pendingCancels[attemptID] = true
	handlers := make([]func(attemptID string) error, 0, len(s.cancelHandlers))
	for _, h := range s.cancelHandlers {
		handlers = append(handlers, h)
	}
	s.cancelMu.Unlock()

	for _, h := range handlers {
		_ = h(attemptID)
	}
	return nil
}

// RegisterSteerHandler connects an in-process or local runner's steering dispatcher.
func (s *RunnerService) RegisterSteerHandler(runnerID string, handler func(attemptID, prompt string) error) {
	s.steerMu.Lock()
	defer s.steerMu.Unlock()
	s.steerHandlers[runnerID] = handler
}

// Steer injects an interactive steering prompt into the active attempt's agent process stdin,
// or queues it for runner heartbeat dispatch, or performs a graceful fallback to a follow-up comment.
func (s *RunnerService) Steer(ctx context.Context, attemptID string, req SteerAttemptRequest) (*SteerAttemptResponse, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, errors.New("prompt is required")
	}

	att, err := s.taskStore.GetAttempt(ctx, attemptID)
	if err != nil {
		return nil, fmt.Errorf("attempt %s: %w", attemptID, err)
	}
	if att == nil {
		return nil, fmt.Errorf("%w: %s", task.ErrAttemptNotFound, attemptID)
	}

	author := req.Author
	if author == "" {
		author = "user"
	}

	// If attempt is not running, gracefully fallback by recording a queued follow-up activity on the task
	if att.Status != task.AttemptStatusRunning {
		if err := s.taskStore.CreateActivity(ctx, &task.TaskActivity{
			TaskID:       att.TaskID,
			AttemptID:    &attemptID,
			ActivityType: task.ActivityTypeComment,
			Author:       author,
			Message:      fmt.Sprintf("[Follow-up Prompt] %s", req.Prompt),
			CreatedAt:    time.Now().UTC(),
		}); err != nil {
			log.Printf("[runner-steer] task=%s attempt=%s record queued follow-up failed: %v", att.TaskID, attemptID, err)
		}
		return &SteerAttemptResponse{
			Status:   "queued",
			Fallback: true,
			Message:  "Attempt is not running; prompt recorded as queued follow-up on task.",
		}, nil
	}

	// Try immediate delivery if a direct steer handler is registered for this runner
	s.steerMu.Lock()
	handler, hasHandler := s.steerHandlers[att.RunnerID]
	s.steerMu.Unlock()

	if hasHandler && handler != nil {
		if hErr := handler(attemptID, req.Prompt); hErr == nil {
			if err := s.taskStore.CreateActivity(ctx, &task.TaskActivity{
				TaskID:       att.TaskID,
				AttemptID:    &attemptID,
				ActivityType: task.ActivityTypeComment,
				Author:       author,
				Message:      fmt.Sprintf("[Interactive Steering] %s", req.Prompt),
				CreatedAt:    time.Now().UTC(),
			}); err != nil {
				log.Printf("[runner-steer] task=%s attempt=%s record delivered steering failed: %v", att.TaskID, attemptID, err)
			}
			return &SteerAttemptResponse{
				Status:   "delivered",
				Fallback: false,
				Message:  "Steering instruction injected to active agent process stdin.",
			}, nil
		}
	}

	// Queue for next heartbeat dispatch to runner
	s.steerMu.Lock()
	s.pendingSteering[attemptID] = append(s.pendingSteering[attemptID], SteeringDirective{
		AttemptID: attemptID,
		Prompt:    req.Prompt,
		Author:    author,
	})
	s.steerMu.Unlock()

	if err := s.taskStore.CreateActivity(ctx, &task.TaskActivity{
		TaskID:       att.TaskID,
		AttemptID:    &attemptID,
		ActivityType: task.ActivityTypeComment,
		Author:       author,
		Message:      fmt.Sprintf("[Interactive Steering Queued] %s", req.Prompt),
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		log.Printf("[runner-steer] task=%s attempt=%s record queued steering failed: %v", att.TaskID, attemptID, err)
	}

	return &SteerAttemptResponse{
		Status:   "delivered",
		Fallback: false,
		Message:  "Steering instruction queued for active runner.",
	}, nil
}

type preferredTaskClaimKey struct{}
type verificationTransportClaimKey struct{}
type preferredExternalRunnerKey struct{}

// WithPreferredExternalRunner identifies the configured external runner whose
// isolated code executions should not block local code claims on the same project.
func WithPreferredExternalRunner(ctx context.Context, runnerID string) context.Context {
	return context.WithValue(ctx, preferredExternalRunnerKey{}, strings.TrimSpace(runnerID))
}

// WithExternalVerification restricts snapshot claims on a runner without
// access to the server filesystem to transferable verification work.
func WithExternalVerification(ctx context.Context, supported bool, projectID string) context.Context {
	return context.WithValue(ctx, verificationTransportClaimKey{}, externalVerification{supported: supported, projectID: projectID})
}

type externalVerification struct {
	supported bool
	projectID string
}

type codeClaimGraceKey struct{}

type codeClaimGrace struct {
	project string
	cutoff  time.Time
}

// WithCodeClaimGrace gives a configured remote runner first refusal on new
// implementation attempts. Old attempts and other lanes remain claimable.
func WithCodeClaimGrace(ctx context.Context, projectID string, cutoff time.Time) context.Context {
	return context.WithValue(ctx, codeClaimGraceKey{}, codeClaimGrace{projectID, cutoff})
}

// Claim attempts to acquire the next queued task attempt for the runner.
func (s *RunnerService) Claim(ctx context.Context, req ClaimTaskRequest, leaseDuration time.Duration) (retResp *ClaimTaskResponse, retErr error) {
	if req.RunnerID == "" {
		return nil, fmt.Errorf("runner_id is required")
	}

	claimCtx := context.WithValue(ctx, verificationFinalizationClaimKey{}, req.SupportsVerificationFinalization)
	claimCtx = context.WithValue(claimCtx, dependencyPreparationClaimKey{}, s.DependencyPreparationRuntime(ctx, req.RunnerID) != nil)
	claimCtx = context.WithValue(claimCtx, managedPHPClaimKey{}, req.SupportsManagedPHPRuntimePath)
	claimCtx = context.WithValue(claimCtx, nativeReleaseClaimKey{}, req.SupportsNativeRelease)
	claimCtx = context.WithValue(claimCtx, liveInspectionClaimKey{}, req.SupportsLiveInspection && req.SupportsNativeVisualVerification)
	claimCtx = context.WithValue(claimCtx, liveInspectionRecoveryClaimKey{}, req.SupportsLiveInspectionRecovery)
	claimCtx = context.WithValue(claimCtx, currentOutcomeClaimKey{}, req.SupportsCurrentOutcomeInspection)
	claimCtx = context.WithValue(claimCtx, evidenceRevalidationClaimKey{}, req.SupportsEvidenceRevalidation)
	if req.PreferredTaskID != "" {
		claimCtx = context.WithValue(claimCtx, preferredTaskClaimKey{}, req.PreferredTaskID)
	}
	att, t, err := s.store.ClaimNextQueuedAttempt(claimCtx, req.RunnerID, leaseDuration, req.AvailableLanes)
	if err != nil {
		return nil, fmt.Errorf("claim attempt: %w", err)
	}

	if att == nil || t == nil {
		return &ClaimTaskResponse{Claimed: false}, nil
	}

	claimReleased := false
	defer func() {
		if claimReleased || retErr == nil {
			return
		}
		_, _ = s.Complete(context.WithoutCancel(ctx), att.ID, CompleteAttemptRequest{
			RunnerID:     req.RunnerID,
			Status:       task.AttemptStatusFailed,
			ExitCode:     1,
			ErrorMessage: fmt.Sprintf("claim failed: %v", retErr),
		})
	}()

	fresh, err := s.taskStore.GetTask(ctx, t.ID)
	if err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}
	t = fresh

	var leaseExpires time.Time
	if att.LeaseExpiresAt != nil {
		leaseExpires = *att.LeaseExpiresAt
	}

	limits, err := task.AttemptPublicationPolicy(ctx, s.taskStore, t, att.ID)
	if err != nil {
		return nil, fmt.Errorf("publication policy: %w", err)
	}
	verification, err := task.ValidateVerificationSource(ctx, s.taskStore, t, att.ID)
	if err != nil {
		return nil, fmt.Errorf("verification source: %w", err)
	}
	nativeRelease, err := task.NativeReleaseIntentForAttempt(ctx, s.taskStore, t, att.ID)
	if err != nil {
		claimReleased = true
		_, finishErr := s.Complete(ctx, att.ID, CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: "Native release intent could not be verified; no release execution was started"})
		if finishErr != nil {
			return nil, finishErr
		}
		return nil, err
	}
	if nativeRelease != nil {
		if !req.SupportsNativeRelease {
			return nil, errors.New("runner does not support native release")
		}
		if err := task.ValidateNativeReleaseSource(ctx, s.taskStore, t, nativeRelease); err != nil {
			claimReleased = true
			_, finishErr := s.Complete(ctx, att.ID, CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: "Native release source could not be verified; no release execution was started"})
			if finishErr != nil {
				return nil, finishErr
			}
			return nil, err
		}
	}
	if verification != nil && verification.FinalizeAttemptID != "" && !req.SupportsVerificationFinalization {
		return nil, fmt.Errorf("runner does not support verification finalization")
	}
	inspection, err := task.ValidateLiveInspection(ctx, s.taskStore, t, att.ID)
	if err != nil {
		return nil, fmt.Errorf("live result inspection cannot be claimed: %w", err)
	}
	if inspection != nil && (!req.SupportsLiveInspection || !req.SupportsNativeVisualVerification) {
		return nil, fmt.Errorf("runner does not support live result inspection")
	}
	if inspection != nil && inspection.PreviousAttemptID != "" && !req.SupportsLiveInspectionRecovery {
		return nil, fmt.Errorf("runner does not support live result inspection recovery")
	}
	if inspection != nil && inspection.Purpose == task.CurrentOutcomeInspection && !req.SupportsCurrentOutcomeInspection {
		return nil, fmt.Errorf("runner does not support current outcome inspection")
	}
	if inspection != nil && inspection.RevalidationKind == task.EvidenceRevalidation && !req.SupportsEvidenceRevalidation {
		return nil, fmt.Errorf("runner does not support evidence revalidation")
	}
	if runtime := s.BrowserRuntime(ctx, req.RunnerID); runtime != nil {
		raw, _ := json.Marshal(runtime)
		if err = s.taskStore.CreateActivity(ctx, &task.TaskActivity{ID: "verification-runtime:" + att.ID, TaskID: t.ID, AttemptID: &att.ID, ActivityType: task.ActivityVerificationRuntime, Author: req.RunnerID, Message: string(raw), CreatedAt: time.Now().UTC()}); err != nil {
			return nil, fmt.Errorf("record verification runtime: %w", err)
		}
	}
	resp := &ClaimTaskResponse{
		NativeRelease:     nativeRelease,
		LiveInspection:    inspection,
		Verification:      verification,
		Claimed:           true,
		PublicationLimits: limits,
		Attempt:           att,
		Task:              t,
		LeaseExpires:      leaseExpires,
		RetryReason:       s.retryReasonForAttempt(ctx, t.ID, att.ID),
	}

	if s.projectFinder != nil && t.ProjectID != "" {
		p, err := s.projectFinder.TaskContext(ctx, t.ProjectID, t.Instructions)
		if err != nil || p == nil {
			// No provider has started. Keep a terminal, attributable failure
			// rather than executing against unrelated current defaults.
			log.Printf("[RunnerService] task=%s project=%s saved project context unavailable: %v", t.ID, t.ProjectID, err)
			claimReleased = true
			_, finishErr := s.Complete(ctx, att.ID, CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: "Saved task project context is unavailable; no provider execution was started"})
			if finishErr != nil {
				return nil, finishErr
			}
			return nil, errors.New("Saved task project context is unavailable")
		}
		shouldRefreshBase := nativeRelease == nil && verification == nil && inspection == nil && p.RepoURL != "" &&
			((t.ExecutionCategory == task.ExecutionCategoryCode && !limits.ReadOnlyRepository) ||
				t.ExecutionCategory == task.ExecutionCategoryReadOnly)
		if shouldRefreshBase {
			if refresher, ok := s.projectFinder.(interface {
				RefreshExecutionBase(context.Context, *project.ProjectResponse) error
			}); ok {
				// Refresh only the registered remote-tracking ref. The runner pins
				// it when resuming its private branch; retained files and commits
				// remain untouched, including unresolved conflict state.
				if err := refresher.RefreshExecutionBase(ctx, p); err != nil {
					claimReleased = true
					_, finishErr := s.Complete(ctx, att.ID, CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: "The registered project baseline could not be refreshed; saved work is preserved and no provider execution was started"})
					if finishErr != nil {
						return nil, finishErr
					}
					return nil, errors.New("Registered project baseline is unavailable")
				}
			}
		}
		resp.ProjectRepo = fmt.Sprintf("%s/%s", p.RepoOwner, p.RepoName)
		resp.RepoOwner = p.RepoOwner
		resp.RepoName = p.RepoName
		resp.RepoURL = p.RepoURL
		resp.DefaultBranch = p.DefaultBranch
		resp.WorkingDir = p.LocalPath
		settings := project.SettingsFromMetadata(p.Metadata)
		// Publication is a declared task stage when the approval says so. Without
		// a declaration the saved project setting still governs the claim, so a
		// frozen approval snapshot is never replaced by current defaults.
		autoDeploy := settings.IsAutoDeployEnabled() && !limits.DenyDeploy
		declared := task.StagesDeclared(t.RequiredStages)
		if declared {
			autoDeploy = task.RequiresPublish(t.RequiredStages) && !limits.DenyDeploy
		}
		// An explicit decision is honoured; the silent default is not imposed on a
		// project with no publication channel. See project.AutoDeployApplies.
		autoDeploy = project.AutoDeployApplies(p.Metadata, declared || settings.AutoDeploy != nil, limits.DenyDeploy, autoDeploy, p.RepoURL, p.LocalPath)
		resp.AutoDeploy = autoDeploy
		resp.Environment = settings.Environment
		resp.DeployScript = project.EffectiveDeployScript(p.Metadata, p.LocalPath)
		resp.DeployBranch = strings.TrimSpace(settings.DeployBranch)
		if resp.DeployBranch == "" {
			resp.DeployBranch = p.DefaultBranch
		}
	}

	if err := s.bindManagedReleaseClaim(ctx, req, resp); err != nil {
		return nil, err
	}

	if !limits.ReadOnlyRepository || verification != nil || inspection != nil {
		env := project.ParseEnvironment(resp.Environment)
		resp.PHPUnitTargets = env["CUAN_VERIFICATION_PHPUNIT_TARGETS"]
		if verification != nil || inspection != nil || resp.PHPUnitTargets != "" {
			resp.PHPVerificationVersion = env[project.VerificationPHPVersionSetting]
		}
	}
	if s.projectFinder != nil && verification != nil && verification.FinalizeAttemptID == "" && resp.PHPVerificationVersion == "" {
		// A project can add the versioned toolchain for already approved checks.
		// Only this runtime selector is read from current settings. Credentials
		// and all execution/publication scope stay bound to the saved task.
		if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
			resp.PHPVerificationVersion = project.ParseEnvironment(project.SettingsFromMetadata(p.Metadata).Environment)[project.VerificationPHPVersionSetting]
		}
	}
	if verification != nil && verification.RecoveryCause == task.VerificationPHPRecoveryCause {
		resp.PHPVerificationVersion = task.ManagedVerificationPHPVersion
	}
	if verification != nil && verification.FinalizeAttemptID != "" {
		resp.Task = &task.Task{ID: t.ID, ProjectID: t.ProjectID, Title: t.Title, SourceRoomID: t.SourceRoomID, ExecutionCategory: t.ExecutionCategory}
		resp.Environment = ""
		resp.PHPUnitTargets = ""
		resp.PHPVerificationVersion = ""
		resp.AutoDeploy = false
		resp.OwnerID = verification.OwnerID
	}
	if inspection != nil {
		resp.Environment = ""
		resp.AutoDeploy = false
	}
	return resp, nil
}

// ReconcileExpiredLeases sweeps expired running attempts and marks them interrupted.
func (s *RunnerService) ReconcileExpiredLeases(ctx context.Context) ([]*task.TaskAttempt, error) {
	return s.store.MarkInterruptedLeases(ctx)
}

func (s *RunnerService) ListRunners(ctx context.Context) ([]*RunnerInfo, error) {
	return s.store.ListRunners(ctx)
}

func (s *RunnerService) GetRunner(ctx context.Context, id string) (*RunnerInfo, error) {
	return s.store.GetRunner(ctx, id)
}

func (s *RunnerService) retryReasonForAttempt(ctx context.Context, taskID, attemptID string) string {
	if s.taskStore == nil || taskID == "" || attemptID == "" {
		return ""
	}
	activities, err := s.taskStore.ListActivities(ctx, taskID)
	if err != nil {
		return ""
	}
	const marker = ". Reason: "
	for i := len(activities) - 1; i >= 0; i-- {
		a := activities[i]
		if a == nil || a.ActivityType != task.ActivityTypeRetried || a.AttemptID == nil || *a.AttemptID != attemptID {
			continue
		}
		if idx := strings.Index(a.Message, marker); idx >= 0 {
			return strings.TrimSpace(a.Message[idx+len(marker):])
		}
	}
	return ""
}
