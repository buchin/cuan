package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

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

const maxCapacityRetryCap = 5 * time.Minute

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
				availableAt = earlierTime(earliest, now.Add(maxCapacityRetryCap))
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
				if at := earlierTime(retryAt, now.Add(maxCapacityRetryCap)); at.After(availableAt) {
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
	candidate := task.TaskLaunch{TaskID: t.ID, ProjectID: t.ProjectID, RequestID: launchID, OwnerID: q.OwnerID, RoomID: q.RoomID, SourceRequestID: sourceRequestID, AgentID: launchAgent, Revision: revision, InstructionsHash: task.LaunchInstructionsHash(t.Instructions), CreatedAt: now, AvailableAt: availableAt, ExpiresAt: expires, PublicationAuthority: publicationAuthorityFor(typed, revision), ReadOnly: typed && (strings.HasPrefix(revision, readOnlyLaunchScope) || task.ReadOnlyLaunchRevision(revision))}
	nativeRelease, nativeErr := task.NativeReleaseIntentForLaunch(&t.Task, &candidate)
	if nativeErr != nil {
		return "The native release scope could not be validated. No execution was started."
	}
	if nativeRelease != nil {
		if err := task.ValidateNativeReleaseSource(ctx, s.taskSvc.Store(), &t.Task, nativeRelease); err != nil {
			return "The native release source could not be verified. No execution was started."
		}
		trigger, authorized, err := s.authorizeNativeReleaseLaunch(ctx, candidate, t)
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
	if _, err := s.taskSvc.UpdateTask(ctx, t.ID, "runner", task.UpdateTaskRequest{Status: &status}); err != nil {
		log.Printf("[TaskLaunch] task=%s set queued failed: %v", t.ID, err)
	}

	lane := t.ExecutionCategory
	if lane == "" {
		lane = task.ExecutionCategoryCode
	}
	if s.isProjectLaneActive(ctx, t.ProjectID, lane, t.ID) {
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
	taskLaunchStartedTextID = "Siap, pekerjaan mulai dikerjakan. Ane kabari hasilnya di sini."
	taskLaunchStartedTextEN = "Started working on this task. I’ll report the result here."
)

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
	var quotaRetryAt time.Time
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
			nextAvailable = earlierTime(earliest, now.Add(maxCapacityRetryCap))
			if nextAvailable.Before(now.Add(time.Minute)) {
				nextAvailable = now.Add(time.Minute)
			}
			quotaRetryAt = nextAvailable
		}
		// A task pinned to one brain (failover off) can never use another
		// healthy brain, so the any-brain result above must not shorten its
		// wait. Production launches pinned to a cooling brain requeued every
		// 30s indefinitely while other brains sat healthy (CV, Media and
		// eliminasi tasks, 2026-12-11). Wait out the assigned brain's own
		// window, capped like launch creation in startAuthorizedLaunch.
		if detail != nil {
			if retryAt, ok := s.assignedBrainRetryAt(save, job.OwnerID, detail); ok {
				if at := earlierTime(retryAt, now.Add(maxCapacityRetryCap)); at.After(nextAvailable) {
					nextAvailable = at
					quotaRetryAt = nextAvailable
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
	if state == "queued" && isProjectLaneBusyReason(reason) {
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
		displayReason := reason
		if reason == "The original user authorization is unavailable or cancelled." {
			displayReason = "Izin awal tugas ini sudah dibatalkan atau tidak ditemukan. Kirim pesan baru jika ingin melanjutkan."
		} else if reason == task.InspectionPredecessorPreparationError {
			displayReason = "Pemeriksaan sebelumnya sudah tidak terbaru. Hasil kerja yang ada tetap tersimpan."
		}
		text = "Pekerjaan tersimpan, namun belum dapat dimulai. " + displayReason + link
	}
	if state == "queued" {
		if !quotaRetryAt.IsZero() {
			eta := formatQuotaRetryETA(quotaRetryAt, time.Now().UTC(), isID)
			if isID {
				text = "Kuota AI sedang menunggu pulih (perkiraan coba lagi " + eta + "). Pekerjaan tersimpan dan akan dilanjutkan otomatis." + link
			} else {
				text = "AI provider capacity is cooling down (next automatic retry " + eta + "). The work is saved and will resume automatically." + link
			}
		} else if isID {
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
		if isProjectLaneBusyReason(reason) {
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
		if isID {
			text = taskLaunchStartedTextID + link
		} else {
			text = taskLaunchStartedTextEN + link
		}
	}
	if background && state != "queued" {
		s.publishTaskLaunchOutcome(save, job, state, text)
	}
	return text
}

func formatQuotaRetryETA(retryAt, now time.Time, isID bool) string {
	d := retryAt.Sub(now)
	if d < time.Minute {
		if isID {
			return "sebentar lagi"
		}
		return "shortly"
	}
	mins := int((d + 30*time.Second) / time.Minute)
	if mins >= 60 {
		hours := (mins + 30) / 60
		if isID {
			return fmt.Sprintf("sekitar %d jam lagi", hours)
		}
		return fmt.Sprintf("in about %dh", hours)
	}
	if isID {
		return fmt.Sprintf("sekitar %d menit lagi", mins)
	}
	return fmt.Sprintf("in about %d min", mins)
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

