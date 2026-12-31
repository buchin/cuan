package server

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	cuanPrompt "github.com/buchin/cuan/internal/prompt"
	"github.com/buchin/cuan/internal/task"
)

var inboxReviewTaskLink = regexp.MustCompile(`/tasks/([A-Za-z0-9_-]+)`)

func matchInboxRequestIDOrRetry(actual string, targets ...string) bool {
	for _, target := range targets {
		if target == "" {
			continue
		}
		cur := target
		for i := 0; i <= 5; i++ {
			if actual == cur {
				return true
			}
			cur = db.InboxRetryID(cur)
		}
	}
	return false
}

func (s *Server) inboxTaskReleaseCandidates(d *task.TaskDetailResponse) []string {
	var out []string
	seen := map[string]bool{}
	add := func(rel string) {
		rel = strings.TrimSpace(rel)
		if rel == "" || seen[rel] {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	add(s.activePlatformRelease())
	if d != nil {
		for _, event := range d.Activities {
			if event == nil || event.ActivityType != releaseReEvaluationActivity {
				continue
			}
			var receipt recoveryReceipt
			if json.Unmarshal([]byte(event.Message), &receipt) == nil {
				add(receipt.Release)
			}
		}
	}
	return out
}

// Bind every decision to a current application-generated review and its actual
// attempt. Model text never supplies task IDs, project IDs or authorization.
func (s *Server) inboxReviewedTask(ctx context.Context, q db.InboxRequest) *task.TaskDetailResponse {
	if s.taskSvc == nil || s.projectStudioRepo == nil {
		return nil
	}
	m, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || m == nil || m.RoomID != q.RoomID || m.AuthorType != "system" || m.AuthorID != "cuan_work_review" {
		return nil
	}
	for _, match := range inboxReviewTaskLink.FindAllStringSubmatch(m.Content, -1) {
		d, err := s.taskSvc.GetTaskDetail(ctx, match[1])
		if err != nil || d == nil || d.LatestAttempt == nil {
			continue
		}
		if isCustomerReplyDelivery(q, d) {
			return d
		}
		variations := []string{
			"",
			":resume",
			":retry",
			":retry:provider-recovery:1",
			":retry:provider-recovery:2",
			":retry:resume",
			":resume:retry",
			":retry:resume:retry",
			":resume:retry:resume",
			":retry:resume:retry:resume",
			":retry:resume:retry:resume:retry",
			":resume:retry:resume:retry:resume",
		}
		releases := s.inboxTaskReleaseCandidates(d)
		for _, digest := range inboxReviewEvidenceDigests(d) {
			baseSuffixes := []string{
				":policy:" + inboxReviewPolicyBundleID() + ":" + digest,
				":policy:" + inboxReviewPolicyBundleID() + ":" + digest + ":retry",
				":owner-resume:" + digest,
				":verifier-correction-v6:" + digest,
				":verifier-correction-v6:" + digest + ":retry",
				":verifier-correction-v5:" + digest,
				":verifier-correction-v5:" + digest + ":retry",
				":verifier-correction-v4:" + digest,
				":verifier-correction-v4:" + digest + ":retry",
				":verifier-correction-v3:" + digest,
				":verifier-correction-v3:" + digest + ":retry",
				":verifier-correction-v1:" + digest,
				":verifier-correction-v1:" + digest + ":retry",
				":verifier-correction-v2:" + digest,
				":verifier-correction-v2:" + digest + ":retry",
				":source-assessment:" + digest,
				":source-assessment:" + digest + ":retry",
				":provider-assessment:" + digest,
				":provider-assessment:" + digest + ":retry",
				":manager:" + digest + ":retry",
				":ownership-assessment:" + digest + ":retry",
				":manager:" + digest,
				":ownership-assessment:" + digest,
				"",
				":snapshot",
				":snapshot:evaluation",
				":evidence:" + digest,
				":evidence:" + digest + ":retry",
				":reconcile:" + digest,
				":reconcile:" + digest + ":retry",
				":report-provenance:" + digest,
				":report-provenance:" + digest + ":retry",
				":assessment:" + digest,
				":assessment:" + digest + ":retry",
				":verification-assessment:" + digest,
				":verification-assessment:" + digest + ":retry",
				":visual-assessment-v2:" + digest,
				":visual-assessment-v2:" + digest + ":retry",
				":visual-assessment:" + digest,
				":visual-assessment:" + digest + ":retry",
				":publication-assessment:" + digest,
				":publication-assessment:" + digest + ":retry",
				":operational-assessment:" + digest,
				":operational-assessment:" + digest + ":retry",
			}
			for _, rel := range releases {
				baseSuffixes = append(baseSuffixes,
					":release:"+rel+":"+digest,
					":release:"+rel+":"+digest+":retry",
				)
			}
			evalSuffixes := []string{
				"",
				":evaluation:" + digest,
				":evaluation-v2:" + digest,
				":evaluation-v3:" + digest,
			}
			for _, s1 := range baseSuffixes {
				for _, v1 := range variations {
					for _, s2 := range evalSuffixes {
						if s1 == "" && v1 != "" && s2 == "" {
							continue
						}
						v2s := []string{""}
						if s2 != "" {
							v2s = variations
						}
						for _, v2 := range v2s {
							key := "task-review:" + d.LatestAttempt.ID + s1 + v1 + s2 + v2
							reqMatches := matchInboxRequestIDOrRetry(q.RequestID, delegationMessageID(key), delegationMessageID(key+":resume"))
							msgMatches := q.MessageID == delegationMessageID(key+":input") || q.MessageID == delegationMessageID(key+":resume:input")
							if reqMatches && msgMatches {
								return d
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func (s *Server) inboxReviewData(ctx context.Context, d *task.TaskDetailResponse, approvedPhases ...*phaseApproval) string {
	var phaseContext map[string]any
	// Only the authenticated review entry point supplies validated phase approval;
	// task titles and agent-authored phase markers do not grant this projection.
	if len(approvedPhases) > 0 && approvedPhases[0] != nil {
		phase := approvedPhases[0]
		outcomes := multiPhaseOutcomes(phase.Plan.Plan.Description)
		if outcome, exists := outcomes[phase.Phase]; exists && len(outcomes) > 1 {
			phaseContext = map[string]any{"phase": phase.Phase, "outcome": outcome, "total_phases": len(outcomes), "approved_plan": phase.Plan.Plan.Description}
		}
	}
	var files []conversationAttachment
	var deliveredText []map[string]string
	textBudget := 12000
	if m, err := s.inboxReviewDelivery(ctx, d); err == nil && m != nil && m.AuthorType == "agent" && m.ReplyToID != nil && *m.ReplyToID == d.SourceMessageID {
		_, ids := decodeAttachmentMessage(m.Content)
		if owner, err := s.taskArtifactOwner(ctx, d); err == nil {
			for _, id := range ids {
				if a, path, err := loadAttachment(owner, id); err == nil {
					files = append(files, a)
					if reviewableTextMediaType(a.Type) && textBudget > 0 {
						if excerpt, scope, err := reviewTextExcerpt(path, min(6000, textBudget)); err == nil && excerpt != "" {
							deliveredText = append(deliveredText, map[string]string{"attachment_id": a.ID, "name": a.Name, "untrusted_excerpt": excerpt, "excerpt_scope": scope})
							textBudget -= len(excerpt)
						}
					}
				}
			}
		}
	}
	var originalScopeRequirements []string
	if len(d.DoDChecklist) == 0 {
		originalScopeRequirements = cuanPrompt.ApprovedScopeRequirements(d.Instructions)
	}
	checklist := d.DoDChecklist
	// Only the saved task checklist is authoritative. Parsing all instructions
	// would turn transport metadata and safety rules into completion criteria.

	reported := inboxReportEvidence(d)
	verification := task.AttemptVerificationEvidence(d)
	goal, guidance, guidanceErr := project.TaskReviewGuidance(d.Instructions)
	guidanceError := ""
	if guidanceErr != nil {
		guidanceError = guidanceErr.Error()
	}

	scope, scopeVerified, _ := s.inboxReviewRepositoryScope(ctx, d)
	continuation := ""
	if reader, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
		if launch, err := reader.LaunchForAttempt(ctx, d.LatestAttempt.ID); err == nil && launch != nil {
			continuation = launch.Revision
		}
	}
	approvedScope, approvedContinuation := s.inboxApprovedTaskScope(ctx, d)
	ownership := s.executionAcceptanceOwnership(ctx, d)
	payload := map[string]any{
		"approved_phase_context":         phaseContext,
		"approved_task_scope":            approvedScope,
		"github_connection_observation":  githubReviewObservation(d),
		"registered_project":             s.registeredReviewProject(ctx, d),
		"manager_context":                managerReviewContext(d),
		"native_execution_timing":        s.inboxReviewTiming(ctx, d),
		"saved_execution_intent":         s.managerExecutionIntent(ctx, d),
		"running_project_release":        s.runningProjectRelease(ctx, d),
		"publication_context":            s.inboxReviewPublication(ctx, d),
		"execution_scope":                scope,
		"original_request":               truncateProjectText(project.TaskScopeInstructions(d.Instructions), 16000),
		"saved_project_goal":             truncateProjectText(goal, 2000),
		"saved_project_instructions":     truncateProjectText(guidance, 4000),
		"task_status":                    d.Status,
		"execution_status":               d.LatestAttempt.Status,
		"reported_summary":               truncateProjectText(reported.Summary, 6000),
		"reported_verification":          truncateProjectText(reported.Verification, 6000),
		"reported_attempt_id":            reported.AttemptID,
		"report_provenance":              reported.Provenance,
		"acceptance_checklist":           checklist,
		"runner_verification":            truncateProjectText(verification.Current, 6000),
		"change_evidence":                task.AttemptChangeEvidence(d),
		"scope_acceptance_audit":         scopeAcceptanceReviewData(d),
		"runner_verification_attempt_id": verification.AttemptID,
		"runner_verification_provenance": verification.Provenance,
	}
	setIfNonEmpty := func(key, val string) {
		if val != "" {
			payload[key] = val
		}
	}
	setIfNonNil := func(key string, val any) {
		if val == nil {
			return
		}
		rv := reflect.ValueOf(val)
		switch rv.Kind() {
		case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice:
			if rv.IsNil() {
				return
			}
		}
		payload[key] = val
	}
	if s.isCustomerRoom(ctx, d.SourceRoomID) {
		payload["customer_room"] = true
		if recent := s.recentVisibleRoomExcerpt(ctx, d.SourceRoomID, 8, 4000); len(recent) > 0 {
			payload["recent_conversation"] = recent
		}
	}
	if followups := s.inboxReviewOwnerFollowups(ctx, d); len(followups) > 0 {
		payload["owner_followups"] = followups
	}
	setIfNonNil("account_outcome_context", s.accountOutcomeReviewContext(ctx, d))
	setIfNonEmpty("current_execution_revision", truncateProjectText(continuation, 9000))
	if len(originalScopeRequirements) > 0 {
		payload["original_scope_requirements"] = originalScopeRequirements
	}
	setIfNonNil("native_preparation_history", s.inboxNativePreparationHistory(ctx, d))
	setIfNonNil("native_release_failure", s.inboxNativeReleaseFailure(ctx, d))
	setIfNonNil("live_result_context", s.liveInspectionReviewContext(ctx, d))
	if len(deliveredText) > 0 {
		payload["delivered_text"] = deliveredText
	}
	if recoveredVerificationOutputs(d) {
		payload["staged_outputs_recovered"] = true
	}
	imgs := s.inboxReviewImages(ctx, d)
	if len(imgs) > 0 {
		payload["delivered_images"] = imgs
	}
	if task.ProjectChecksPassed(d) {
		payload["native_project_checks_passed"] = true
	}
	setIfNonNil("native_visual_verification", nativeVisualReviewData(d))
	setIfNonNil("verification_context", s.verificationReviewContext(ctx, d))
	setIfNonNil("verifier_correction_context", s.verifierCorrectionContext(ctx, d))
	if scope.ReadOnlyRepository && scopeVerified {
		payload["repository_scope_verified"] = true
	}
	setIfNonNil("failed_repository_observation", failedRepositoryObservation(d, scope.ReadOnlyRepository))
	if failedPaths := task.FailedCheckRevalidationPaths(d); len(failedPaths) > 0 {
		payload["failed_project_check_paths"] = failedPaths
	}
	setIfNonEmpty("approved_continuation", truncateProjectText(approvedContinuation, 9000))
	if len(files) > 0 {
		payload["delivered_files"] = files
	}
	setIfNonEmpty("project_guidance_error", guidanceError)
	if deliv := task.AttemptDeliverables(d); len(deliv) > 0 {
		payload["reported_deliverables"] = deliv
	}
	setIfNonEmpty("historical_report", truncateProjectText(reported.HistoricalReport, 3000))
	setIfNonEmpty("historical_report_attempt_id", reported.HistoricalAttemptID)
	setIfNonEmpty("historical_summary", truncateProjectText(reported.HistoricalSummary, 3000))
	setIfNonEmpty("historical_verification", truncateProjectText(reported.HistoricalVerification, 3000))
	setIfNonNil("coordinator_publication_criteria", coordinatorPublicationCriteria(d, ownership))
	setIfNonEmpty("execution_limitation", truncateProjectText(d.LatestAttempt.ErrorMessage, 1000))
	setIfNonEmpty("historical_runner_verification", truncateProjectText(verification.Historical, 6000))
	raw, _ := json.Marshal(payload)
	return string(raw)
}

