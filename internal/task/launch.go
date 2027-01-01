package task

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TaskLaunch is durable intent to START an authorized task, not a task attempt.
// A route preflight can be repeated; a task attempt is still deduplicated by its
// original request ID. This record never authorizes scope by itself.
type TaskLaunch struct {
	ID, TaskID, ProjectID, RequestID, OwnerID, RoomID, SourceRequestID, AgentID string
	Revision, InstructionsHash, State, LeaseToken, SafeError                    string
	AvailableAt, ExpiresAt, CreatedAt, UpdatedAt                                time.Time
	LeaseUntil                                                                  *time.Time
	Checks                                                                      int
	// PublicationAuthority is the owner-authorized publication scope for this
	// exact launch. Revision also carries execution feedback (coordinator or
	// reviewer prose), so it must never be read as an owner push/deploy ban.
	// Nil means the row predates provenance tracking; readers then fall back to
	// Revision for compatibility.
	PublicationAuthority *string
	// ReadOnly marks an ephemeral read-only observation/verification launch.
	// Stored explicitly so execution lanes, publication policy, and recovery
	// paths read a boolean instead of parsing prose banners out of Revision.
	ReadOnly bool
}

var ErrLaunchLease = errors.New("launch lease is no longer owned")

const MaxTaskFeedbackRunes = 6000
const MaxTaskExecutionRevisionRunes = 16000

// Internal execution envelopes also carry immutable protocol metadata and
// inherited owner constraints. A marker only changes storage bounds; intent
// parsing, original authorization and source validation still govern execution.
func ExecutionRevisionStorageLimit(revision string) int {
	for _, marker := range []string{LiveInspectionMarker, VerificationIntentMarker, NativeReleaseIntentMarker} {
		if strings.Contains(revision, marker) {
			return MaxTaskExecutionRevisionRunes
		}
	}
	return MaxTaskFeedbackRunes
}

type LaunchStore interface {
	SaveLaunch(context.Context, TaskLaunch) (*TaskLaunch, error)
	ClaimLaunch(context.Context, time.Time, string, ...string) (*TaskLaunch, error)
	FinishLaunch(context.Context, string, string, string, time.Time, string) error
	CancelLaunches(context.Context, string, time.Time) (int64, error)
	GetLaunch(context.Context, string) (*TaskLaunch, error)
	LatestLaunch(context.Context, string) (*TaskLaunch, error)
	FinishTaskLaunches(context.Context, string, string) error
	StopActiveLaunches(context.Context, string, string) error
	SupersedeStaleQueuedLaunches(context.Context, string, string) error
	ReconcileOrphanLaunches(context.Context, time.Time, ...func(string) bool) error
	ReconcileStartupLaunches(context.Context, time.Time) error
}

func LaunchID(taskID, requestID string) string {
	return fmt.Sprintf("launch_%x", sha256.Sum256([]byte(taskID+"\x00"+requestID)))
}

// sameLaunch treats publication authority as derived metadata: a row written
// before provenance tracking must not conflict with its own re-dispatch, and an
// unchanged revision already carries the same execution intent. The stored
// authority of an existing row is never silently replaced by a retry.
func sameLaunch(a, b TaskLaunch) bool {
	return a.ID == b.ID && a.TaskID == b.TaskID && a.ProjectID == b.ProjectID && a.RequestID == b.RequestID && a.OwnerID == b.OwnerID && a.RoomID == b.RoomID && a.SourceRequestID == b.SourceRequestID && a.AgentID == b.AgentID && a.Revision == b.Revision && a.InstructionsHash == b.InstructionsHash
}
func normalizeLaunch(j TaskLaunch) (TaskLaunch, error) {
	if j.CreatedAt.IsZero() || j.AvailableAt.Before(j.CreatedAt) || !j.ExpiresAt.After(j.AvailableAt) || j.ProjectID == "" || j.TaskID == "" || j.RequestID == "" || j.OwnerID == "" || j.RoomID == "" || j.SourceRequestID == "" || j.AgentID == "" || j.InstructionsHash == "" || len([]rune(j.Revision)) > ExecutionRevisionStorageLimit(j.Revision) || !j.ExpiresAt.After(j.CreatedAt) {
		return j, ErrInvalidTaskInput
	}
	j.ID = LaunchID(j.TaskID, j.RequestID)
	j.ReadOnly = j.ReadOnly || ReadOnlyLaunchRevision(j.Revision) || strings.HasPrefix(j.Revision, readOnlyIntentScope)
	j.State = "queued"
	j.LeaseToken = ""
	j.LeaseUntil = nil
	j.Checks = 0
	j.SafeError = ""
	j.UpdatedAt = j.CreatedAt
	return j, nil
}
func launchStore(s *Service) (LaunchStore, error) {
	store, ok := s.store.(LaunchStore)
	if !ok {
		return nil, errors.New("durable task launch storage is unavailable")
	}
	return store, nil
}
func (s *Service) SaveLaunch(ctx context.Context, j TaskLaunch) (*TaskLaunch, error) {
	store, e := launchStore(s)
	if e != nil {
		return nil, e
	}
	prepared, e := normalizeLaunch(j)
	if e != nil {
		return nil, e
	}
	saved, e := store.SaveLaunch(ctx, prepared)
	if e == nil {
		return saved, nil
	}
	// A store can commit the row and still lose the response or time out while
	// reading it back. Reconcile by the deterministic identity before telling
	// the owner that authorization was not recorded; otherwise a retry races the
	// launch that already exists and creates a misleading failure.
	reconcileCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	persisted, readErr := store.GetLaunch(reconcileCtx, prepared.ID)
	if readErr != nil || persisted == nil {
		return nil, e
	}
	if !sameLaunch(*persisted, prepared) {
		return nil, ErrRequestConflict
	}
	return persisted, nil
}
func (s *Service) ClaimLaunch(ctx context.Context, now time.Time, token string, ids ...string) (*TaskLaunch, error) {
	store, e := launchStore(s)
	if e != nil {
		return nil, e
	}
	return store.ClaimLaunch(ctx, now, token, ids...)
}
func (s *Service) FinishLaunch(ctx context.Context, id, token, state string, next time.Time, safeError string) error {
	store, e := launchStore(s)
	if e != nil {
		return e
	}
	return store.FinishLaunch(ctx, id, token, state, next, safeError)
}
func (s *Service) CancelLaunches(ctx context.Context, taskID string, now time.Time) (int64, error) {
	store, e := launchStore(s)
	if e != nil {
		return 0, e
	}
	return store.CancelLaunches(ctx, taskID, now)
}
func (s *Service) FinishTaskLaunches(ctx context.Context, taskID string, finalState string) error {
	store, e := launchStore(s)
	if e != nil {
		return e
	}
	return store.FinishTaskLaunches(ctx, taskID, finalState)
}

// StopActiveLaunches transitions active ('claimed', 'started') launches for taskID
// without cancelling pending 'queued' launches (such as newer owner revisions).
func (s *Service) StopActiveLaunches(ctx context.Context, taskID string, finalState string) error {
	store, e := launchStore(s)
	if e != nil {
		return e
	}
	return store.StopActiveLaunches(ctx, taskID, finalState)
}

// SupersedeStaleQueuedLaunches stops pending 'queued' launches for taskID whose
// instructions_hash differs from currentHash so outdated scope revisions do not execute.
func (s *Service) SupersedeStaleQueuedLaunches(ctx context.Context, taskID string, currentHash string) error {
	store, e := launchStore(s)
	if e != nil {
		return e
	}
	return store.SupersedeStaleQueuedLaunches(ctx, taskID, currentHash)
}

func (s *Service) ReconcileOrphanLaunches(ctx context.Context, now time.Time, terminalActive ...func(string) bool) error {
	store, e := launchStore(s)
	if e != nil {
		return e
	}
	return store.ReconcileOrphanLaunches(ctx, now, terminalActive...)
}

func (s *Service) ReconcileStartupLaunches(ctx context.Context, now time.Time) error {
	store, e := launchStore(s)
	if e != nil {
		return e
	}
	return store.ReconcileStartupLaunches(ctx, now)
}

func (s *Service) IsProjectActive(ctx context.Context, projectID string, excludeTaskID string) (bool, error) {
	return s.store.IsProjectActive(ctx, projectID, excludeTaskID)
}

func (s *Service) IsProjectLaneActive(ctx context.Context, projectID string, lane string, excludeTaskID string) (bool, error) {
	return s.store.IsProjectLaneActive(ctx, projectID, lane, excludeTaskID)
}

func (s *Service) GetLaunch(ctx context.Context, id string) (*TaskLaunch, error) {
	store, e := launchStore(s)
	if e != nil {
		return nil, e
	}
	return store.GetLaunch(ctx, id)
}
func validLaunchFinish(state string) bool {
	return state == "queued" || state == "started" || state == "stopped"
}

func (s *Service) LatestLaunch(ctx context.Context, taskID string) (*TaskLaunch, error) {
	store, e := launchStore(s)
	if e != nil {
		return nil, e
	}
	return store.LatestLaunch(ctx, taskID)
}

type LaunchInfo struct {
	Kind        string    `json:"kind,omitempty"`
	State       string    `json:"state"`
	SafeError   string    `json:"safe_error,omitempty"`
	AvailableAt time.Time `json:"available_at"`
}

func (s *Service) launchInfo(ctx context.Context, taskID string) *LaunchInfo {
	if reader, ok := s.store.(launchInfoReader); ok {
		infos, err := reader.LatestLaunchInfos(ctx, []string{taskID})
		if err != nil {
			return nil
		}
		return infos[taskID]
	}
	j, e := s.LatestLaunch(ctx, taskID)
	if e != nil || j == nil {
		return nil
	}
	return &LaunchInfo{State: j.State, SafeError: j.SafeError, AvailableAt: j.AvailableAt, Kind: launchPresentationKind(j.Revision)}
}

func LaunchInstructionsHash(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

// Only interrupted infrastructure recovery may revive a stopped launch.
// Validation, cancellation and authorization failures remain terminal.
func recoverableStoppedLaunch(reason string) bool {
	return reason == "Task is in terminal status." || reason == "Execution stopped during server restart."
}

// Presentation only: these envelopes are saved by the native handoff. This enum
// conveys no authority, payload, credentials or claim that a process is active.
// LaunchPresentationKind returns the canonical attempt/launch phase kind
// ("native_release", "verification", "inspection", or "") encoded in revision.
func LaunchPresentationKind(revision string) string {
	return launchPresentationKind(revision)
}

func launchPresentationKind(revision string) string {
	kind := ""
	for _, item := range []struct{ marker, kind string }{{NativeReleaseIntentMarker, "native_release"}, {VerificationIntentMarker, "verification"}, {LiveInspectionMarker, "inspection"}} {
		if strings.Contains(revision, item.marker) {
			if kind != "" || strings.Count(revision, item.marker) != 1 {
				return ""
			}
			kind = item.kind
		}
	}
	return kind
}
