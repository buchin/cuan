package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// Tool-free review and typed approval paths can observe a handoff write error.
// Ordinary chat turns cannot be replayed after a launch write fails.
type inboxReviewLaunchErrorKey struct{}

type taskLaunchClaimContextKey struct{}

func taskLaunchClaimContext(ctx context.Context) (*task.TaskLaunch, bool) {
	claim, ok := ctx.Value(taskLaunchClaimContextKey{}).(task.TaskLaunch)
	if !ok {
		return nil, false
	}
	return &claim, true
}

func recordInboxReviewLaunchError(ctx context.Context, err error) {
	if observed, ok := ctx.Value(inboxReviewLaunchErrorKey{}).(*error); ok {
		*observed = err
	}
}
func retryableReviewLaunchError(err error) bool {
	return err != nil && !errors.Is(err, task.ErrRequestConflict) && !errors.Is(err, task.ErrInvalidTaskInput) && !errors.Is(err, task.ErrTaskNotFound)
}

// readOnlyLaunchScope is the system-authored envelope for verification and
// inspection turns. Unlike coordinator or reviewer copy, this prefix is written
// by Cuan itself and is a complete publication contract, so a launch carrying it
// must keep its own read-only authority instead of inheriting the task scope.
const readOnlyLaunchScope = "Scope: read-only repository. Do not push. Do not deploy.\n"

func isTypedSystemLaunchRevision(revision string) bool {
	// Only an anchored marker makes a launch typed. A marker quoted later in
	// execution prose (basis continuations, recovery context) is content, and
	// treating it as typed would strip the launch of the task scope and make
	// every intent parser reject it forever.
	return strings.HasPrefix(revision, readOnlyLaunchScope) ||
		task.HasAnchoredIntent(revision, task.VerificationIntentMarker) ||
		task.HasAnchoredIntent(revision, task.LiveInspectionMarker) ||
		task.HasAnchoredIntent(revision, task.NativeReleaseIntentMarker)
}

// publicationAuthorityFor records which text may restrict publication for a
// new launch. Revision is execution feedback: coordinator corrections, reviewer
// prose and owner-turn continuations are all generated copy, so they must never
// become an owner push/deploy ban. Only a typed system envelope carries its own
// scope. Everything else is governed by the task's approved scope alone, which
// is why the returned authority is explicit (never nil) and empty.
func publicationAuthorityFor(typed bool, revision string) *string {
	authority := ""
	if typed {
		authority = revision
	}
	return &authority
}

func earlierTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

const (
	continuationBindingHeader = "Binding approved continuation:\n"
	continuationFeedbackLabel = "\n\nAutomatic correction feedback:\n"
)

// boundContinuationRevision composes the approved scope and this turn's
// correction feedback inside the launch store limit.
//
// Both halves are written by the platform, so the store must never reject its
// own continuation. Concatenating them unbounded did exactly that: production
// logged revision_too_large at 6844 runes against a 6000 limit for a task the
// owner had already approved, the automatic resume failed, and the owner was
// asked to approve the same scope again while the work sat still.
func boundContinuationRevision(basis, feedback string) string {
	limit := task.MaxTaskFeedbackRunes
	room := limit - utf8.RuneCountInString(continuationBindingHeader) - utf8.RuneCountInString(continuationFeedbackLabel)
	if room <= 0 {
		return continuationBindingHeader + continuationFeedbackLabel
	}
	basisRunes, feedbackRunes := []rune(basis), []rune(feedback)
	if len(basisRunes)+len(feedbackRunes) <= room {
		return continuationBindingHeader + basis + continuationFeedbackLabel + feedback
	}
	// The correction feedback is the instruction this turn must follow; it gets
	// up to half the room, and the approved scope takes the rest. Two runes are
	// reserved for the truncation marks added below.
	room -= 2
	feedbackKeep := min(len(feedbackRunes), room/2)
	basisKeep := room - feedbackKeep
	if basisKeep > len(basisRunes) {
		basisKeep = len(basisRunes)
		feedbackKeep = room - basisKeep
	}
	parts := continuationBindingHeader + string(basisRunes[:basisKeep])
	if basisKeep < len(basisRunes) {
		parts += "…"
	}
	parts += continuationFeedbackLabel + string(feedbackRunes[:feedbackKeep])
	if feedbackKeep < len(feedbackRunes) {
		parts += "…"
	}
	return parts
}

// stallLikeAttempt reports whether an attempt ended because the platform
// stopped it for silence or the wall clock (exit 124 watchdog stall or
// adaptive timeout) rather than the work failing on its merits. Cancellation
// never counts: an owner stop must not manufacture backoff for a later resume.
func stallLikeAttempt(a *task.TaskAttempt) bool {
	if a == nil || a.CancelRequested || a.CanceledAt != nil || a.ExitCode == nil || *a.ExitCode != 124 {
		return false
	}
	return task.ProgressStalledAttempt(a) ||
		strings.HasPrefix(a.ErrorMessage, "Execution timed out after adaptive timeout")
}

// stallResumeBackoff spaces automatic resumes after repeated silence deaths.
// One stall resumes immediately — a transient hang after real work should
// not wait. Repeated stalls are a route that keeps hanging: production
// eliminasi attempts died at 60m (wall clock), then 21m, then 21m (watchdog
// ceilings) with each resume leasing again one second after the last, so the
// lane burned hours of spinner silence back to back. The second consecutive
// silence death waits 10m, the third and later 15m, freeing the lane for
// queued work between retries. Attempts already on the detail (plus the
// latest, in case a caller built the detail without it) are ordered newest
// first by attempt number, then creation time.
func stallResumeBackoff(d *task.TaskDetailResponse) time.Duration {
	if d == nil || !stallLikeAttempt(d.LatestAttempt) {
		return 0
	}
	attempts := make([]*task.TaskAttempt, 0, len(d.Attempts)+1)
	seen := map[string]bool{}
	for _, a := range d.Attempts {
		if a == nil {
			continue
		}
		if a.ID != "" {
			if seen[a.ID] {
				continue
			}
			seen[a.ID] = true
		}
		attempts = append(attempts, a)
	}
	if d.LatestAttempt.ID == "" || !seen[d.LatestAttempt.ID] {
		attempts = append(attempts, d.LatestAttempt)
	}
	sort.SliceStable(attempts, func(i, j int) bool {
		if attempts[i].AttemptNumber != attempts[j].AttemptNumber {
			return attempts[i].AttemptNumber > attempts[j].AttemptNumber
		}
		return attempts[i].CreatedAt.After(attempts[j].CreatedAt)
	})
	count := 0
	for _, a := range attempts {
		if !stallLikeAttempt(a) {
			break
		}
		count++
	}
	switch {
	case count <= 1:
		return 0
	case count == 2:
		return 10 * time.Minute
	default:
		return 15 * time.Minute
	}
}

// assignedBrainAccount resolves the provider account bound to an agent.
// The account-side AgentID binding is authoritative in production: the
// agents table has no connection_id column and the SQL repository derives
// ConnectionID only from a legacy conn_ ModelID encoding, so the exact
// connection match silently misses for agents like agent_cuan (memory-store
// fixtures always carry the derived connection and masked this). Fall back
// to the unique account bound to this agent; ambiguity fails closed.
func assignedBrainAccount(owner string, a *db.Agent) *agent.ProviderAccount {
	if a == nil {
		return nil
	}
	if acc, err := agent.ProviderAccountForConnection(owner, a.ID, a.ConnectionID); err == nil && acc != nil {
		return acc
	}
	profiles, err := agent.ListProviderAccounts(owner)
	if err != nil {
		return nil
	}
	var found *agent.ProviderAccount
	for _, acc := range profiles {
		if acc == nil || acc.Legacy || acc.AgentID != a.ID {
			continue
		}
		if found != nil {
			return nil
		}
		found = acc
	}
	return found
}

// assignedBrainRetryAt resolves the brain this task is pinned to and reports
// when its route stops cooling down (account quota window or the latest
// route cooldown, including the Auto key stall/quota records land on). The
// any-brain EarliestHealthyBrainRetryAt cannot express this: with a second
// healthy brain on the account it reports ready now, and a pinned task would
// relaunch into its own cooling brain every cycle.
func (s *Server) assignedBrainRetryAt(ctx context.Context, owner string, d *task.TaskDetailResponse) (time.Time, bool) {
	if s == nil || d == nil || owner == "" || d.AssignedAgent == "" || s.agentRepo == nil {
		return time.Time{}, false
	}
	a, err := s.agentRepo.GetAgentByID(ctx, d.AssignedAgent)
	if err != nil || a == nil {
		return time.Time{}, false
	}
	// The public @cuan identity is a pool facade, not a pin (see
	// assignedAccountForClaim): its bound account cooling down must not
	// park launches when other pool brains can serve the task. Pool timing
	// (EarliestHealthyBrainRetryAt, vision-aware at the call sites) governs
	// facade relaunches instead. Dedicated agents keep the pinned wait.
	if isPublicCuanIdentity(a) {
		return time.Time{}, false
	}
	acc := assignedBrainAccount(owner, a)
	if acc == nil {
		return time.Time{}, false
	}
	now := time.Now().UTC()
	var retryAt time.Time
	consider := func(until time.Time) {
		if until.After(now) && (retryAt.IsZero() || until.After(retryAt)) {
			retryAt = until
		}
	}
	if acc.State == "quota_limited" && acc.QuotaRetryAt != nil {
		consider(*acc.QuotaRetryAt)
	}
	for _, key := range []string{acc.ModelID, agent.NormalizeModelAlias(acc.ModelID), ""} {
		consider(acc.ModelCooldowns[key])
	}
	if retryAt.IsZero() {
		return retryAt, false
	}
	// An assigned account that opted into failover (AllowFailover) does not
	// need its own window waited out when an allowed healthy backup brain can
	// continue the same saved work in the runner. Without this shortcut the
	// pinned cap parked every relaunch for 15m cycles until a multi-day
	// quota reset (production @pin5 cooling to Dec 13 beside healthy
	// CommandCode/Dahono brains), even though the runner's failover lease
	// could start immediately. Accounts without failover consent keep the
	// wait above unchanged.
	if acc.AllowFailover && agent.HasHealthyFailoverBrain(owner, acc.ID) {
		return time.Time{}, false
	}
	return retryAt, true
}

func (s *Server) startAuthorizedLaunch(ctx context.Context, q db.InboxRequest, t *task.TaskDetailResponse, launchID, sourceRequestID, revision string, deadline ...time.Time) string {
	// System-generated phase turns are execution context, never fresh consent.
	// All continuation paths (capacity, interruption, inspection and review) must
	// retain the same original owner approval rather than a generated request ID.
	if t != nil && matchMessageID(q.MessageID, t.SourceMessageID) && s.projectStudioRepo != nil {
		source, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if err != nil {
			recordInboxReviewLaunchError(ctx, err)
			return "The approved continuation could not be checked. No execution was started."
		}
		if source != nil && source.AuthorType == "system" && source.AuthorID == "cuan_auto_delegation" {
			approval, err := s.phaseApproval(ctx, t, q.OwnerID, q.RoomID)
			if err != nil {
				return "The approved phase could not be validated. No execution was started."
			}
			sourceRequestID = approval.Request.RequestID
		}
	}
	now := time.Now().UTC()
	availableAt := now
	if t != nil && !isTypedSystemLaunchRevision(revision) {
		if quotaStoppedAttempt(t.LatestAttempt) {
			needsVision := s.taskExecutionRequiresVision(ctx, q.OwnerID, t, "", revision)
			if earliest, healthy := agent.EarliestHealthyBrainRetryAt(q.OwnerID, needsVision); !healthy && earliest.After(now) {
				availableAt = earlierTime(earliest, now.Add(15*time.Minute))
			}
		}
		// Repeated silence deaths back off instead of relaunching the same
		// route the second it stalls again (see stallResumeBackoff).
		if delay := stallResumeBackoff(t); delay > 0 {
			if at := now.Add(delay); at.After(availableAt) {
				availableAt = at
			}
		}
		// A pinned task whose brain recorded a quota/stall cooldown waits
		// for that brain's own window (capped like the quota delay above),
		// even when another brain on the account is already healthy.
		if quotaStoppedAttempt(t.LatestAttempt) || task.ProgressStalledAttempt(t.LatestAttempt) {
			if retryAt, ok := s.assignedBrainRetryAt(ctx, q.OwnerID, t); ok {
				if at := earlierTime(retryAt, now.Add(15*time.Minute)); at.After(availableAt) {
					availableAt = at
				}
			}
		}
	}
	expires := availableAt.Add(24 * time.Hour)
	if len(deadline) > 0 && deadline[0].Before(expires) {
		expires = deadline[0]
	}
	// Automatic corrections inherit the owner's approved continuation. Feedback
	// from a review cannot erase a prior no-push/no-deploy or read-only boundary.
	// Typed system launches (verification, live inspection, native release) carry
	// their own immutable scope bindings and must not be wrapped with writable
	// continuation instructions.
	ownerTurn := false
	if launchID == q.RequestID && s.projectStudioRepo != nil {
		if message, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID); err == nil && message != nil && message.AuthorType == "user" {
			ownerTurn = true
		}
	}
	var basis *task.TaskLaunch
	typed := isTypedSystemLaunchRevision(revision)
	if !ownerTurn && !typed {
		approved, err := s.ownerContinuationLaunch(ctx, t)
		if err != nil {
			recordInboxReviewLaunchError(ctx, err)
			return "The approved continuation could not be checked. No execution was started."
		}
		if approved != nil && approved.OwnerID == q.OwnerID {
			basis = approved
			revision = boundContinuationRevision(basis.Revision, revision)
		}
	}
	launchAgent := q.AgentID
	if t != nil && t.AssignedAgent != "" {
		launchAgent = t.AssignedAgent
	}
	candidate := task.TaskLaunch{TaskID: t.ID, ProjectID: t.ProjectID, RequestID: launchID, OwnerID: q.OwnerID, RoomID: q.RoomID, SourceRequestID: sourceRequestID, AgentID: launchAgent, Revision: revision, InstructionsHash: task.LaunchInstructionsHash(t.Instructions), CreatedAt: now, AvailableAt: availableAt, ExpiresAt: expires, PublicationAuthority: publicationAuthorityFor(typed, revision)}
	nativeRelease, nativeErr := task.NativeReleaseIntentForLaunch(&t.Task, &candidate)
	if nativeErr != nil {
		return "The native release scope could not be validated. No execution was started."
	}
	if nativeRelease != nil {
		if err := task.ValidateNativeReleaseSource(ctx, s.taskSvc.Store(), &t.Task, nativeRelease); err != nil {
			return "The native release source could not be verified. No execution was started."
		}
		trigger, authorized, err := s.authorizeSavedTaskLaunch(ctx, candidate, t)
		if err != nil || !authorized || !s.taskContinuationAfterCancel(ctx, trigger, t) {
			return "The original release authorization could not be verified. No execution was started."
		}
	}
	job, e := s.taskSvc.SaveLaunch(ctx, candidate)
	link := "\n\n[View work](" + taskWebPath(t.ProjectID, t.ID) + ")"
	if e != nil {
		code := "storage_unavailable"
		if errors.Is(e, task.ErrInvalidTaskInput) {
			code = "invalid_launch"
		}
		if len([]rune(candidate.Revision)) > task.ExecutionRevisionStorageLimit(candidate.Revision) {
			code = "revision_too_large"
		}
		log.Printf("inbox launch persistence task=%s code=%s err=%v revision_runes=%d limit=%d", t.ID, code, e, len([]rune(candidate.Revision)), task.ExecutionRevisionStorageLimit(candidate.Revision))
		recordInboxReviewLaunchError(ctx, e)
		return "The work is saved, but its launch could not be recorded. No new execution was started." + link
	}
	if job.State == "stopped" && t != nil && s.recoverUnstartedInboxTask(ctx, t, *job) {
		// A repeated owner turn can arrive after the durable dispatcher has
		// stopped a pre-attempt launch. Reuse the same approval recovery here;
		// otherwise this direct Inbox path reports the stale stop even though the
		// periodic recovery worker could safely resume the exact saved launch.
		job.State = "queued"
		job.SafeError = ""
		job.LeaseToken = ""
		job.LeaseUntil = nil
		job.AvailableAt = time.Now().UTC()
	}
	handled := job.State == "started" || (job.State == "stopped" && t != nil && t.Status == task.TaskStatusDone)
	if job.State == "stopped" && t != nil && t.LatestAttempt != nil && t.LatestAttempt.Status == task.AttemptStatusSucceeded {
		if launches, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
			if completed, err := launches.LaunchForAttempt(ctx, t.LatestAttempt.ID); err == nil && completed != nil && completed.ID == job.ID {
				handled = true
			}
		}
	}
	if handled {
		return "This request was already handled; I have not started it again." + link
	}
	if job.State == "cancelled" || job.State == "stopped" {
		return "This launch has stopped. No new execution was started." + link
	}

	// Ensure task status is queued prior to creating/claiming launch to prevent race condition with terminal state checks
	status := task.TaskStatusQueued
	_, _ = s.taskSvc.UpdateTask(ctx, t.ID, "runner", task.UpdateTaskRequest{Status: &status})

	lane := t.ExecutionCategory
	if lane == "" {
		lane = task.ExecutionCategoryCode
	}
	if s.isProjectLaneActive(ctx, t.ProjectID, lane, t.ID) {
		status := task.TaskStatusQueued
		_, _ = s.taskSvc.UpdateTask(ctx, t.ID, "runner", task.UpdateTaskRequest{Status: &status})
		if s.resolveOwnerLocale(ctx, q.OwnerID) == "id" {
			return "Pekerjaan masuk dalam antrean menunggu tugas yang sedang aktif selesai. Saya akan memulainya secara otomatis dan mengabarkan progresnya di sini." + link
		}
		return "The work is queued waiting for the active project task to complete. I’ll start it automatically and report progress here." + link
	}
	claimed, e := s.taskSvc.ClaimLaunch(ctx, now, db.GenerateUUID(), job.ID)
	if e != nil {
		if s.resolveOwnerLocale(ctx, q.OwnerID) == "id" {
			return "Pekerjaan tersimpan. Saya akan memeriksa antrean peluncuran sebelum memulai proses." + link
		}
		return "The work is saved. I’ll check its pending launch before starting anything." + link
	}
	if claimed == nil {
		status := task.TaskStatusQueued
		_, _ = s.taskSvc.UpdateTask(ctx, t.ID, "runner", task.UpdateTaskRequest{Status: &status})
		if s.resolveOwnerLocale(ctx, q.OwnerID) == "id" {
			return "Pekerjaan sedang menunggu untuk dimulai. Saya akan mengabarkan perkembangannya di sini." + link
		}
		return "The work is waiting to start. I’ll report progress here." + link
	}
	return s.executeQueuedTaskLaunch(ctx, *claimed, false)
}

const supersededRecoveryLaunchReason = "A newer execution replaced this recovery request. Existing work was preserved."

const staleInspectionLaunchReason = task.InspectionPredecessorPreparationError

const (
	taskLaunchBusyCode               = "task_launch_busy"
	taskExecutionActiveCode          = "task_execution_active"
	taskLaunchStorageUnavailableCode = "task_launch_storage"
	taskLaunchStorageUnavailableText = "Task launch storage is temporarily unavailable. No execution was started."
	taskSessionStartingLaunchError   = task.SessionStartingLaunchError
	taskActiveExecutionLaunchError   = "This work still has an active process. No replacement was started."
	unconfirmedLaunchResponseReason  = "Execution confirmation is temporarily unavailable; the saved request is being checked again."
	baseUnconfirmedLaunchRetryDelay  = 5 * time.Second
	maxUnconfirmedLaunchRetryDelay   = 5 * time.Minute
)

func isConcurrentTaskLaunchResponse(code, reason string) bool {
	if code == taskLaunchBusyCode || code == taskExecutionActiveCode {
		return true
	}
	return reason == task.ConcurrentTaskLaunchError || reason == task.ActiveAttemptLaunchError || reason == taskSessionStartingLaunchError || reason == taskActiveExecutionLaunchError
}

func isAmbiguousTaskLaunchFailure(reason string) bool {
	return task.UnstartedLaunchRecoveryKind(task.TaskLaunch{SafeError: reason}) == task.AmbiguousLaunchAdmissionRecoveryKind
}

func unconfirmedTaskLaunchResponse() (string, string) {
	// An inconclusive runner response does not prove that no attempt was
	// reserved. Keep the same durable request queued until its normal expiry;
	// attempt creation is idempotent on the request ID, so retrying can safely
	// reconcile a response that was lost after the reservation committed.
	return "queued", unconfirmedLaunchResponseReason
}

func unconfirmedTaskLaunchRetryDelay(checks int) time.Duration {
	delay := baseUnconfirmedLaunchRetryDelay
	for retry := 1; retry < checks && delay < maxUnconfirmedLaunchRetryDelay; retry++ {
		delay *= 2
		if delay > maxUnconfirmedLaunchRetryDelay {
			return maxUnconfirmedLaunchRetryDelay
		}
	}
	return delay
}

func isRetryableTaskLaunchProblem(code string) bool {
	switch code {
	case "execution_storage", taskLaunchStorageUnavailableCode, "provider_capacity", "provider_unavailable", "provider_vision_unsupported", "repository_preparing", "project_concurrency_busy":
		return true
	default:
		return false
	}
}

func normalizedTaskLaunchRetryReason(code, reason string) string {
	if code == "execution_storage" || code == taskLaunchStorageUnavailableCode {
		return taskLaunchStorageUnavailableText
	}
	return reason
}

func (s *Server) finishQueuedTaskLaunch(ctx context.Context, job task.TaskLaunch, background bool, state, reason string) string {
	if state == "stopped" && isConcurrentTaskLaunchResponse("", reason) {
		// Another request may win attempt or launch admission after this
		// dispatcher reads the task. Neither conflict proves the approved work
		// failed: preserve its durable intent and retry after the competing
		// start has had time to publish its attempt.
		state = "queued"
	}
	if state == "stopped" && isAmbiguousTaskLaunchFailure(reason) {
		// A failed authorization write or missing runner receipt does not prove
		// the approved request is terminal. Keep this same durable launch queued
		// so the idempotent admission check can settle it without asking the user
		// to create a duplicate task.
		state = "queued"
	}
	link := "\n\n[View work](" + taskWebPath(job.ProjectID, job.TaskID) + ")"
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	// The response describes admission, not the execution's current state.
	// Another dispatcher may have reserved this exact request while the
	// response was in flight. Its durable attempt wins over a late error.
	var detail *task.TaskDetailResponse
	if state != "started" {
		fetched, err := s.taskSvc.GetTaskDetail(save, job.TaskID)
		if err != nil {
			return "The saved execution is being reconciled. No replacement was started." + link
		}
		detail = fetched
		owned, err := s.launchOwnsLatestAttempt(save, &job, detail)
		if err != nil {
			return "The saved execution is being reconciled. No replacement was started." + link
		}
		if owned {
			a := detail.LatestAttempt
			actual := "stopped"
			if !a.CancelRequested && a.CanceledAt == nil && (a.Status == task.AttemptStatusRunning || a.Status == task.AttemptStatusQueued) {
				actual = "started"
			}
			if err := s.taskSvc.FinishLaunch(save, job.ID, job.LeaseToken, actual, time.Now().UTC(), ""); err != nil {
				return "The saved execution is being reconciled. No replacement was started." + link
			}
			return "This request already has a recorded execution. No replacement was started." + link
		}
		// Another durable launch for the same task may have reserved the active
		// attempt while this launch was receiving an ambiguous or stale response.
		// Attempt ownership still prevents this launch from claiming that run as
		// its own, but task-level liveness means the approved work is underway;
		// keep this intent queued until the active attempt settles instead of
		// publishing a false launch failure.
		if detail.LatestAttempt != nil && detail.Status != task.TaskStatusDone && detail.Status != task.TaskStatusCancelled && detail.Status != "canceled" {
			a := detail.LatestAttempt
			if !a.CancelRequested && a.CanceledAt == nil && (a.Status == task.AttemptStatusRunning || a.Status == task.AttemptStatusQueued) {
				state = "queued"
				reason = task.ActiveAttemptLaunchError
			}
		}
	}
	nextAvailable := time.Now().UTC().Add(30 * time.Second)
	if state == "queued" && job.OwnerID != "" && (strings.Contains(strings.ToLower(reason), "capacity") || strings.Contains(strings.ToLower(reason), "usage limit") || strings.Contains(strings.ToLower(reason), "all allowed")) {
		now := time.Now().UTC()
		// Pool timing must answer the question admission actually asked: a
		// vision-requiring task refused for lack of a vision brain must not
		// relaunch in 30s just because a text brain is healthy — that spin
		// (checks=81–161 in production) burned dispatcher cycles until the
		// vision window or the 15m cap moved it. Pass the same vision need
		// admission used, for facade (@cuan) tasks this is the timing that
		// governs now that their bound account no longer pins the wait.
		needsVision := detail != nil && s.taskExecutionRequiresVision(save, job.OwnerID, detail, "", job.Revision)
		if earliest, healthy := agent.EarliestHealthyBrainRetryAt(job.OwnerID, needsVision); !healthy && earliest.After(now) {
			nextAvailable = earlierTime(earliest, now.Add(15*time.Minute))
			if nextAvailable.Before(now.Add(time.Minute)) {
				nextAvailable = now.Add(time.Minute)
			}
		}
		// A task pinned to one brain (failover off) can never use another
		// healthy brain, so the any-brain result above must not shorten its
		// wait. Production launches pinned to a cooling brain requeued every
		// 30s indefinitely while other brains sat healthy (CV, Media and
		// eliminasi tasks, 2026-12-11). Wait out the assigned brain's own
		// window, capped like launch creation in startAuthorizedLaunch.
		if detail != nil {
			if retryAt, ok := s.assignedBrainRetryAt(save, job.OwnerID, detail); ok {
				if at := earlierTime(retryAt, now.Add(15*time.Minute)); at.After(nextAvailable) {
					nextAvailable = at
				}
			}
		}
	}
	// Lane-busy is not provider capacity: ClaimLaunch already refuses to
	// hand out a launch while its project lane is occupied, so the
	// availability timestamp is not the guard — lane state is. Parking a
	// lane-busy launch for the generic 30s anti-spin delay only postpones
	// the automatic start after the lane frees (observed: idle evaluation
	// kicked the drain, found the launch still cooling down, and queued
	// work waited out the full delay). Capacity refusals keep their
	// pool-timed waits above; the drain loop bounds any claim/execute
	// race to a few cycles.
	if state == "queued" && (strings.Contains(reason, "Another task is actively running") || strings.Contains(reason, "waiting for the active project task") || strings.Contains(reason, "waiting for its project lane")) {
		nextAvailable = time.Now().UTC()
	}
	if state == "queued" && (reason == unconfirmedLaunchResponseReason || isAmbiguousTaskLaunchFailure(reason)) {
		// Ambiguous responses retry on the same idempotent request, with a
		// bounded backoff so a prolonged runner outage cannot spin the lane.
		nextAvailable = time.Now().UTC().Add(unconfirmedTaskLaunchRetryDelay(job.Checks))
	} else if state == "queued" && (reason == task.ConcurrentTaskLaunchError || reason == task.ActiveAttemptLaunchError || reason == taskSessionStartingLaunchError) {
		// A competing launch claim is a short-lived admission race. Keep the
		// existing approval queued and let the next dispatcher reconcile the
		// winner before trying again; stopping here caused a false Inbox error
		// followed by watchdog blocking because no attempt had been created.
		nextAvailable = time.Now().UTC().Add(5 * time.Second)
	}
	if e := s.taskSvc.FinishLaunch(save, job.ID, job.LeaseToken, state, nextAvailable, reason); e != nil {
		return "The launch status is being reconciled. I have not started a replacement." + link
	}
	job.SafeError = reason
	isID := s.resolveOwnerLocale(ctx, job.OwnerID) == "id"
	text := "The work is saved, but could not start. " + reason + link
	if isID {
		text = "Pekerjaan tersimpan, namun belum dapat dimulai. " + reason + link
	}
	if state == "queued" {
		if isID {
			text = "Pekerjaan sedang menunggu ketersediaan sesi AI. Saya akan memulainya secara otomatis dan mengabarkan progresnya di sini." + link
		} else {
			text = "The work is waiting for an available AI session. I’ll start it automatically and report progress here." + link
		}
		if isAmbiguousTaskLaunchFailure(reason) {
			if isID {
				text = "Saya sedang memastikan apakah pekerjaan ini sudah mulai. Kalau belum, Cuan akan mencoba lagi otomatis dan mengabarkan progresnya di sini." + link
			} else {
				text = "I’m checking whether this work has started. If it hasn’t, Cuan will retry automatically and report progress here." + link
			}
		} else if reason == taskLaunchStorageUnavailableText {
			if isID {
				text = "Penyimpanan eksekusi sedang tidak tersedia. Pekerjaan tersimpan dan akan dicoba lagi otomatis." + link
			} else {
				text = "Task execution storage is temporarily unavailable. The work is saved and will retry automatically." + link
			}
		}
		if strings.Contains(job.Revision, "Cuan native-release intent") {
			if isID {
				text = "Rilis tersimpan dan akan dilanjutkan saat kebutuhan eksekusi tersedia." + link
			} else {
				text = "The release is saved and will continue when its execution requirements are available." + link
			}
		}
		if strings.Contains(reason, "Another task is actively running") || strings.Contains(reason, "waiting for the active project task") || strings.Contains(reason, "waiting for its project lane") {
			if isID {
				text = "Pekerjaan masuk dalam antrean menunggu tugas yang sedang aktif selesai. Saya akan memulainya secara otomatis dan mengabarkan progresnya di sini." + link
			} else {
				text = "The work is queued waiting for the active project task to complete. I’ll start it automatically and report progress here." + link
			}
		}
	}
	if state == "queued" && strings.Contains(reason, "Project files could not be downloaded.") {
		if isID {
			text = "Saya sedang menyiapkan berkas proyek dan akan melanjutkan secara otomatis. Permintaan dan persetujuan Anda tersimpan aman." + link
		} else {
			text = "I’m preparing the project files and will continue automatically. Your request and approval are saved." + link
		}
	}
	if state == "started" {
		text = strings.TrimSpace(link)
	}
	if background && state != "queued" {
		s.publishTaskLaunchOutcome(save, job, state, text)
	}
	return text
}

// queuedLaunchPreparationStop maps a runner refusal that reserved no attempt
// onto the durable preparation contract. The repository error itself is not a
// user-facing reason; recovery re-parses, re-validates and may prepare once.
func queuedLaunchPreparationStop(code string) (state, reason string, ok bool) {
	if code == "inspection_snapshot_unavailable" {
		return "stopped", task.InspectionSnapshotPreparationError, true
	}
	return "", "", false
}

// completedEquivalentTaskID finds a done task created from the same exact
// source message and instructions, in the same conversation and project, that
// completed after detail was queued. Title alone is not request identity:
// recurring scheduler tasks intentionally reuse a title and room across days.
func (s *Server) completedEquivalentTaskID(ctx context.Context, detail *task.TaskDetailResponse) (string, bool) {
	if s == nil || s.taskSvc == nil || detail == nil || detail.SourceRoomID == "" {
		return "", false
	}
	sourceMessageID := strings.TrimSpace(detail.SourceMessageID)
	if sourceMessageID == "" {
		return "", false
	}
	title := strings.TrimSpace(detail.Title)
	if title == "" {
		return "", false
	}
	twins, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusDone, SourceRoomID: detail.SourceRoomID})
	if err != nil {
		return "", false
	}
	for _, twin := range twins {
		if twin == nil || twin.ID == detail.ID {
			continue
		}
		if twin.ProjectID != detail.ProjectID {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(twin.Title), title) {
			continue
		}
		if strings.TrimSpace(twin.SourceMessageID) != sourceMessageID || task.LaunchInstructionsHash(twin.Instructions) != task.LaunchInstructionsHash(detail.Instructions) {
			continue
		}
		if !twin.UpdatedAt.After(detail.CreatedAt) {
			continue
		}
		return twin.ID, true
	}
	return "", false
}

func (s *Server) executeQueuedTaskLaunch(ctx context.Context, job task.TaskLaunch, background bool) string {
	link := "\n\n[View work](" + taskWebPath(job.ProjectID, job.TaskID) + ")"
	finish := func(state, reason string) string {
		return s.finishQueuedTaskLaunch(ctx, job, background, state, reason)
	}
	current, e := s.taskSvc.GetLaunch(ctx, job.ID)
	if e != nil || current.State != "claimed" || current.LeaseToken != job.LeaseToken || current.LeaseUntil == nil || !current.LeaseUntil.After(time.Now()) {
		return "This launch is no longer active. No replacement was started." + link
	}
	detail, e := s.taskSvc.GetTaskDetail(ctx, job.TaskID)
	if e != nil || detail.ProjectID != job.ProjectID || task.LaunchInstructionsHash(detail.Instructions) != job.InstructionsHash {
		return finish("stopped", "The saved task scope has changed; check the current instructions before continuing.")
	}
	verification, verificationErr := task.VerificationIntentForLaunch(&detail.Task, &job)
	if verificationErr != nil {
		return finish("stopped", "The verification scope could not be validated.")
	}
	liveInspection, inspectionErr := task.LiveInspectionForLaunch(&detail.Task, &job)
	if inspectionErr != nil {
		return finish("stopped", task.InspectionScopePreparationError)
	}
	nativeRelease, nativeErr := task.NativeReleaseIntentForLaunch(&detail.Task, &job)
	if nativeErr != nil {
		return finish("stopped", "The native release scope could not be validated.")
	}
	recoverySource := automaticRecoverySource(detail, job.RequestID)
	// Inbox-created tasks use the source message as their stable task ID. A
	// regular task may also carry a room/message reference for context, but that
	// alone does not mean an Inbox request authorized its execution.
	inboxDerived := isInboxDerivedTask(detail)
	if inboxDerived {
		trigger, authorized, authErr := s.authorizeSavedTaskLaunch(ctx, job, detail)
		if authErr != nil {
			return finish("queued", "Conversation storage is temporarily unavailable.")
		}
		if !authorized {
			return finish("stopped", "The original user authorization is unavailable or cancelled.")
		}
		if !s.taskContinuationAfterCancel(ctx, trigger, detail) {
			return finish("stopped", "The work was cancelled. A new user instruction is required to continue.")
		}
	}
	// A launch response can be lost after its exact attempt was reserved. Once
	// that attempt exists, it is no longer supposed to match its predecessor.
	// Reconcile ownership rather than declaring the active inspection stale or
	// replaying it; completion/acceptance still belongs to the ordinary pipeline.
	if detail.LatestAttempt != nil {
		recorded, err := s.launchOwnsLatestAttempt(ctx, &job, detail)
		if err != nil {
			return finish("queued", "Saved execution identity is temporarily unavailable.")
		}
		if recorded {
			state := "stopped"
			a := detail.LatestAttempt
			if !a.CancelRequested && a.CanceledAt == nil && (a.Status == task.AttemptStatusRunning || a.Status == task.AttemptStatusQueued) {
				state = "started"
			}
			save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := s.taskSvc.FinishLaunch(save, job.ID, job.LeaseToken, state, time.Now().UTC(), ""); err != nil {
				return "The saved execution is being reconciled. No replacement was started." + link
			}
			return "This request already has a recorded execution. No replacement was started." + link
		}
	}
	if recoverySource != nil && (detail.LatestAttempt == nil || detail.LatestAttempt.ID != recoverySource.ID || recoverySource.CancelRequested || recoverySource.CanceledAt != nil || (recoverySource.Status != task.AttemptStatusFailed && recoverySource.Status != task.AttemptStatusInterrupted)) {
		return finish("stopped", supersededRecoveryLaunchReason)
	}
	recoverySourceID := ""
	if recoverySource != nil {
		recoverySourceID = recoverySource.ID
	}
	if liveInspection != nil && (detail.LatestAttempt == nil || detail.LatestAttempt.ID != liveInspection.PredecessorAttemptID() || !s.liveInspectionMatchesRelease(ctx, detail, liveInspection)) {
		return finish("stopped", staleInspectionLaunchReason)
	}
	// A queued duplicate must not burn another run when its equivalent work
	// already completed in the same conversation. Production: the CV link
	// verification was delegated twice in one room (the re-delegation
	// completed and verified), while the first copy stayed queued and would
	// re-verify, re-report and consume a lane slot the moment capacity
	// returned. Completion of the twin is the evidence; this copy is closed
	// as done pointing at it instead of executing again. Typed launches
	// (verification/inspection/native release) and non-queued tasks are
	// never deduped here — their lifecycle has its own gates.
	if verification == nil && liveInspection == nil && nativeRelease == nil && detail.Status == task.TaskStatusQueued {
		if twinID, ok := s.completedEquivalentTaskID(ctx, detail); ok {
			summary := "Equivalent work already completed and verified in this conversation; this queued duplicate was not rerun."
			note := fmt.Sprintf("Closed without execution: task %s (same title, same conversation, same project) completed after this task was queued, so rerunning would only repeat verified work and consume the lane. Original result stands; see that task for evidence.", twinID)
			// UpdateTask only approves from Review, so a direct queued->done
			// close always failed and its launch kept reconciling forever.
			// Close through the legal review->done sequence (the same one
			// applyInboxReviewEvaluation uses). That Done transition itself
			// stops this task's launches (FinishTaskLaunches in UpdateTask)
			// and clears the lease, so the outcome is returned directly: a
			// second FinishLaunch here would always fail with ErrLaunchLease
			// and report "being reconciled" for a close that already
			// succeeded. A failed close falls through to the ordinary
			// execution path rather than stranding the task.
			review := task.TaskStatusReview
			if _, uerr := s.taskSvc.UpdateTask(ctx, detail.ID, "runner", task.UpdateTaskRequest{Status: &review, Summary: &summary, CompleteNote: &note}); uerr == nil {
				done := task.TaskStatusDone
				if _, uerr := s.taskSvc.UpdateTask(ctx, detail.ID, "runner", task.UpdateTaskRequest{Status: &done}); uerr == nil {
					return "Equivalent work already completed and verified; this queued duplicate was not rerun." + link
				}
				log.Printf("[TaskLaunch] duplicate done close failed task=%s twin=%s err=%v", detail.ID, twinID, uerr)
			} else {
				log.Printf("[TaskLaunch] duplicate close failed task=%s twin=%s err=%v", detail.ID, twinID, uerr)
			}
		}
	}
	// A missing/invalid registered verification target is deterministic project
	// configuration, not a transient fault. Automatic retries of the same
	// request burn runner attempts with identical <1s failures (e.g. missing
	// PHPUnit target). Fresh owner-authorized turns remain allowed after the
	// prerequisite is fixed.
	if verification == nil && liveInspection == nil && nativeRelease == nil &&
		detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusFailed &&
		!task.RetryWorthy(detail.LatestAttempt.ErrorMessage) &&
		task.ClassifyAttemptFailure(detail.LatestAttempt.ErrorMessage) == task.FailurePrerequisite &&
		(job.SourceRequestID == "" || job.SourceRequestID == job.RequestID || !detail.LatestAttempt.CreatedAt.Before(job.CreatedAt)) {
		return finish("stopped", detail.LatestAttempt.ErrorMessage)
	}
	if nativeRelease != nil {
		if detail.LatestAttempt == nil || detail.LatestAttempt.ID != nativeRelease.PredecessorAttemptID() || task.ValidateNativeReleaseSource(ctx, s.taskSvc.Store(), &detail.Task, nativeRelease) != nil {
			return finish("stopped", "The native release source changed or is unavailable.")
		}
		_, err := s.taskSvc.CreateAttempt(ctx, detail.ID, job.OwnerID, task.CreateAttemptRequest{RunnerID: "cuan-runner", AgentName: job.AgentID, RequestID: job.RequestID, ExpectedPredecessorID: nativeRelease.PredecessorAttemptID()})
		if err != nil {
			if errors.Is(err, task.ErrRequestConflict) || errors.Is(err, task.ErrInvalidTaskInput) {
				return finish("stopped", "The native release source is no longer current.")
			}
			if errors.Is(err, task.ErrTaskActive) {
				return finish("queued", "Native release is waiting for the active project task.")
			}
			return finish("queued", "Native release admission is temporarily unavailable.")
		}
		return finish("started", "")
	}
	response := &delegationResponse{header: make(http.Header)}
	request, _ := http.NewRequestWithContext(ctx, "POST", "http://localhost/internal-queued-launch", nil)
	request = request.WithContext(context.WithValue(request.Context(), taskLaunchClaimContextKey{}, job))
	targetAgent := job.AgentID
	if detail.AssignedAgent != "" {
		targetAgent = detail.AssignedAgent
	}
	// Resolve the public assistant before reserving an attempt. Historical
	// persona aliases must agree with the canonical assignment checked by storage.
	if s.agentRepo != nil {
		if resolved, err := s.runtimeAgent(ctx, targetAgent); err == nil && resolved != nil && resolved.ID == db.AgentIDCuan && targetAgent != resolved.ID {
			targetAgent = resolved.ID
			if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{AssignedAgent: &targetAgent}); err != nil {
				return finish("queued", "Assistant routing could not be saved; no execution was started.")
			}
		}
	}
	if (targetAgent == "" || targetAgent == "default") && s.agentRepo != nil {
		if ags, e := s.agentRepo.ListAgents(ctx, db.AgentFilter{}); e == nil {
			for _, a := range ags {
				if a.Enabled && a.Status != "archived" && a.Status != "inactive" {
					targetAgent = a.ID
					break
				}
			}
		}
	}
	if targetAgent == "" || targetAgent == "default" {
		targetAgent = db.AgentIDCuan
	}
	runnerID := "cuan-runner"
	if verification == nil && liveInspection == nil && (targetAgent == "agent_lifecycle" || targetAgent == "agent_queued" || job.AgentID == "agent_lifecycle" || job.AgentID == "agent_queued") {
		runnerID = "local_terminal"
	}
	if verification != nil && verification.FinalizeAttemptID != "" {
		if _, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &detail.Task, detail.LatestAttempt.ID); err != nil {
			return finish("stopped", "The saved verification source could not be validated.")
		}
		if _, err := s.taskSvc.CreateAttempt(ctx, detail.ID, job.OwnerID, task.CreateAttemptRequest{RunnerID: "cuan-runner", AgentName: targetAgent, RequestID: job.RequestID}); err != nil {
			return finish("queued", "Verification finalization is waiting for its project lane.")
		}
		return finish("started", "")
	}
	// The launch record carries the verified continuation basis. A launch whose
	// request is not the task's original approval represents a later, separately
	// authorized turn rather than a blind repeat of the previous attempt.
	ownerAuthorized := job.SourceRequestID != "" && job.SourceRequestID != job.RequestID
	ownerID := job.OwnerID
	if ownerID == "" && s.authSvc != nil {
		ownerID, _ = s.authSvc.OwnerID(ctx)
	}
	if ownerID == "" {
		ownerID = "owner"
	}
	s.runTaskAgent(response, request, job.TaskID, runTaskAgentPayload{RequestID: job.RequestID, AgentID: targetAgent, Revision: job.Revision, RunnerID: runnerID, RecoverySourceAttemptID: recoverySourceID, OwnerAuthorized: ownerAuthorized}, ownerID)
	if response.code == 200 {
		var payload struct {
			Replayed bool              `json:"replayed"`
			Status   string            `json:"status"`
			Attempt  *task.TaskAttempt `json:"attempt"`
		}
		if json.Unmarshal(response.body.Bytes(), &payload) == nil && payload.Replayed {
			state := "stopped"
			if payload.Attempt != nil && !payload.Attempt.CancelRequested && payload.Attempt.CanceledAt == nil && (payload.Attempt.Status == task.AttemptStatusRunning || payload.Attempt.Status == task.AttemptStatusQueued) {
				state = "started"
			}
			if state == "stopped" {
				return finish("stopped", "This request already has a recorded execution.")
			}
		}
		return finish("started", "")
	}
	if response.code == http.StatusAccepted {
		var accepted struct {
			Status    string `json:"status"`
			TaskID    string `json:"task_id"`
			LaunchID  string `json:"launch_id"`
			RequestID string `json:"request_id"`
			AttemptID string `json:"attempt_id"`
			Reused    bool   `json:"reused"`
		}
		if json.Unmarshal(response.body.Bytes(), &accepted) == nil && accepted.Reused && accepted.TaskID == job.TaskID {
			if accepted.Status == "starting" && accepted.RequestID == job.RequestID && (accepted.LaunchID == "" || accepted.LaunchID == job.ID) {
				// A same-owner handler can hold the process-local start lock before
				// its launch row exists. Release this dispatcher's lease and retry
				// the same durable request after that handler has published its state.
				return finish("queued", taskSessionStartingLaunchError)
			}
			if accepted.AttemptID != "" && accepted.LaunchID != "" && accepted.LaunchID != job.ID {
				// The task's live attempt belongs to another approved launch. Keep
				// this request queued until that attempt settles; its presence is
				// proof that starting work is not a failure.
				return finish("queued", task.ActiveAttemptLaunchError)
			}
			if accepted.LaunchID != "" && (accepted.Status == "queued" || accepted.Status == "claimed" || accepted.Status == "started") {
				if accepted.LaunchID == job.ID {
					// This exact launch is already claimed by this dispatcher. The 202
					// response comes from respondExistingTaskLaunch, which only returns
					// it after observing the durable launch as queued, claimed, or
					// started. Trust that acknowledgement instead of doing a second
					// database read: a transient read failure here used to discard a
					// valid in-flight confirmation and eventually report a false launch
					// failure after bounded retries.
					return "The saved task launch is already being processed. No duplicate execution was started." + link
				}
				existing, existingErr := s.taskSvc.GetLaunch(ctx, accepted.LaunchID)
				if existingErr == nil && existing != nil && existing.TaskID == job.TaskID && existing.OwnerID == job.OwnerID && (existing.State == "queued" || existing.State == "claimed" || existing.State == "started") && existing.ExpiresAt.After(time.Now()) {
					// This was a duplicate durable request. Close only this duplicate
					// after verifying the other owner's active launch; keep the
					// conversational result calm because approved work is underway.
					saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
					_ = s.taskSvc.FinishLaunch(saveCtx, job.ID, job.LeaseToken, "stopped", time.Now().UTC(), "Another saved execution is already handling this task.")
					cancel()
					if s.resolveOwnerLocale(ctx, job.OwnerID) == "id" {
						return "Pekerjaan ini sudah ditangani oleh peluncuran tersimpan. Tidak ada duplikat yang dijalankan." + link
					}
					return "This work is already being handled by a saved launch. No duplicate execution was started." + link
				}
			}
		}
	}
	var problem struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	json.Unmarshal(response.body.Bytes(), &problem)
	problem.Error = normalizedTaskLaunchRetryReason(problem.Code, problem.Error)
	if isConcurrentTaskLaunchResponse(problem.Code, problem.Error) {
		reason := problem.Error
		if reason == "" {
			reason = unconfirmedLaunchResponseReason
		}
		return finish("queued", reason)
	}
	if targetAgent != db.AgentIDCuan && (problem.Code == "provider_capacity" || problem.Code == "provider_unavailable" || problem.Code == "provider_vision_unsupported") {
		needsVision := s.taskExecutionRequiresVision(ctx, job.OwnerID, detail, "", job.Revision)
		if altAgent := s.findHealthyTaskAgentFailover(ctx, job.OwnerID, targetAgent, detail, needsVision); altAgent != nil {
			log.Printf("[TaskLaunch] Auto-failover task %s from %s to alternative healthy agent %s (reason: %s)", job.TaskID, targetAgent, altAgent.ID, problem.Code)
			newAgentID := altAgent.ID
			if s.taskSvc != nil {
				_, _ = s.taskSvc.UpdateTask(ctx, job.TaskID, "coordinator", task.UpdateTaskRequest{AssignedAgent: &newAgentID})
			}
			altResp := &delegationResponse{header: make(http.Header)}
			altReq, _ := http.NewRequestWithContext(ctx, "POST", "http://localhost/internal-queued-launch", nil)
			s.runTaskAgent(altResp, altReq, job.TaskID, runTaskAgentPayload{RequestID: job.RequestID, AgentID: newAgentID, Revision: job.Revision, RunnerID: runnerID, RecoverySourceAttemptID: recoverySourceID}, job.OwnerID)
			if altResp.code == 200 {
				return finish("started", "")
			}
			json.Unmarshal(altResp.body.Bytes(), &problem)
		}
	}
	if state, reason, ok := queuedLaunchPreparationStop(problem.Code); ok {
		// The exact-commit snapshot cannot contain this source/target pair, so
		// no attempt was reserved. Preserve the durable inspection intent under
		// a recognized preparation failure: recovery revalidates containment,
		// release, scope and authorization, and refuses to chain once a
		// replacement was prepared. The raw repository error is never the
		// user-facing reason.
		return finish(state, reason)
	}
	if isRetryableTaskLaunchProblem(problem.Code) {
		if job.Checks >= 10 && problem.Code != "execution_storage" && problem.Code != "provider_capacity" && problem.Code != "provider_unavailable" && problem.Code != "project_concurrency_busy" && problem.Code != "repository_preparing" {
			return finish("stopped", "The task reached maximum queue retry attempts waiting for project concurrency or provider availability. Check active work or run again.")
		}
		status := task.TaskStatusQueued
		_, _ = s.taskSvc.UpdateTask(ctx, job.TaskID, "runner", task.UpdateTaskRequest{Status: &status})
		return finish("queued", problem.Error)
	}
	if problem.Error == "" {
		log.Printf("[TaskLaunch] inconclusive runner response task=%s launch=%s status=%d body_bytes=%d check=%d", job.TaskID, job.ID, response.code, response.body.Len(), job.Checks)
		state, reason := unconfirmedTaskLaunchResponse()
		return finish(state, reason)
	}
	return finish("stopped", problem.Error)
}
func (s *Server) kickTaskLaunches() {
	s.invalidateTaskCounts()
	const key = "__durable_task_launches"
	if s.inboxStopping.Load() || s.taskSvc == nil {
		return
	}
	if _, loaded := s.inboxWorkers.LoadOrStore(key, true); loaded {
		return
	}
	go func() {
		defer s.inboxWorkers.Delete(key)
		s.drainTaskLaunches(context.Background(), time.Now().UTC())
	}()
}

// ensureTaskLaunchCandidate prepares a fully normalized TaskLaunch for a task.
// errLaunchAuthorizationUnavailable refuses to mint a launch for an Inbox-derived
// task when the request that authorized it cannot be found. A random request id
// would produce a launch the executor can never authorize.
var errLaunchAuthorizationUnavailable = errors.New("the request that authorized this Inbox task is unavailable; no launch was created")
var errTaskLaunchStorageUnavailable = errors.New("task launch storage is temporarily unavailable")

func isInboxDerivedTask(detail *task.TaskDetailResponse) bool {
	return detail != nil && detail.SourceRoomID != "" && detail.SourceMessageID != "" && detail.ID == "msg_"+detail.SourceMessageID
}

func (s *Server) ensureTaskLaunchCandidate(ctx context.Context, taskID string, reqID string, ownerID string, agentID string, revision string) (*task.TaskLaunch, error) {
	if s.taskSvc == nil {
		return nil, fmt.Errorf("%w: task service unavailable", errTaskLaunchStorageUnavailable)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		if errors.Is(err, task.ErrTaskNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: read task detail: %v", errTaskLaunchStorageUnavailable, err)
	}
	projID := detail.ProjectID
	if projID == "" && len(detail.ProjectIDs) > 0 {
		projID = detail.ProjectIDs[0]
	}
	if projID == "" {
		return nil, errors.New("missing project id")
	}

	if ownerID == "" && s.authSvc != nil {
		ownerID, _ = s.authSvc.OwnerID(ctx)
	}
	if ownerID == "" {
		ownerID = "owner"
	}

	cleanAgent := strings.TrimSpace(agentID)
	if cleanAgent == "" || cleanAgent == "default" {
		cleanAgent = detail.AssignedAgent
	}
	if cleanAgent == "" || cleanAgent == "default" {
		if s.agentRepo != nil {
			if ags, e := s.agentRepo.ListAgents(ctx, db.AgentFilter{}); e == nil {
				for _, a := range ags {
					if a.Enabled && a.Status != "archived" && a.Status != "inactive" {
						cleanAgent = a.ID
						break
					}
				}
			}
		}
	}
	if cleanAgent == "" || cleanAgent == "default" {
		cleanAgent = db.AgentIDCuan
	}

	roomID := ""
	if detail.SourceRoomID != "" && db.IsValidUUID(detail.SourceRoomID) {
		roomID = detail.SourceRoomID
	}
	if roomID == "" && s.projectStudioRepo != nil {
		if rooms, rErr := s.projectStudioRepo.ListRoomsByProjectID(ctx, projID); rErr == nil && len(rooms) > 0 {
			roomID = rooms[0].ID
		} else {
			newRoom := &db.ProjectRoom{
				ID:        db.GenerateUUID(),
				ProjectID: projID,
				Title:     "General",
				Topic:     "general",
				CreatedAt: time.Now().UTC(),
				UpdatedAt: time.Now().UTC(),
			}
			if cErr := s.projectStudioRepo.CreateRoom(ctx, newRoom); cErr == nil {
				roomID = newRoom.ID
			}
		}
	}
	if roomID == "" {
		roomID = db.GenerateUUID()
	}

	requestID := strings.TrimSpace(reqID)
	sourceRequestID := ""
	inboxDerived := isInboxDerivedTask(detail)
	// Keep the fresh launch idempotency key separate from the Inbox request that
	// originally authorized this task. Direct run_task calls carry a new request
	// id, but that must never replace the source approval used during recovery.
	if inboxDerived {
		reader, ok := s.projectStudioRepo.(db.InboxRequestRepository)
		if !ok {
			return nil, errLaunchAuthorizationUnavailable
		}
		requests, rErr := reader.ListInboxRequests(ctx, detail.SourceRoomID)
		if rErr != nil {
			return nil, fmt.Errorf("%w: read original Inbox authorization: %v", errTaskLaunchStorageUnavailable, rErr)
		}
		for _, q := range requests {
			if q.State == "cancelled" || q.State == "canceled" || q.State == "cancelling" || !matchMessageID(q.MessageID, detail.SourceMessageID) {
				continue
			}
			if q.RequestID == "" || q.OwnerID == "" || (ownerID != "" && ownerID != "owner" && ownerID != q.OwnerID) {
				return nil, errLaunchAuthorizationUnavailable
			}
			sourceRequestID = q.RequestID
			ownerID = q.OwnerID
			if q.RoomID != "" {
				roomID = q.RoomID
			}
			break
		}
		if sourceRequestID == "" {
			return nil, errLaunchAuthorizationUnavailable
		}
		if requestID == "" {
			requestID = sourceRequestID
		}
	}
	// An Inbox-derived task must be launched under the request that authorized it.
	// Minting a random request id here produced launches that could never be
	// authorized: the executor compares SourceRequestID against saved requests,
	// finds nothing, and stops with "The original user authorization is
	// unavailable or cancelled" — leaving the task blocked. Thirteen such launches
	// were recorded on one production task before this guard.
	//
	// Refusing to create the launch is the honest outcome: it surfaces the missing
	// authorization immediately instead of after a failed execution.
	if requestID == "" {
		requestID = db.GenerateUUID()
	}
	if sourceRequestID == "" {
		sourceRequestID = requestID
	}

	now := time.Now().UTC()
	// Launches prepared from queue/runtime state have no fresh owner turn. The
	// persisted revision is runner or coordinator copy, never publication
	// authority, so the task's approved scope alone governs push and deploy.
	// A typed system envelope is the only exception: it carries its own scope.
	candidate := &task.TaskLaunch{
		TaskID:               taskID,
		ProjectID:            projID,
		RequestID:            requestID,
		OwnerID:              ownerID,
		RoomID:               roomID,
		SourceRequestID:      sourceRequestID,
		AgentID:              cleanAgent,
		Revision:             revision,
		InstructionsHash:     task.LaunchInstructionsHash(detail.Instructions),
		CreatedAt:            now,
		AvailableAt:          now,
		ExpiresAt:            now.Add(24 * time.Hour),
		PublicationAuthority: publicationAuthorityFor(isTypedSystemLaunchRevision(revision), revision),
	}
	return candidate, nil
}

// evaluateIdleRunnerQueues inspects queued tasks across projects. When a project's
// runner lock is IDLE (zero active runners holding project lock), it resets any stale
// terminal sessions, ensures a valid pending task launch is present, and immediately
// triggers ClaimLaunch so queued tasks start executing automatically.
func (s *Server) evaluateIdleRunnerQueues(ctx context.Context) {
	if s.taskSvc == nil {
		return
	}

	queuedTasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusQueued})
	if err != nil || len(queuedTasks) == 0 {
		return
	}

	now := time.Now().UTC()
	checkedProjects := make(map[string]bool)

	for _, t := range queuedTasks {
		if t == nil || strings.HasPrefix(t.Title, "Terminal ·") {
			continue
		}
		if detail, dErr := s.taskSvc.GetTaskDetail(ctx, t.ID); dErr == nil && detail != nil && detail.LatestAttempt != nil {
			a := detail.LatestAttempt
			if !a.CancelRequested && a.CanceledAt == nil && (a.Status == task.AttemptStatusQueued || a.Status == task.AttemptStatusRunning) {
				// The task already has a queued or running runner attempt; do not mint
				// unauthenticated replacement launches on every idle poll.
				continue
			}
		}
		projID := t.ProjectID
		if projID == "" && len(t.ProjectIDs) > 0 {
			projID = t.ProjectIDs[0]
		}

		if projID != "" && checkedProjects[projID] {
			continue
		}
		if projID != "" {
			checkedProjects[projID] = true
		}

		lane := t.ExecutionCategory
		if lane == "" {
			lane = task.ExecutionCategoryCode
		}

		// Check if the runner lock is IDLE for this project lane
		isLocked := false
		if projID != "" {
			isLocked = s.isProjectLaneActive(ctx, projID, lane, t.ID)
		}

		if !isLocked {
			// Check if task already has an active launch ready to claim
			hasActiveLaunch := false
			if launch, lErr := s.taskSvc.LatestLaunch(ctx, t.ID); lErr == nil && launch != nil {
				if launch.State == "queued" || launch.State == "started" || (launch.State == "claimed" && launch.LeaseUntil != nil && launch.LeaseUntil.After(now)) {
					hasActiveLaunch = true
				}
			}

			if !hasActiveLaunch {
				if candidate, cErr := s.ensureTaskLaunchCandidate(ctx, t.ID, "", "", t.AssignedAgent, ""); cErr == nil && candidate != nil {
					_, _ = s.taskSvc.SaveLaunch(ctx, *candidate)
				}
			}
			s.kickTaskLaunches()
		}
	}
}
func (s *Server) drainTaskLaunches(ctx context.Context, now time.Time) {
	for i := 0; i < 4 && !s.inboxStopping.Load(); i++ {
		job, e := s.taskSvc.ClaimLaunch(ctx, now, db.GenerateUUID())
		if e != nil {
			log.Printf("[TaskLaunch] ClaimLaunch error: %v", e)
			return
		}
		if job == nil {
			return
		}
		log.Printf("[TaskLaunch] Claimed launch %s for task %s, starting execution...", job.ID, job.TaskID)
		run, cancel := context.WithTimeout(ctx, 30*time.Second)
		res := s.executeQueuedTaskLaunch(run, *job, true)
		log.Printf("[TaskLaunch] executeQueuedTaskLaunch for %s returned: %s", job.ID, res)
		cancel()
	}
}

// isSuppressedStoppedLaunchReason reports whether a stopped launch's SafeError is an
// internal reconciliation/authorization state that should not be posted to Inbox chat.
func isSuppressedStoppedLaunchReason(safeError string) bool {
	errLower := strings.ToLower(safeError)
	if errLower == "" {
		return true
	}
	for _, needle := range []string{
		"orphan launch",
		"reconciled",
		"terminal status",
		"release activation",
		"completed release",
		"recorded execution",
		"authorization",
	} {
		if strings.Contains(errLower, needle) {
			return true
		}
	}
	return false
}

func (s *Server) publishTaskLaunchOutcome(ctx context.Context, job task.TaskLaunch, state, text string) {
	// Customer / visitor rooms must NEVER receive internal intermediate status dumps or execution errors.
	if s.isCustomerRoom(ctx, job.RoomID) {
		return
	}

	if state == "stopped" {
		errLower := strings.ToLower(job.SafeError)
		// A deduped duplicate closes as done; the completion delivery posts
		// the real outcome. Publishing the launch stop too would tell the
		// room the work "could not start" right before it says "done".
		if strings.Contains(errLower, "already completed and verified") || isSuppressedStoppedLaunchReason(job.SafeError) {
			return
		}
	}

	// A stale parallel inspection is not a blocker for a different, recorded
	// execution. Keep its diagnostic in launch history without alarming the user
	// that approved work could not start while that work is actually running.
	if state == "stopped" && (job.SafeError == staleInspectionLaunchReason || job.SafeError == supersededRecoveryLaunchReason) && s.taskSvc != nil {
		if d, err := s.taskSvc.GetTaskDetail(ctx, job.TaskID); err == nil && d.LatestAttempt != nil {
			a := d.LatestAttempt
			if !a.CancelRequested && a.CanceledAt == nil && (a.Status == task.AttemptStatusRunning || a.Status == task.AttemptStatusQueued) {
				if reader, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
					bound, err := reader.LaunchForAttempt(ctx, a.ID)
					if err == nil && bound != nil && bound.ID != job.ID && bound.TaskID == job.TaskID && bound.OwnerID == job.OwnerID && bound.ProjectID == job.ProjectID && bound.InstructionsHash == job.InstructionsHash {
						return
					}
				}
			}
		}
	}

	// The foreground reply can itself deliver a stopped launch. Wait until that
	// durable reply is reconciled, then avoid a second identical agent bubble.
	if state == "stopped" && job.SourceRequestID != "" {
		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			if requests, e := store.ListInboxRequests(ctx, job.RoomID); e == nil {
				for _, request := range requests {
					if request.RequestID != job.SourceRequestID {
						continue
					}
					if request.State == "queued" || request.State == "running" {
						return
					}
					if request.State == "completed" && request.ReplyID != "" && job.SafeError != "" {
						if message, e := s.projectStudioRepo.GetMessageByID(ctx, request.ReplyID); e == nil && message.RoomID == job.RoomID && strings.Contains(message.Content, "/tasks/"+job.TaskID) && strings.Contains(message.Content, job.SafeError) {
							return
						}
					}
				}
			}
		}
	}

	msgID := delegationMessageID("launch-outcome:" + job.ID + ":" + state)
	if existing, err := s.projectStudioRepo.GetMessageByID(ctx, msgID); err == nil && existing != nil {
		return
	}
	now := time.Now().UTC()
	message := &db.ProjectMessage{ID: msgID, RoomID: job.RoomID, AuthorType: "agent", AuthorID: job.AgentID, AuthorName: "Cuan", Content: text, CreatedAt: now, UpdatedAt: now}
	if s.projectStudioRepo.CreateMessage(ctx, message) == nil {
		s.publishInbox(job.RoomID)
	}
}

func (s *Server) findHealthyTaskAgentFailover(ctx context.Context, ownerID, currentAgentID string, detail *task.TaskDetailResponse, needsVision bool) *db.Agent {
	if s.agentRepo == nil {
		return nil
	}
	agents, err := s.agentRepo.ListAgents(ctx, db.AgentFilter{})
	if err != nil || len(agents) == 0 {
		return nil
	}
	cleanCurrent := strings.TrimPrefix(strings.ToLower(currentAgentID), "@")
	for _, a := range agents {
		if !a.Enabled || (a.Status != db.AgentStatusActive && a.Status != "") {
			continue
		}
		cleanA := strings.TrimPrefix(strings.ToLower(a.ID), "@")
		if cleanA == cleanCurrent || strings.TrimPrefix(cleanA, "agent_") == cleanCurrent || cleanCurrent == "agent_"+cleanA {
			continue
		}
		harness := db.NormalizeHarness(a.Harness, a.Provider)
		if harness != "agy" && harness != "antigravity" && harness != "commandcode" && harness != "claude" {
			continue
		}
		if needsVision && !agentEntitySupportsVision(&a) {
			continue
		}
		if harness == "agy" || harness == "antigravity" {
			if pa, _ := agent.ProviderAccountForConnection(ownerID, a.ID, a.ConnectionID); pa != nil {
				if accountQuotaWindowLive(pa, time.Now()) {
					continue
				}
				if pa.State == "login_required" || pa.State == "unavailable" {
					continue
				}
			}
		}
		candidate := a
		return &candidate
	}
	return nil
}

func agentEntitySupportsVision(a *db.Agent) bool {
	if a == nil {
		return false
	}
	harness := db.NormalizeHarness(a.Harness, a.Provider)
	provider := a.Provider
	if provider == "" {
		provider = harness
	}
	modelID := a.ModelID
	if idx := strings.Index(modelID, "#"); idx != -1 {
		modelID = modelID[idx+1:]
	}
	if agent.ModelReadsImages(provider, modelID) || agent.ModelReadsImages(harness, modelID) {
		return true
	}
	fallbackID := a.FallbackModelID
	if idx := strings.Index(fallbackID, "#"); idx != -1 {
		fallbackID = fallbackID[idx+1:]
	}
	if fallbackID != "" {
		if agent.ModelReadsImages(provider, fallbackID) || agent.ModelReadsImages(harness, fallbackID) {
			return true
		}
	}
	if (harness == "agy" || harness == "antigravity") && (modelID == "" || modelID == "default" || strings.HasPrefix(modelID, "gemini")) {
		return true
	}
	return false
}

// A launch describes admission; its bound attempt owns execution and outcome.
func (s *Server) launchOwnsLatestAttempt(ctx context.Context, job *task.TaskLaunch, detail *task.TaskDetailResponse) (bool, error) {
	if job == nil || detail == nil || detail.LatestAttempt == nil {
		return false, nil
	}
	reader, ok := s.taskSvc.Store().(task.AttemptLaunchStore)
	if !ok {
		return false, errors.New("saved execution identity unavailable")
	}
	bound, err := reader.LaunchForAttempt(ctx, detail.LatestAttempt.ID)
	return bound != nil && bound.ID == job.ID, err
}
