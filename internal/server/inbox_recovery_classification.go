package server

import (
	"strings"

	"github.com/buchin/cuan/internal/db"
)

// The two publication-gap findings are part of the saved review contract: they
// are persisted inside reviewAssessmentRecord and later read back to decide
// whether a verified result may still be auto-applied. They were duplicated as
// string literals in three files, so a wording change in one place silently
// disabled recovery in another. One definition, one predicate. The
// uncontained wording is defined once in the db package because the storage
// layer's inbox search must recognise the same hidden notice.
const (
	// The result commit exists but is not contained in the observed live
	// release. Its work is real; only publication is unfinished.
	publicationGapUncontained = db.PublicationGapUncontained
	// No live release could be observed to contain the result commit at all.
	publicationGapIncomplete = "Bukti rilis hasil pekerjaan belum lengkap."
)

// isPublicationGapFinding reports whether a saved finding belongs to the
// publication-gap class. Matching is case-insensitive so a reviewer that
// re-cased the sentence cannot fall out of the recovery path.
func isPublicationGapFinding(finding string) bool {
	lower := strings.ToLower(strings.TrimSpace(finding))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, strings.ToLower(publicationGapUncontained)) ||
		strings.Contains(lower, strings.ToLower(publicationGapIncomplete))
}

// pendingPublicationFromAssessment is the single decision used by both the
// review-evaluation path and the background queue recovery. It prefers the
// structured assessment fields and only falls back to the finding text when the
// structured state is ambiguous ("verification" without a stated remaining work
// class), because the structured fields are the contract the reviewer must fill.
func pendingPublicationFromAssessment(a inboxReviewEvaluation) bool {
	if a.SourceReview == "pass" && a.RemainingWork == "publication" {
		return true
	}
	if a.Decision != "revise" {
		return false
	}
	if a.RemainingWork != "publication" && a.RemainingWork != "verification" {
		return false
	}
	// Structured signal: the reviewer already classified the remaining work as
	// publication. No text inspection is required or wanted.
	if a.RemainingWork == "publication" {
		return true
	}
	// Ambiguous structured state: only a publication-gap finding may promote a
	// "verification" assessment into an auto-apply retry.
	return isPublicationGapFinding(a.Finding)
}
