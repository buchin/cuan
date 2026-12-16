package task

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVerificationIdentityBindsSourceAttemptAndRetainsLegacyHistory(t *testing.T) {
	commit := strings.Repeat("a", 40)
	item := &Task{ID: "task", ProjectID: "project", SourceRoomID: "room", Instructions: "approved scope"}
	proof := VerificationIntent{SourceAttemptID: "new-source", SourceCommit: commit, InstructionsHash: LaunchInstructionsHash(item.Instructions), OwnerID: "owner", RoomID: "room", SourceRequestID: "approval", AssessmentRequestID: "assessment", SourceVerificationHash: strings.Repeat("b", 64)}
	bound := VerificationRequestID(item.ID, commit, proof.SourceAttemptID)
	if bound == VerificationRequestID(item.ID, commit) || bound == VerificationRequestID(item.ID, commit, "old-source") || bound != VerificationRequestID(item.ID, commit, proof.SourceAttemptID) {
		t.Fatal("verification identity collided or lost retry stability")
	}
	for _, source := range []string{"new-source", "old-source"} {
		proof.SourceAttemptID = source
		raw, _ := json.Marshal(proof)
		launch := &TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, OwnerID: proof.OwnerID, RoomID: proof.RoomID, SourceRequestID: proof.SourceRequestID, InstructionsHash: proof.InstructionsHash, RequestID: bound, Revision: VerificationIntentMarker + string(raw)}
		_, err := VerificationIntentForLaunch(item, launch)
		if (err == nil) != (source == "new-source") {
			t.Fatal("source attempt was not bound to its execution identity", source, err)
		}
		launch.RequestID = VerificationRequestID(item.ID, commit)
		if _, err := VerificationIntentForLaunch(item, launch); err != nil {
			t.Fatal("legacy history became unreadable", err)
		}
	}
}

func TestVerificationIntentRequiresExactAuthorization(t *testing.T) {
	source := strings.Repeat("a", 40)
	task := &Task{ID: "task", SourceRoomID: "room", ProjectID: "project", Instructions: "approved scope"}
	proof := VerificationIntent{SourceAttemptID: "source", SourceCommit: source, InstructionsHash: LaunchInstructionsHash(task.Instructions), OwnerID: "owner", RoomID: "room", SourceRequestID: "approval", AssessmentRequestID: "assessment", SourceVerificationHash: strings.Repeat("b", 64)}
	launch := &TaskLaunch{TaskID: task.ID, ProjectID: task.ProjectID, RequestID: VerificationRequestID(task.ID, source), OwnerID: proof.OwnerID, RoomID: proof.RoomID, SourceRequestID: proof.SourceRequestID, InstructionsHash: proof.InstructionsHash}
	for _, scenario := range []string{"valid", "valid capacity", "capacity without parent", "capacity with runtime", "unknown recovery", "empty owner", "empty room", "empty approval", "wrong scope", "wrong commit", "wrong request", "duplicate", "runtime only", "parent only", "wrong runtime", "recovery wrong request"} {
		t.Run(scenario, func(t *testing.T) {
			p, j := proof, *launch
			switch scenario {
			case "valid capacity", "capacity with runtime", "unknown recovery":
				p.RecoveryAttemptID = "prior-verifier"
				p.RecoveryCause = "capacity"
				j.RequestID = VerificationRecoveryRequestID(task.ID, source)
				if scenario == "capacity with runtime" {
					p.RuntimeFingerprint = strings.Repeat("a", 64)
				}
				if scenario == "unknown recovery" {
					p.RecoveryCause = "other"
				}
			case "capacity without parent":
				p.RecoveryCause = "capacity"
			case "empty owner":
				p.OwnerID = ""
				j.OwnerID = ""
			case "empty room":
				p.RoomID = ""
				j.RoomID = ""
			case "empty approval":
				p.SourceRequestID = ""
				j.SourceRequestID = ""
			case "wrong scope":
				p.InstructionsHash = "other"
			case "wrong commit":
				p.SourceCommit = "short"
			case "runtime only":
				p.RuntimeFingerprint = strings.Repeat("a", 64)
			case "parent only":
				p.RecoveryAttemptID = "prior-verifier"
			case "wrong runtime":
				p.RecoveryAttemptID = "prior-verifier"
				p.RuntimeFingerprint = strings.Repeat("z", 64)
			case "recovery wrong request":
				p.RecoveryAttemptID = "prior-verifier"
				p.RuntimeFingerprint = strings.Repeat("a", 64)
			case "wrong request":
				j.RequestID = "other"
			}
			raw, _ := json.Marshal(p)
			j.Revision = VerificationIntentMarker + string(raw)
			if scenario == "duplicate" {
				j.Revision += "\n" + j.Revision
			}
			got, err := VerificationIntentForLaunch(task, &j)
			if scenario == "valid" || scenario == "valid capacity" {
				if err != nil || got == nil {
					t.Fatalf("valid rejected %v", err)
				}
			} else if err == nil {
				t.Fatal("invalid authorization accepted")
			}
		})
	}
}
func TestProjectChecksPassedRejectsUntrustedEvidence(t *testing.T) {
	id := "attempt"
	a := &TaskAttempt{ID: id, TaskID: "task", RunnerID: "runner", Status: AttemptStatusSucceeded}
	d := &TaskDetailResponse{Task: Task{ID: "task"}, LatestAttempt: a}
	for _, c := range []struct {
		author, summary string
		want            bool
	}{
		{"runner", "Project verification: test.sh --fast (exit 0)", true},
		{"runner", "Project verification: registered PHPUnit targets (exit 0)\nOK (1 test)", true},
		{"runner", "Project verification: php vendor/bin/phpunit --colors=never (exit 0)\nOK (107 tests, 294 assertions)", true},
		{"runner", "Project verification: php vendor/bin/pest (exit 0)", true},
		{"runner", "Project verification: php artisan test (exit 0)", true},
		{"runner", "Project verification: go test ./... (exit 0)", true},
		{"runner", "Project verification: npm test --if-present (exit 0)", true},
		{"runner", "Project verification: pytest -q (exit 0)", true},
		{"runner", "Project verification: cargo test (exit 0)", true},
		{"runner", "Project verification: documentation change only; no code checks required (exit 0)", true},
		{"agent", "Project verification: test.sh --fast (exit 0)", false},
		{"runner", "No project verifier available", false},
		{"runner", "Project verification: test.sh --fast (exit 1)", false},
		{"runner", "Project verification: php vendor/bin/phpunit --colors=never (exit 1)", false},
		{"runner", "Project verification incomplete: php vendor/bin/phpunit (exit 0)", false},
	} {
		raw, _ := json.Marshal(RunnerVerificationRecord{Summary: c.summary})
		d.Activities = []*TaskActivity{{TaskID: "task", AttemptID: &id, ActivityType: ActivityTypeRunnerVerification, Author: c.author, Message: string(raw)}}
		if got := ProjectChecksPassed(d); got != c.want {
			t.Fatalf("author %s summary %s accepted=%v, want=%v", c.author, c.summary, got, c.want)
		}
	}
}

func TestProjectVerificationUnavailableRequiresRunnerEvidence(t *testing.T) {
	id := "attempt"
	succeeded := &TaskAttempt{ID: id, TaskID: "task", RunnerID: "runner", Status: AttemptStatusSucceeded}
	failed := &TaskAttempt{ID: id, TaskID: "task", RunnerID: "runner", Status: AttemptStatusFailed}
	for _, c := range []struct {
		name    string
		attempt *TaskAttempt
		author  string
		summary string
		want    bool
		passed  bool
		settled bool
	}{
		{"supported verifier unavailable", succeeded, "runner", NoSupportedProjectVerifierSummary, true, false, true},
		{"legacy verifier unavailable", succeeded, "runner", NoProjectVerifierSummary, true, false, true},
		{"checks passed is not unavailable", succeeded, "runner", "Project verification: test.sh --fast (exit 0)", false, true, true},
		{"failed attempt is not settled", failed, "runner", NoSupportedProjectVerifierSummary, false, false, false},
		{"agent prose cannot manufacture it", succeeded, "agent", NoSupportedProjectVerifierSummary, false, false, false},
		{"missing runner identity", succeeded, "", NoSupportedProjectVerifierSummary, false, false, false},
		{"partial text is not the contract", succeeded, "runner", "No supported project verifier was available", false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw, _ := json.Marshal(RunnerVerificationRecord{Summary: c.summary})
			d := &TaskDetailResponse{Task: Task{ID: "task"}, LatestAttempt: c.attempt, Activities: []*TaskActivity{{TaskID: "task", AttemptID: &id, ActivityType: ActivityTypeRunnerVerification, Author: c.author, Message: string(raw)}}}
			if got := ProjectVerificationUnavailable(d); got != c.want {
				t.Fatalf("unavailable=%v, want %v", got, c.want)
			}
			if got := ProjectChecksPassed(d); got != c.passed {
				t.Fatalf("passed=%v, want %v", got, c.passed)
			}
			if got := ProjectChecksSettled(d); got != c.settled {
				t.Fatalf("settled=%v, want %v", got, c.settled)
			}
			if got := VerificationSourceSettled(d); got != c.settled {
				t.Fatalf("source settled=%v, want %v", got, c.settled)
			}
			if c.want && VerificationSourceChecksPassed(d) {
				t.Fatal("unavailable evidence was admitted as a tested source")
			}
		})
	}
}

// A typed marker only counts when it heads the revision. Execution prose that
// quotes marker text (owner-continuation basis wraps, recovery context,
// agent reports) must parse as no intent, or the launch is permanently
// poisoned: every recovery gate that consults the parsers refuses the task
// forever (production: a progress-stalled execution whose basis-wrapped
// revision quoted the verification marker parked blocked with no recovery).
// Anchored malformed intents stay errors so genuine typed launches keep
// their strict contract.
func TestAnchoredIntentParsingIgnoresQuotedMarkers(t *testing.T) {
	item := &Task{ID: "task", ProjectID: "project", SourceRoomID: "room", Instructions: "approved scope"}
	quoted := map[string]string{
		"verification marker in basis prose": VerificationIntentMarker + `{}`,
		"verification phrase in prose":       "Cuan verification-only intent",
		"live inspection marker in prose":    LiveInspectionMarker + `{}`,
		"live inspection phrase in prose":    "Cuan live-result inspection",
		"native release marker in prose":     NativeReleaseIntentMarker + `{}`,
		"native release phrase in prose":     "Cuan native-release intent",
	}
	for name, leak := range quoted {
		t.Run(name, func(t *testing.T) {
			revision := "Owner continuation basis:\n" + readOnlyIntentScope + leak + "\nContinue the implementation."
			launch := &TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, Revision: revision}
			if proof, err := VerificationIntentForLaunch(item, launch); proof != nil || err != nil {
				t.Fatalf("verification intent=%+v err=%v, want inert", proof, err)
			}
			if proof, err := LiveInspectionForLaunch(item, launch); proof != nil || err != nil {
				t.Fatalf("live inspection=%+v err=%v, want inert", proof, err)
			}
			if proof, err := NativeReleaseIntentForLaunch(item, launch); proof != nil || err != nil {
				t.Fatalf("native release=%+v err=%v, want inert", proof, err)
			}
			if ReadOnlyLaunchRevision(revision) {
				t.Fatal("quoted marker reclassified a writable launch as read-only")
			}
		})
	}
	for name, marker := range map[string]string{
		"verification":    VerificationIntentMarker,
		"live inspection": LiveInspectionMarker,
		"native release":  NativeReleaseIntentMarker,
	} {
		t.Run("anchored malformed "+name, func(t *testing.T) {
			launch := &TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, Revision: readOnlyIntentScope + marker + `{}`}
			var err error
			switch name {
			case "verification":
				_, err = VerificationIntentForLaunch(item, launch)
			case "live inspection":
				_, err = LiveInspectionForLaunch(item, launch)
			default:
				_, err = NativeReleaseIntentForLaunch(item, launch)
			}
			if err == nil {
				t.Fatal("anchored malformed intent must stay an error")
			}
		})
	}
	// Anchored duplicate markers stay errors in every parser.
	dup := &TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, Revision: VerificationIntentMarker + `{}` + "\n" + VerificationIntentMarker + `{}`}
	if _, err := VerificationIntentForLaunch(item, dup); err == nil {
		t.Fatal("anchored duplicate verification marker must stay an error")
	}
}

func TestDocumentationSourceCanStartIndependentVerification(t *testing.T) {
	const summary = "Markdown-only diff verified: 2 readable nonempty UTF-8 file(s), 0 deletion(s). No code/config changes detected against main. Task-specific content and delivery criteria still require evidence."
	const commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	attemptID := "attempt"
	for _, tc := range []struct {
		name, author, resultCommit, report string
		want                               bool
	}{
		{"authentic result", "runner", commit, summary, true},
		{"agent claim", "agent", commit, summary, false},
		{"other commit", "runner", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", summary, false},
		{"no commit binding", "runner", "", summary, false},
		{"failed check", "runner", commit, "Project verification: test.sh (exit 1)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(RunnerVerificationRecord{
				Summary: tc.report,
				Changes: NewRunnerChangeRecord(tc.resultCommit, "README.md | 10 +"),
			})
			if err != nil {
				t.Fatal(err)
			}
			d := &TaskDetailResponse{
				Task:          Task{ID: "task", CommitSHA: commit},
				LatestAttempt: &TaskAttempt{ID: attemptID, TaskID: "task", RunnerID: "runner", Status: AttemptStatusSucceeded},
				Activities: []*TaskActivity{{
					ID: "verification:" + attemptID, TaskID: "task", AttemptID: &attemptID,
					ActivityType: ActivityTypeRunnerVerification, Author: tc.author, Message: string(raw),
				}},
			}
			if got := VerificationSourceSettled(d); got != tc.want {
				t.Fatalf("verification admission = %v, want %v", got, tc.want)
			}
			if got := ProjectChecksSettled(d); got != tc.want {
				t.Fatalf("native check settlement = %v, want %v", got, tc.want)
			}
			if VerificationSourceChecksPassed(d) || ProjectChecksPassed(d) {
				t.Fatal("document integrity cannot prove project checks")
			}
		})
	}
}
