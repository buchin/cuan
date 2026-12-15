package server

import "testing"

// The two publication-gap findings are persisted review contract text. If the
// canonical constants drift from the sentences stored in existing assessments,
// recovery silently stops working. This test pins the contract.
func TestPublicationGapFindingsAreCanonical(t *testing.T) {
	tests := []struct {
		name    string
		finding string
		want    bool
	}{
		{"uncontained", publicationGapUncontained, true},
		{"incomplete", publicationGapIncomplete, true},
		{"re-cased by reviewer", "rilis HASIL yang diperiksa belum tuntas.", true},
		{"wrapped in prose", "Review finding: " + publicationGapIncomplete + " (see details)", true},
		{"unrelated finding", "Implementasi belum menangani unggahan logo.", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPublicationGapFinding(tt.finding); got != tt.want {
				t.Fatalf("isPublicationGapFinding(%q) = %v, want %v", tt.finding, got, tt.want)
			}
		})
	}
}

// pendingPublicationFromAssessment must let structured fields win. A revision
// that already says "publication" is a publication gap even when the finding
// text mentions something unrelated; and a "verification" revision needs the
// gap finding because the structured state alone is ambiguous.
func TestPendingPublicationFromAssessmentPrefersStructure(t *testing.T) {
	tests := []struct {
		name       string
		assessment inboxReviewEvaluation
		want       bool
	}{
		{
			name: "source pass with publication remaining",
			assessment: inboxReviewEvaluation{
				SourceReview:  "pass",
				Decision:      "revise",
				RemainingWork: "publication",
				Finding:       "",
			},
			want: true,
		},
		{
			// Structure wins over text: publication work is stated, so an
			// unrelated finding cannot demote it.
			name: "publication remaining with unrelated finding",
			assessment: inboxReviewEvaluation{
				Decision:      "revise",
				RemainingWork: "publication",
				Finding:       "Implementasi belum menangani unggahan logo.",
			},
			want: true,
		},
		{
			name: "verification remaining with publication gap finding",
			assessment: inboxReviewEvaluation{
				Decision:      "revise",
				RemainingWork: "verification",
				Finding:       publicationGapUncontained,
			},
			want: true,
		},
		{
			// Ambiguous structure and unrelated text: do not invent a retry.
			name: "verification remaining with unrelated finding",
			assessment: inboxReviewEvaluation{
				Decision:      "revise",
				RemainingWork: "verification",
				Finding:       "Implementasi belum menangani unggahan logo.",
			},
			want: false,
		},
		{
			name: "verification remaining with no finding",
			assessment: inboxReviewEvaluation{
				Decision:      "revise",
				RemainingWork: "verification",
			},
			want: false,
		},
		{
			name: "external remaining is never auto-applied",
			assessment: inboxReviewEvaluation{
				Decision:      "revise",
				RemainingWork: "external",
				Finding:       publicationGapIncomplete,
			},
			want: false,
		},
		{
			name: "pass source review without publication work",
			assessment: inboxReviewEvaluation{
				SourceReview:  "pass",
				Decision:      "pass",
				RemainingWork: "none",
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pendingPublicationFromAssessment(tt.assessment); got != tt.want {
				t.Fatalf("pendingPublicationFromAssessment(%+v) = %v, want %v", tt.assessment, got, tt.want)
			}
		})
	}
}
