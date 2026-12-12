package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

// Evidence revisions, unlike task status or timestamps, justify one new review.
func inboxReviewEvidenceDigest(d *task.TaskDetailResponse) string {
	return inboxReviewEvidenceDigestForPublicationPolicy(d, inboxPublicationReviewPolicy)
}

func inboxReviewEvidenceDigests(d *task.TaskDetailResponse) []string {
	if d == nil {
		return nil
	}
	seen := make(map[string]bool)
	var result []string
	add := func(digest string) {
		if digest != "" && !seen[digest] {
			seen[digest] = true
			result = append(result, digest)
		}
	}
	// Every form is offered in the normalized digest (current saves) and the
	// legacy digest (assessments saved before DoD completion was normalized
	// out, under either publication policy). The legacy forms only match
	// while the completion flags still equal their saved state; a saved
	// assessment whose flags acceptance has since completed is superseded by
	// a fresh review, which the watchdog queues because no settled verdict
	// exists for the current evidence.
	addDetailForm := func(detail *task.TaskDetailResponse) {
		add(inboxReviewEvidenceDigest(detail))
		add(inboxReviewEvidenceDigestForPublicationPolicy(detail, previousPublicationReviewPolicy))
		add(inboxReviewEvidenceDigestLegacyForPublicationPolicy(detail, inboxPublicationReviewPolicy))
		add(inboxReviewEvidenceDigestLegacyForPublicationPolicy(detail, previousPublicationReviewPolicy))
	}
	addDetail := func(detail *task.TaskDetailResponse) {
		addDetailForm(detail)

		cleanNote := detail.CompleteNote
		for _, marker := range []string{"🚀 Perubahan telah diverifikasi aktif pada rilis live", "🚀 Perubahan telah berhasil diterapkan"} {
			if idx := strings.Index(cleanNote, marker); idx >= 0 {
				cleanNote = strings.TrimSpace(cleanNote[:idx])
			}
		}
		if cleanNote != detail.CompleteNote && cleanNote != "" {
			copyClean := *detail
			copyClean.CompleteNote = cleanNote
			addDetailForm(&copyClean)
		}

		if detail.LatestAttempt != nil {
			var pubObs []*task.TaskActivity
			var otherActivities []*task.TaskActivity
			for _, a := range detail.Activities {
				if a != nil && a.TaskID == detail.ID && a.AttemptID != nil && *a.AttemptID == detail.LatestAttempt.ID && a.ActivityType == publicationConfigurationActivity && a.Author == "coordinator" {
					pubObs = append(pubObs, a)
				} else {
					otherActivities = append(otherActivities, a)
				}
			}
			if len(pubObs) > 0 {
				copyNoPub := *detail
				copyNoPub.Activities = otherActivities
				addDetailForm(&copyNoPub)

				for _, obs := range pubObs {
					copyObs := *detail
					copyObs.Activities = append(append([]*task.TaskActivity{}, otherActivities...), obs)
					addDetailForm(&copyObs)
				}
			}
		}
	}

	addDetail(d)
	if restored := appliedCommitRestoredDetail(d); restored != nil {
		addDetail(restored)
	}
	return result
}

// appliedCommitRestoredDetail reconstructs the pre-apply identity of the
// latest attempt's evidence. Auto-apply replaces the task's CommitSHA with
// the applied merge commit after the review assessment was saved, and
// AttemptChangeEvidence then reports the runner record invalid
// (ResultCommit != CommitSHA), silently changing the evidence digest. Every
// digest-bound reader — release-sweep classification, publication
// reconciliation, completion guards — lost the saved assessment the moment
// publication succeeded, parking the task blocked with no driver (observed
// in production: a routine audit task applied to dev and deployed, then
// invisible to the sweep forever). Publication is the expected next step of
// the reviewed work, not new evidence, so the pre-apply digest variants are
// legitimate candidates exactly like the applied-footer variants above.
func appliedCommitRestoredDetail(d *task.TaskDetailResponse) *task.TaskDetailResponse {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.RunnerID == "" {
		return nil
	}
	a := d.LatestAttempt
	for _, event := range d.Activities {
		if event == nil || event.TaskID != d.ID || event.AttemptID == nil || *event.AttemptID != a.ID || event.ID != "verification:"+a.ID || event.ActivityType != task.ActivityTypeRunnerVerification || event.Author != a.RunnerID {
			continue
		}
		var record struct {
			Changes *task.RunnerChangeRecord `json:"changes"`
		}
		if json.Unmarshal([]byte(event.Message), &record) != nil || record.Changes == nil || record.Changes.ResultCommit == "" {
			continue
		}
		if record.Changes.ResultCommit == d.CommitSHA || !releaseObjectID.MatchString(record.Changes.ResultCommit) {
			return nil
		}
		restored := *d
		restored.CommitSHA = record.Changes.ResultCommit
		return &restored
	}
	return nil
}

func inboxReviewEvidenceDigestMatches(d *task.TaskDetailResponse, digest string) bool {
	for _, candidate := range inboxReviewEvidenceDigests(d) {
		if candidate == digest {
			return true
		}
	}
	return false
}

func inboxReviewEvidenceDigestForPublicationPolicy(d *task.TaskDetailResponse, publicationPolicy string) string {
	return inboxReviewEvidenceDigestForPolicy(d, publicationPolicy, true)
}

// inboxReviewEvidenceDigestLegacyForPublicationPolicy reproduces the digest
// form saved before DoD completion flags were normalized out of the evidence
// identity. Matching keeps those saved assessments visible; new saves use the
// normalized form.
func inboxReviewEvidenceDigestLegacyForPublicationPolicy(d *task.TaskDetailResponse, publicationPolicy string) string {
	return inboxReviewEvidenceDigestForPolicy(d, publicationPolicy, false)
}

func inboxReviewEvidenceDigestForPolicy(d *task.TaskDetailResponse, publicationPolicy string, normalizeDoDCompletion bool) string {
	// DoD completion is acceptance bookkeeping: the completion funnel, the
	// deploy coordinator and pass finalization complete every item in the
	// same update that closes the task. Including the flags made the saved
	// assessment vanish at the moment it was applied, so the visual audit
	// reopened the finished task and no actor re-reviewed it (production: a
	// routine audit task flipped done -> review and stranded there). The
	// item identities and texts remain evidence; only Completed is ignored.
	checklist := d.DoDChecklist
	if normalizeDoDCompletion {
		checklist = make([]task.DoDItem, len(d.DoDChecklist))
		for i, item := range d.DoDChecklist {
			checklist[i] = task.DoDItem{Evidence: item.Evidence, ID: item.ID, Text: item.Text}
		}
	}
	parts := []any{"owner-continuation-budget-v2", d.Summary, d.CompleteNote, checklist, d.TestSummary}
	if d.ExecutionCategory == task.ExecutionCategoryCode {
		parts = append(parts, inboxIndependentCodeReviewPolicy, publicationPolicy)
	}
	if nativePHPPrerequisiteFailure(d) != "" {
		parts = append(parts, inboxPrerequisiteReviewPolicy)
	}
	if nativeProjectCheckFailure(d) != "" {
		parts = append(parts, inboxProjectCheckFailurePolicy)
	}
	parts = append(parts, task.AttemptChangeEvidence(d))
	if audit := scopeAcceptanceReviewData(d); audit != nil {
		parts = append(parts, audit)
	}
	if observed := publicationConfigurationObservation(d); observed != nil {
		parts = append(parts, observed.Message)
	}
	if event, _ := githubObservation(d); event != nil {
		parts = append(parts, event.Message)
	}
	if observation := failedRepositoryObservation(d, true); observation != nil {
		parts = append(parts, observation)
	}
	// Acceptance may replace the user-facing summary. Machine evidence remains
	// immutable; that presentation change must not invalidate its visual review.
	if evidence := inboxReportEvidence(d); evidence.Provenance == "current_runner_finalization" {
		parts[1], parts[2] = evidence.Summary, evidence.Verification
	}
	if d.LatestAttempt != nil {
		for _, a := range d.Activities {
			if a != nil && a.TaskID == d.ID && a.AttemptID != nil && *a.AttemptID == d.LatestAttempt.ID && a.ActivityType == recoveredVerificationArtifactsActivity && a.Author == "coordinator" {
				parts = append(parts, a.Message)
			}
		}
	}
	if deliverables := task.AttemptDeliverables(d); len(deliverables) > 0 {
		parts = append(parts, deliverables)
	}
	raw, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func inboxReviewEvidenceChanged(d *task.TaskDetailResponse, previous string) bool {
	const marker = "Review evidence digest: "
	if i := strings.Index(previous, marker); i >= 0 {
		saved := strings.Fields(previous[i+len(marker):])
		return len(saved) > 0 && !inboxReviewEvidenceDigestMatches(d, saved[0])
	}
	// Legacy reviews persisted the bounded report directly, without a digest.
	return strings.TrimSpace(d.CompleteNote) != "" && !strings.Contains(previous, truncateProjectText(d.CompleteNote, 6000))
}

// A prose report or a marker from an older attempt cannot replace runner evidence.
func (s *Server) inboxReviewRepositoryScope(ctx context.Context, d *task.TaskDetailResponse) (executionpolicy.PublicationPolicy, bool, error) {
	policy, err := s.taskPublicationPolicy(ctx, d)
	if err != nil {
		return policy, false, err
	}
	// taskPublicationPolicy resolves a verification/inspection detail back to
	// its source attempt, whose writable policy would make the unchanged
	// check vacuous. The receipt belongs to the latest attempt itself: when
	// that attempt ran read-only, only its own runner receipt proves the
	// repository stayed unchanged.
	ownPolicy := policy
	if s.taskSvc != nil && d.LatestAttempt != nil {
		own, ownErr := s.taskSvc.AttemptPublicationPolicy(ctx, d.ID, d.LatestAttempt.ID)
		if ownErr != nil {
			return policy, false, ownErr
		}
		ownPolicy = own
	}
	if !ownPolicy.ReadOnlyRepository {
		return policy, true, nil
	}
	if d.LatestAttempt == nil {
		return policy, false, nil
	}
	for _, act := range d.Activities {
		if act != nil && act.ActivityType == "repository_scope_verified" && act.NewStatus == "read_only" && act.AttemptID != nil && *act.AttemptID == d.LatestAttempt.ID && act.Author == d.LatestAttempt.RunnerID {
			return policy, true, nil
		}
	}
	return policy, false, nil
}
