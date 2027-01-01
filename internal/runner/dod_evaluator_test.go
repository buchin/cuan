package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestDoDEvaluatorDoesNotInventCrossProjectAcceptanceCriteria(t *testing.T) {
	evaluator := NewDoDEvaluator()
	calls := 0
	evaluator.CustomCommandRunner = func(context.Context, string, string, ...string) ([]byte, error) {
		calls++
		return []byte(""), nil
	}
	req := DoDValidationRequest{WorkingDir: t.TempDir(), TaskTitle: "Implement standalone protocol worker package", Instructions: "Implement the approved standalone package feature in Dojo", Summary: "Standalone protocol and worker CLI implemented", CompleteNote: "Package test output and original acceptance evidence delivered", AttemptNumber: 1}
	result, err := evaluator.EvaluateDoD(context.Background(), req)
	if err != nil || !result.Passed || calls < 2 || len(result.Gaps) != 0 {
		t.Fatal("unrelated Cuan files became a project requirement", result, err)
	}
	if result.DocsAndLPPass || result.LeanStandardPass || strings.Contains(result.Details, "100% Kriteria") || strings.Contains(result.Details, "Landing Page tersinkronisasi") {
		t.Fatal("workspace checks claimed unperformed semantic verification", result)
	}
	req.Checklist = []task.DoDItem{{Text: "Update the project's required documentation", Completed: false}}
	result, err = evaluator.EvaluateDoD(context.Background(), req)
	if err != nil || result.Passed || result.Action != "review" || len(result.Gaps) == 0 {
		t.Fatal("original documentation requirement was waived", result, err)
	}
}

func TestDoDEvaluator_AllCriteriaPass_MarkDone(t *testing.T) {
	evaluator := NewDoDEvaluator()
	// Mock commands: clean working tree, test pass, build 0 error
	evaluator.CustomCommandRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 && args[0] == "status" {
			return []byte(""), nil // Clean
		}
		if name == "go" || strings.HasSuffix(name, "test.sh") || name == "npm" {
			return []byte("PASS"), nil
		}
		return []byte(""), nil
	}

	req := DoDValidationRequest{
		TaskID:        "task_100",
		AttemptID:     "att_100",
		AttemptNumber: 1,
		WorkingDir:    t.TempDir(),
		TaskTitle:     "Refactor cache layer",
		CompleteNote:  "Fixture: isolated command runner output is checked by evaluator.", Summary: "Refactored cache to be modular",
	}

	res, err := evaluator.EvaluateDoD(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected passed=true, got false with gaps: %v", res.Gaps)
	}
	if res.Action != "mark_done" {
		t.Fatalf("expected action mark_done, got %s", res.Action)
	}
	if !res.CleanWorkingTree || !res.TargetedTestsPass || !res.BuildZeroError {
		t.Fatalf("expected all checks true: %+v", res)
	}
	if !strings.Contains(res.Details, "LULUS (pemeriksaan workspace)") {
		t.Fatalf("expected LULUS in details, got: %s", res.Details)
	}
}

func TestDoDEvaluator_DirtyWorkingTree_AutoRequeue(t *testing.T) {
	evaluator := NewDoDEvaluator()
	evaluator.CustomCommandRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 && args[0] == "status" {
			return []byte(" M internal/runner/runner.go\n?? untracked.txt\n"), nil // Dirty!
		}
		return []byte("PASS"), nil
	}

	req := DoDValidationRequest{
		TaskID:        "task_200",
		AttemptID:     "att_200",
		AttemptNumber: 1, // First attempt
		WorkingDir:    t.TempDir(),
		TaskTitle:     "Update runner",
		CompleteNote:  "Fixture: isolated command runner output is checked by evaluator.", Summary: "Working on runner",
	}

	res, err := evaluator.EvaluateDoD(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatal("expected passed=false for dirty working tree")
	}
	if res.CleanWorkingTree {
		t.Fatal("expected CleanWorkingTree=false")
	}
	if res.Action != "auto_requeue" {
		t.Fatalf("expected action auto_requeue, got %s", res.Action)
	}
	if res.NextAttemptNumber != 2 {
		t.Fatalf("expected NextAttemptNumber=2, got %d", res.NextAttemptNumber)
	}
	if res.NextTimeout != 75*time.Minute {
		t.Fatalf("expected NextTimeout 75m for attempt 2, got %v", res.NextTimeout)
	}
	if !strings.Contains(res.RequeueInstructions, "Working tree tidak bersih") {
		t.Fatalf("expected dirty working tree in instructions, got: %s", res.RequeueInstructions)
	}
}

func TestDoDEvaluator_TestFailure_AutoRequeueWithAdaptiveTimeout(t *testing.T) {
	evaluator := NewDoDEvaluator()
	evaluator.CustomCommandRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 && args[0] == "status" {
			return []byte(""), nil // Clean
		}
		if name == "go" && len(args) > 0 && args[0] == "test" {
			return []byte("FAIL: TestBroken"), errors.New("exit code 1")
		}
		return []byte(""), nil
	}

	// Attempt 2 failing -> Should requeue to Attempt 3 with 25m max timeout
	req := DoDValidationRequest{
		TaskID:        "task_300",
		AttemptID:     "att_300",
		AttemptNumber: 2,
		WorkingDir:    t.TempDir(),
		TaskTitle:     "Fix database race",
		CompleteNote:  "Fixture: isolated command runner output is checked by evaluator.", Summary: "Attempted fix",
	}

	res, err := evaluator.EvaluateDoD(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatal("expected passed=false")
	}
	if res.TargetedTestsPass {
		t.Fatal("expected TargetedTestsPass=false")
	}
	if res.Action != "auto_requeue" {
		t.Fatalf("expected action auto_requeue, got %s", res.Action)
	}
	if res.NextAttemptNumber != 3 {
		t.Fatalf("expected NextAttemptNumber=3, got %d", res.NextAttemptNumber)
	}
	if res.NextTimeout != 90*time.Minute {
		t.Fatalf("expected NextTimeout 45m for attempt 3, got %v", res.NextTimeout)
	}
}

func TestDoDEvaluator_SkipsDuplicateTestsWhenProjectVerificationPassed(t *testing.T) {
	dir := t.TempDir()
	// Create an executable scripts/test.sh that would fail if invoked a second time.
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "test.sh"), []byte("#!/bin/sh\necho SHOULD_NOT_RUN\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/test\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	evaluator := NewDoDEvaluator()
	testsPass, msg, _, err := evaluator.checkTargetedTestsPass(context.Background(), dir, true)
	if err != nil || !testsPass || msg != "Project verification already passed" {
		t.Fatalf("expected duplicate tests to be skipped, got pass=%v msg=%q err=%v", testsPass, msg, err)
	}
}

func TestDoDEvaluator_MaxAttemptsReached_MoveToReview(t *testing.T) {
	evaluator := NewDoDEvaluator()
	evaluator.CustomCommandRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 && args[0] == "status" {
			return []byte(""), nil
		}
		if name == "go" && len(args) > 0 && args[0] == "test" {
			return []byte("FAIL: TestStillFailing"), errors.New("exit code 1")
		}
		return []byte(""), nil
	}

	// Attempt 3 failing -> Max cap reached! Should NOT requeue infinitely. Action must be "review".
	req := DoDValidationRequest{
		TaskID:        "task_400",
		AttemptID:     "att_400",
		AttemptNumber: MaxAttempts,
		WorkingDir:    t.TempDir(),
		TaskTitle:     "Fix stubborn bug",
		CompleteNote:  "Fixture: isolated command runner output is checked by evaluator.", Summary: "Failed 3rd attempt",
	}

	res, err := evaluator.EvaluateDoD(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatal("expected passed=false")
	}
	if res.Action != "review" {
		t.Fatalf("expected action 'review' when max attempts reached, got %s", res.Action)
	}
	if !strings.Contains(res.Details, "Batas Maksimal Attempt Tercapai") {
		t.Fatalf("expected max attempts message in details, got: %s", res.Details)
	}
}

func TestDoDEvaluator_AttachToEventBus(t *testing.T) {
	bus := NewEventBus()
	evaluator := NewDoDEvaluator()
	evaluator.CustomCommandRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		return []byte(""), nil // all pass
	}

	var wg sync.WaitGroup
	wg.Add(1)
	var capturedRes *DoDValidationResult

	evaluator.AttachToEventBus(bus, func(ctx context.Context, evt AttemptSucceededEvent, res *DoDValidationResult) {
		capturedRes = res
		wg.Done()
	})

	bus.Publish(context.Background(), AttemptSucceededEvent{
		TaskID:        "task_bus_test",
		AttemptID:     "att_bus_1",
		AttemptNumber: 1,
		WorkingDir:    t.TempDir(),
		Status:        "succeeded",
		CompleteNote:  "Fixture: isolated command runner output is checked by evaluator.", Summary: "Event triggered DoD evaluation",
	})

	wg.Wait()

	if capturedRes == nil {
		t.Fatal("expected captured DoD validation result from event bus listener")
	}
	if !capturedRes.Passed {
		t.Fatalf("expected captured DoD validation to pass, got gaps: %v", capturedRes.Gaps)
	}
	if capturedRes.Action != "mark_done" {
		t.Fatalf("expected action mark_done, got %s", capturedRes.Action)
	}
}

func TestDoDEvaluator_NonCodeDoesNotFabricateVerification(t *testing.T) {
	e := NewDoDEvaluator()
	e.CustomCommandRunner = func(context.Context, string, string, ...string) ([]byte, error) {
		t.Fatal("non-code branch must not pretend command checks ran")
		return nil, nil
	}
	result, err := e.EvaluateDoD(context.Background(), DoDValidationRequest{ExecutionLane: "read_only", TaskTitle: "Investigasi dokumen", Summary: "Laporan tersedia", CompleteNote: "Bukti penerimaan tercatat"})
	if err != nil {
		t.Fatal(err)
	}
	for _, invented := range []string{"RCA teknis lengkap", "zero unwanted", "draf balasan untuk pengguna siap"} {
		if strings.Contains(result.Details, invented) {
			t.Fatal("fabricated evidence", result.Details)
		}
	}
	if result.CleanWorkingTree || result.TargetedTestsPass || result.BuildZeroError {
		t.Fatal("unexecuted checks reported as passing")
	}
	if !strings.Contains(result.Details, "secara independen") {
		t.Fatal("verification limits missing")
	}
}

func TestDoDEvaluatorCheckedPlanCannotVerifyMissingRequestedOutcome(t *testing.T) {
	evaluator := NewDoDEvaluator()
	evaluator.CustomCommandRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" {
			return nil, nil
		}
		return []byte("PASS"), nil
	}
	result, err := evaluator.EvaluateDoD(context.Background(), DoDValidationRequest{TaskID: "task", AttemptID: "attempt", AttemptNumber: 1, WorkingDir: t.TempDir(), Instructions: "DoD:\n- [x] Verify unicorn allocation for the exact recipient", Summary: "Repository checks completed", CompleteNote: "Build and test output retained."})
	if err != nil {
		t.Fatal(err)
	}
	if result.Passed || !strings.Contains(strings.Join(result.Gaps, " "), "unicorn allocation") {
		t.Fatal("checked plan was accepted without matching outcome evidence", result)
	}
}

func TestDoDEvaluatorTieredVerificationSkipsRedundantFrontendSuite(t *testing.T) {
	evaluator := NewDoDEvaluator()
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module test\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0755); err != nil {
		t.Fatal(err)
	}
	testScript := filepath.Join(dir, "scripts", "test.sh")
	if err := os.WriteFile(testScript, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "web", "package.json"), []byte(`{"name":"test"}`), 0644); err != nil {
		t.Fatal(err)
	}

	pass, msg, dur, err := evaluator.checkTargetedTestsPass(context.Background(), dir, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !pass {
		t.Fatalf("expected tests to pass, got false with message: %s", msg)
	}
	if dur < 0 {
		t.Fatalf("expected non-negative duration, got: %v", dur)
	}
}

func TestDoDEvaluatorDefersCoordinatorOwnedPublication(t *testing.T) {
	passingRunner := func(_ context.Context, _ string, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 && args[0] == "status" {
			return []byte(""), nil
		}
		return []byte("PASS"), nil
	}
	req := DoDValidationRequest{
		TaskID: "task_pub", AttemptID: "att_pub", AttemptNumber: 1,
		WorkingDir: t.TempDir(), TaskTitle: "Deliver the approved feature",
		Summary: "Feature implemented", CompleteNote: "go test ./... passed",
		Checklist: []task.DoDItem{
			{ID: "impl", Text: "Implementasikan fitur dan pastikan pengujian lulus.", Completed: true, Evidence: "go test ./... lulus"},
			{ID: "pub", Text: "Perubahan di-commit dan di-push ke branch task.", Completed: false},
		},
	}

	evaluator := NewDoDEvaluator()
	evaluator.CustomCommandRunner = passingRunner
	result, err := evaluator.EvaluateDoD(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Passed || len(result.Gaps) == 0 {
		t.Fatalf("a publishing attempt must still be graded on its publication criterion: %+v", result)
	}

	// The same attempt, as a read-only verifier or managed-release developer,
	// cannot satisfy the publication criterion; the native publication gate owns
	// it. Grading it here is what created an unreachable gap.
	req.CoordinatorOwnsPublication = true
	result, err = evaluator.EvaluateDoD(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Passed || len(result.Gaps) != 0 {
		t.Fatalf("coordinator-owned publication was graded against the attempt: %+v", result)
	}
}
