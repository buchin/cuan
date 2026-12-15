package server

import (
	"strings"
	"testing"
)

func TestInboxResponseDiagnosticNeverIncludesCandidateData(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{`not-json PRIVATE_CANDIDATE`, "invalid or ambiguous"},
		{coordinatorJSON("PRIVATE_CANDIDATE", "PRIVATE_CANDIDATE", map[string]string{"data": "PRIVATE_CANDIDATE"}), "unsupported action kind"},
		{coordinatorJSON("PRIVATE_CANDIDATE", "task_reopen", map[string]string{"id": "PRIVATE_CANDIDATE"}), "task reopen payload fields or types"},
		{coordinatorJSON("PRIVATE_CANDIDATE", "task_reopen", map[string]string{"reason": "PRIVATE_CANDIDATE"}), "task reopen identity missing"},
		{coordinatorJSON("file://PRIVATE_CANDIDATE", "", nil), "local file URL"},
		{`{"reply":"PRIVATE_CANDIDATE"}`, "required envelope field"},
		{`{"reply":"PRIVATE_CANDIDATE","topic_title":"","action":null,"extra":"PRIVATE_CANDIDATE"}`, "unexpected envelope"},
		{coordinatorJSON("PRIVATE_CANDIDATE. Silakan pilih di bawah ini.", "", nil), "choice options"},
		{coordinatorJSON("PRIVATE_CANDIDATE", "approval", map[string]string{"title": "PRIVATE_CANDIDATE"}), "action payload"},
		{coordinatorJSON("PRIVATE_CANDIDATE", "delegation", map[string]string{"acceptance_criteria": "PRIVATE_CANDIDATE"}), "delegation payload fields or types"},
		{coordinatorJSON("PRIVATE_CANDIDATE", "delegation", inboxDelegation{Title: "PRIVATE_CANDIDATE"}), "delegation payload constraints"},
	} {
		if _, err := decodeInboxCoordinatorResponse(c.raw); err == nil {
			t.Fatal("diagnostic fixture must remain rejected")
		}
		out := inboxResponseDiagnostic(c.raw)
		if !strings.Contains(out, c.want) || strings.Contains(out, "PRIVATE_CANDIDATE") {
			t.Fatal("unhelpful or private diagnostic", out)
		}
	}
}

func TestInboxReconciliationDiagnosticIdentifiesContractWithoutValues(t *testing.T) {
	for _, item := range []struct{ raw, want string }{
		{`{"reply":"PRIVATE_DATA","topic_title":"PRIVATE_DATA","action":null}`, "topic"},
		{coordinatorJSON("PRIVATE_DATA", "memory", map[string]string{"content": "PRIVATE_DATA"}), "unsupported action"},
		{coordinatorJSON("PRIVATE_DATA", "delegation", map[string]any{"reconcile": true, "scope": "PRIVATE_DATA"}), "unsupported payload"},
		{coordinatorJSON("PRIVATE_DATA", "delegation", inboxDelegation{Title: "PRIVATE_DATA"}), "marker missing"},
		{coordinatorJSON("PRIVATE_DATA", "delegation", inboxDelegation{Reconcile: true, ProjectID: "PRIVATE_DATA", AuthorizationID: "PRIVATE_DATA"}), "title or description missing"},
	} {
		diagnostic := inboxReconciliationResponseDiagnostic(item.raw)
		if !strings.Contains(diagnostic, item.want) || strings.Contains(diagnostic, "PRIVATE_DATA") {
			t.Fatal(diagnostic)
		}
	}
}

func TestReviewContractDiagnosticPreservesRejectionAndPrivacy(t *testing.T) {
	for _, item := range []struct{ raw, category string }{
		{`{"source_review":"pass","decision":"revise","remaining_work":"verification","explanation":"PRIVATE_DATA","revision":"PRIVATE_DATA"}`, "publication classification"},
		{`{"decision":"blocked","manager_action":"continue","explanation":"PRIVATE_DATA"}`, "continuation conflicts"},
		{`{"decision":"revise","explanation":"PRIVATE_DATA"}`, "revision missing"},
		{`{"decision":"pass","explanation":"PRIVATE_DATA","revision":"PRIVATE_DATA"}`, "revision conflicts"},
	} {
		if _, err := parseInboxReviewEvaluation(item.raw); err == nil {
			t.Fatal("invalid review fixture accepted")
		}
		diagnostic := inboxReviewResponseDiagnostic(item.raw)
		if !strings.Contains(diagnostic, item.category) || strings.Contains(diagnostic, "PRIVATE_DATA") {
			t.Fatal("unhelpful or private diagnostic", diagnostic)
		}
		if !strings.Contains(inboxReviewFormatRepairPrompt(item.raw), diagnostic) {
			t.Fatal("review repair lost native rejection category")
		}
	}
}

func TestReviewContractDiagnostic_FencedAndDuplicateFindingLimit(t *testing.T) {
	oversized := strings.Repeat("PRIVATE_DATA", 600)
	fenced := "```json\n{\"decision\":\"pass\",\"finding\":\"" + oversized + "\",\"explanation\":\"PRIVATE_DATA\",\"revision\":\"\"}\n```"
	dupObj := `{"decision":"pass","finding":"` + oversized + `","explanation":"PRIVATE_DATA","revision":""}`
	duplicate := dupObj + dupObj

	for _, raw := range []string{fenced, duplicate} {
		if _, err := parseInboxReviewEvaluation(raw); err == nil {
			t.Fatal("oversized finding fixture accepted")
		}
		diagnostic := inboxReviewResponseDiagnostic(raw)
		if !strings.Contains(diagnostic, "finding exceeds 6000") || strings.Contains(diagnostic, "PRIVATE_DATA") {
			t.Fatalf("unexpected diagnostic: %q", diagnostic)
		}
		if !strings.Contains(inboxReviewFormatRepairPrompt(raw), diagnostic) {
			t.Fatal("review repair lost native rejection category")
		}
	}
}

func TestReviewCandidateCarriesVerdictDistinguishesRepairFromRedo(t *testing.T) {
	for _, item := range []struct {
		raw  string
		want bool
	}{
		{`{"decision":"pass","explanation":"Done.","revision":""}`, true},
		// Wrong field types reject the strict parse, but the verdict is present.
		{`{"decision":"pass","deliverables":[{"url":"https://example.invalid/x"}],"explanation":"Done.","revision":""}`, true},
		// Transport truncated after the decision token.
		{"{\"decision\":\"revise\",\"explanation\":\"Gap yang perlu diperbaiki", true},
		{`{"decision":"unknown","explanation":"Done.","revision":""}`, false},
		// Prose with no verdict: the review must be re-run with its images.
		{"Saya akan memeriksa gambar yang dikirim sekarang.", false},
		{"", false},
		// Legacy text verdicts carry a decision without JSON.
		{"### Evaluasi\n**Status:** LULUS\nSemua kriteria terpenuhi.", true},
		{"### Evaluasi\n**Status:** BELUM LULUS\nMasih ada gap.", true},
	} {
		if got := reviewCandidateCarriesVerdict(item.raw); got != item.want {
			t.Fatalf("reviewCandidateCarriesVerdict(%q)=%t want %t", item.raw, got, item.want)
		}
	}
}

func TestReviewDiagnosticDistinguishesTransportKinds(t *testing.T) {
	unknown := `{"decision":"pass","explanation":"PRIVATE_DATA","revision":"","task_id":"another-task"}`
	if _, err := parseInboxReviewEvaluation(unknown); err == nil {
		t.Fatal("unknown-field review fixture accepted")
	}
	if got := inboxReviewResponseDiagnostic(unknown); !strings.Contains(got, "unknown field") || strings.Contains(got, "PRIVATE_DATA") {
		t.Fatalf("unexpected diagnostic: %q", got)
	}
	mistyped := `{"decision":"pass","deliverables":[{"url":"PRIVATE_DATA"}],"explanation":"Done.","revision":""}`
	if _, err := parseInboxReviewEvaluation(mistyped); err == nil {
		t.Fatal("mistyped review fixture accepted")
	}
	if got := inboxReviewResponseDiagnostic(mistyped); !strings.Contains(got, "field type mismatch") || strings.Contains(got, "PRIVATE_DATA") {
		t.Fatalf("unexpected diagnostic: %q", got)
	}
}

func TestReviewContractAllowsBlockedPublicationWhenSourcePassed(t *testing.T) {
	for _, action := range []string{"wait", "needs_owner"} {
		raw := `{"visual_inspection":"","decision":"blocked","source_review":"pass","finding":"Source verified; publication blocked.","remaining_work":"publication","explanation":"Source passed, waiting for publication.","revision":"","manager_action":"` + action + `","manager_reason":"Deployment configuration missing."}`
		got, err := parseInboxReviewEvaluation(raw)
		if err != nil {
			t.Fatalf("expected %s with source_review=pass and remaining_work=publication to pass, got err: %v", action, err)
		}
		if got.ManagerAction != action || got.RemainingWork != "publication" || got.Decision != "blocked" {
			t.Fatalf("unexpected parsed evaluation: %+v", got)
		}
	}

	invalidWait := `{"visual_inspection":"","decision":"blocked","source_review":"not_checked","finding":"Blocked","remaining_work":"publication","explanation":"Blocked","revision":"","manager_action":"wait","manager_reason":"Waiting"}`
	if _, err := parseInboxReviewEvaluation(invalidWait); err == nil {
		t.Fatal("expected wait with remaining_work=publication and source_review!=pass to fail")
	}
}
