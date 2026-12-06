package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A review verdict is only comparable with the contract that produced it. Every
// review policy ships in the same prompt, so the contract is a bundle, not a
// list of independent markers.
//
// Each policy used to own a "recover once" branch that minted a whole new review
// whenever the previous review's text lacked its marker. When a release
// introduced several policies at once, one unchanged attempt walked those
// branches one provider turn at a time: the first review lacked every marker,
// each repair carried only the policies of its own branch, and the next call
// found another missing marker. Production turned one failed attempt into six
// reviews (and three assessments of the same digest 3c17d3f1) before the
// assessment ladder parked the task.
//
// The bundle replaces that chain: a verdict is current when the review that
// produced it recorded the current bundle id. One release therefore buys at most
// one fresh review per evidence digest, and an untouched bundle buys none.
const inboxReviewPolicyBundleVersion = "review-policy-bundle-v1"

// inboxReviewPolicies is the single source of truth for the review contract.
// The prompt appends exactly this list, and the bundle id hashes exactly this
// list, so a new policy cannot reach the model without also invalidating older
// verdicts.
func inboxReviewPolicies() []string {
	return []string{
		inboxReportProvenancePolicy,
		inboxReviewAssessmentPolicy,
		inboxVerifierCorrectionPolicy,
		inboxSourceReviewPolicy,
		inboxVerificationReviewPolicy,
		inboxVisualReviewPolicy,
		inboxOperationalReviewPolicy,
		inboxPublicationReviewPolicy,
		inboxOwnershipPolicy,
		inboxReviewProviderPolicy,
	}
}

// inboxReviewPolicyBundleID identifies the exact contract a review ran under.
// The id hashes the policy texts themselves, so changing a policy's wording or
// adding a policy changes the bundle automatically; the version salt only marks
// deliberate contract generations.
func inboxReviewPolicyBundleID() string {
	sum := sha256.Sum256([]byte(inboxReviewPolicyBundleVersion + "\n" + strings.Join(inboxReviewPolicies(), "\n")))
	return hex.EncodeToString(sum[:])[:16]
}

// inboxReviewPolicyBundleMarker is how a review records its contract. It is a
// marker, not authority: the saved assessment still has to bind the evidence
// digest and instructions hash before any verdict is used.
func inboxReviewPolicyBundleMarker() string {
	return "Review policy bundle: " + inboxReviewPolicyBundleID()
}

// inboxReviewPolicyBundleCurrent reports whether a previous review already ran
// under the current contract.
func inboxReviewPolicyBundleCurrent(content string) bool {
	return strings.Contains(content, inboxReviewPolicyBundleMarker())
}

// reviewBundleVerdictCurrent reports whether any completed review of this
// attempt's current evidence already ran under the current contract. The review
// chain may hold several keys (:evaluation:, :publication-assessment:, ...), but
// the contract is shared: one verdict under the current bundle settles the
// evidence no matter which key carried it. Checking every completed review keeps
// a release from minting a migration review on top of a verdict that is already
// current.
func (s *Server) reviewBundleVerdictCurrent(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	if s.projectStudioRepo == nil || d == nil || d.LatestAttempt == nil {
		return false
	}
	digest := inboxReviewEvidenceDigest(d)
	if digest == "" {
		return false
	}
	for _, reviewed := range requests {
		if reviewed.State != "completed" || reviewed.RoomID != d.SourceRoomID || reviewed.MessageID == "" {
			continue
		}
		message, err := s.projectStudioRepo.GetMessageByID(ctx, reviewed.MessageID)
		if err != nil || message == nil || message.AuthorType != "system" || message.AuthorID != "cuan_work_review" {
			continue
		}
		if !strings.Contains(message.Content, "/tasks/"+d.ID) || !strings.Contains(message.Content, "Review evidence digest: "+digest) {
			continue
		}
		if inboxReviewPolicyBundleCurrent(message.Content) {
			return true
		}
	}
	return false
}
