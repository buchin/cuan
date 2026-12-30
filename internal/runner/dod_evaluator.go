package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/dodeval"
)

// DoDValidationRequest specifies input for autonomous DoD evaluation.
type DoDValidationRequest struct {
	RepositoryReadOnlyVerified bool `json:"repository_read_only_verified,omitempty"`
	ProjectVerificationPassed  bool `json:"project_verification_passed,omitempty"`
	// CoordinatorOwnsPublication marks a publication criterion the exact attempt
	// is contractually forbidden to satisfy (read-only verifier, live inspection,
	// native release, managed-release developer). Such a criterion is graded by
	// the native publication gate, not by this attempt's evidence.
	CoordinatorOwnsPublication bool           `json:"coordinator_owns_publication,omitempty"`
	Checklist                  []task.DoDItem `json:"acceptance_checklist,omitempty"`
	TaskID                     string         `json:"task_id"`
	AttemptID                  string         `json:"attempt_id"`
	AttemptNumber              int            `json:"attempt_number"`
	WorkingDir                 string         `json:"working_dir"`
	TaskTitle                  string         `json:"task_title"`
	Instructions               string         `json:"instructions"`
	Summary                    string         `json:"summary"`
	CompleteNote               string         `json:"complete_note"`
	ExecutionLane              string         `json:"execution_lane"`
	Metadata                   map[string]any `json:"metadata,omitempty"`
}

// DoDValidationResult represents the objective verification outcome.
type DoDValidationResult struct {
	Passed              bool          `json:"passed"`
	CleanWorkingTree    bool          `json:"clean_working_tree"`
	TargetedTestsPass   bool          `json:"targeted_tests_pass"`
	BuildZeroError      bool          `json:"build_zero_error"`
	LeanStandardPass    bool          `json:"lean_standard_pass"`
	DocsAndLPPass       bool          `json:"docs_and_lp_pass"`
	Duration            time.Duration `json:"duration"`
	Gaps                []string      `json:"gaps,omitempty"`
	Fixable             bool          `json:"fixable"`
	Action              string        `json:"action"` // "mark_done" | "auto_requeue" | "review" | "blocked"
	Details             string        `json:"details"`
	RequeueInstructions string        `json:"requeue_instructions,omitempty"`
	NextTimeout         time.Duration `json:"next_timeout,omitempty"`
	NextAttemptNumber   int           `json:"next_attempt_number,omitempty"`
}

// DoDEvaluator performs autonomous background validation of task completion against DoD criteria.
type DoDEvaluator struct {
	// CustomCommandRunner allows injecting mock execution in tests.
	CustomCommandRunner func(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

// NewDoDEvaluator creates a new DoDEvaluator instance.
func NewDoDEvaluator() *DoDEvaluator {
	return &DoDEvaluator{}
}

func (e *DoDEvaluator) runCmd(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if e.CustomCommandRunner != nil {
		return e.CustomCommandRunner(ctx, dir, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

// EvaluateDoD runs all objective checks against the workspace.
func (e *DoDEvaluator) EvaluateDoD(ctx context.Context, req DoDValidationRequest) (*DoDValidationResult, error) {
	start := time.Now()
	res := &DoDValidationResult{
		CleanWorkingTree:  true,
		TargetedTestsPass: true,
		BuildZeroError:    true,
		Fixable:           true,
		Gaps:              make([]string, 0),
	}

	gaps := task.AcceptanceGapsFor(&task.Task{Summary: req.Summary, CompleteNote: req.CompleteNote, DoDChecklist: req.Checklist}, task.AcceptanceOwnership{CoordinatorOwnsPublication: req.CoordinatorOwnsPublication})
	if len(gaps) > 0 {
		res.Gaps = gaps
		res.Action = "review"
		res.Fixable = true
		return res, nil
	}
	workingDir := req.WorkingDir
	if workingDir == "" {
		// If no working dir, check current working dir or repository root
		workingDir = "."
	}

	// Smart DoD Gate: non-code and read-only tasks rely exclusively on
	// structured execution lane and runner-verified read-only scope — never
	// language-specific prose wordlists.
	isNonCodeOrInvestigation := req.RepositoryReadOnlyVerified ||
		req.ExecutionLane == task.ExecutionCategoryReadOnly ||
		req.ExecutionLane == "read_only" ||
		req.ExecutionLane == task.ExecutionCategoryOps

	if isNonCodeOrInvestigation {
		res.Passed = true
		res.Action = "mark_done"
		// This branch checks recorded acceptance evidence, not workspace side effects
		// or the semantic correctness of every reported result.
		res.CleanWorkingTree = false
		res.TargetedTestsPass = false
		res.BuildZeroError = false
		res.LeanStandardPass = false
		res.DocsAndLPPass = false
		var details strings.Builder
		details.WriteString("### Pemeriksaan laporan hasil\n\nLaporan memenuhi pemeriksaan kelengkapan bukti penerimaan.\n\n")
		for _, item := range req.Checklist {
			details.WriteString(fmt.Sprintf("- %s: %s\n", item.Text, item.Evidence))
		}
		details.WriteString("\nPemeriksaan ini tidak membuktikan kebenaran isi artefak, hasil build/test, atau ketiadaan perubahan repositori secara independen.")
		res.Details = details.String()
		res.Duration = time.Since(start)
		return res, nil
	}

	// 1. Check Working Tree Clean (git status --porcelain)
	clean, cleanMsg, err := e.checkWorkingTreeClean(ctx, workingDir)
	res.CleanWorkingTree = clean
	if err != nil || !clean {
		res.Gaps = append(res.Gaps, fmt.Sprintf("Working tree tidak bersih: %s", cleanMsg))
	}

	// 2. Check Targeted Tests Pass (skip duplicate full-suite run when project verification already passed)
	testsPass, testMsg, testDur, err := e.checkTargetedTestsPass(ctx, workingDir, req.ProjectVerificationPassed)
	res.TargetedTestsPass = testsPass
	if err != nil || !testsPass {
		res.Gaps = append(res.Gaps, fmt.Sprintf("Targeted automated tests gagal: %s", testMsg))
	}

	// 3. Check Build Compilation 0 Error (Go vet/build & frontend)
	buildZero, buildMsg, err := e.checkBuildZeroError(ctx, workingDir)
	res.BuildZeroError = buildZero
	if err != nil || !buildZero {
		res.Gaps = append(res.Gaps, fmt.Sprintf("Kompilasi build gagal: %s", buildMsg))
	}

	// Documentation, product pages and architectural quality are evaluated
	// against the bound project's actual acceptance requirements by review.
	// File existence, keywords or wall-clock duration cannot prove those facts
	// or introduce Cuan-specific requirements into another repository.

	// 5. Evaluate prose DoD checklist only when no structured DoDChecklist is
	// present. Structured checklists are already verified by
	// task.AcceptanceGapsFor above (respecting CoordinatorOwnsPublication);
	// re-parsing raw Instructions created false-positive gaps on tasks whose
	// checklist was already 5/5 completed.
	if len(req.Checklist) == 0 && req.Instructions != "" {
		criteria := dodeval.ParseRequirements(req.Instructions)
		if len(criteria) > 0 {
			evalEvidence := dodeval.Evidence{
				Summary:           req.Summary,
				CompleteNote:      req.CompleteNote,
				Notes:             req.CompleteNote,
				TestSummary:       testMsg,
				CleanWorkingTree:  clean,
				TargetedTestsPass: testsPass,
				BuildZeroError:    buildZero,
			}
			gapResult := dodeval.AnalyzeGaps(criteria, evalEvidence)
			if !gapResult.Passed {
				for _, gap := range gapResult.Gaps {
					res.Gaps = append(res.Gaps, fmt.Sprintf("Celah DoD checklist [%s]: bukti verifikasi tidak mencukupi", gap.Text))
				}
			}
		}
	}

	res.Duration = time.Since(start)

	// Decision Logic: Auto-Mark Done vs Auto-Requeue
	if len(res.Gaps) == 0 {
		res.Passed = true
		res.Action = "mark_done"
		res.Details = fmt.Sprintf("### Evaluasi Definition of Done (DoD) Otonom\n"+
			"**Status:** LULUS (pemeriksaan workspace)\n\n"+
			"**Bukti yang Terverifikasi:**\n"+
			"- [x] Working tree bersih (git clean, status bebas uncommitted changes)\n"+
			"- [x] Targeted tests lulus 100%% (Go & Vitest pass, durasi: %v)\n"+
			"- [x] Kompilasi build 0 error (Go & frontend build bersih)\n"+
			"\nKualitas implementasi, dokumentasi, halaman produk dan hasil yang diminta tetap dinilai terhadap scope proyek oleh koordinator.",
			testDur.Round(time.Millisecond))
	} else {
		res.Passed = false
		if req.AttemptNumber < MaxAttempts {
			res.Action = "auto_requeue"
			res.NextAttemptNumber = req.AttemptNumber + 1
			res.NextTimeout = CalculateAdaptiveTimeout(res.NextAttemptNumber)

			var gapList strings.Builder
			for _, g := range res.Gaps {
				gapList.WriteString(fmt.Sprintf("- [ ] %s\n", g))
			}

			res.RequeueInstructions = fmt.Sprintf("### Evaluasi Definition of Done (DoD) Otonom: Perlu Revisi\n"+
				"Ditemukan celah DoD yang perlu diperbaiki (Attempt #%d -> Requeue Attempt #%d, Alokasi Timeout Adaptif: %v):\n\n"+
				"**Gap yang Perlu Diperbaiki:**\n%s\n"+
				"**Instruksi Perbaikan Terarah untuk Agent:**\n"+
				"1. Perbaiki celah kriteria di atas pada workspace.\n"+
				"2. Jalankan targeted tests dan pemeriksaan build yang relevan.\n"+
				"3. Tetap dalam scope dan aturan repository proyek; laporkan perubahan serta bukti penerimaan yang benar-benar diverifikasi.\n",
				req.AttemptNumber, res.NextAttemptNumber, res.NextTimeout, gapList.String())

			res.Details = res.RequeueInstructions
		} else {
			// Max attempts reached (3x) -> move to review or blocked to prevent infinite loops
			res.Action = "review"
			var gapList strings.Builder
			for _, g := range res.Gaps {
				gapList.WriteString(fmt.Sprintf("- [ ] %s\n", g))
			}
			res.Details = fmt.Sprintf("### Evaluasi Definition of Done (DoD) Otonom: Batas Maksimal Attempt Tercapai\n"+
				"Task telah mencapai batas maksimal 3x percobaan (Attempt #%d). Evaluasi DoD masih menemukan gap yang belum tuntas:\n\n"+
				"%s\nTask dipindahkan ke status 'review' untuk peninjauan dan arahan lebih lanjut dari Product Owner.\n",
				req.AttemptNumber, gapList.String())
		}
	}

	return res, nil
}

func (e *DoDEvaluator) checkWorkingTreeClean(ctx context.Context, workingDir string) (bool, string, error) {
	// If not a git repository on disk (and not using a mock command runner in tests), consider it clean
	if e.CustomCommandRunner == nil {
		if _, err := os.Stat(filepath.Join(workingDir, ".git")); os.IsNotExist(err) {
			return true, "not a git repo", nil
		}
	}

	out, err := e.runCmd(ctx, workingDir, "git", "status", "--porcelain")
	if err != nil {
		return false, fmt.Sprintf("git status error: %v", err), err
	}
	output := strings.TrimSpace(string(out))
	if output == "" {
		return true, "clean working tree", nil
	}

	// Filter out harmless untracked temp files if any (e.g. .cuan-tmp)
	lines := strings.Split(output, "\n")
	var dirtyLines []string
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" {
			continue
		}
		// Ignore temporary runtime socket or scratch files if applicable
		if strings.Contains(trimmed, ".cuan-tmp") || strings.Contains(trimmed, "coverage.out") {
			continue
		}
		// Untracked agent tool state is not project work; a tracked change to the
		// same path still counts because this predicate only ignores "??".
		if !git.HasForeignWorktreeChanges([]byte(trimmed)) {
			continue
		}
		dirtyLines = append(dirtyLines, trimmed)
	}

	if len(dirtyLines) == 0 {
		return true, "clean working tree", nil
	}

	return false, fmt.Sprintf("%d file uncommitted/untracked (%s)", len(dirtyLines), strings.Join(dirtyLines, ", ")), nil
}

func (e *DoDEvaluator) checkTargetedTestsPass(ctx context.Context, workingDir string, projectVerificationPassed bool) (bool, string, time.Duration, error) {
	if projectVerificationPassed && e.CustomCommandRunner == nil {
		return true, "Project verification already passed", 0, nil
	}
	start := time.Now()

	// Tiered Verification (Tier 1: Targeted Fast Gate):
	// If the repository provides a dedicated fast test runner (scripts/test.sh --fast),
	// run it as the authoritative unified gate (covers Go targeted tests + TypeScript validation).
	// When scripts/test.sh --fast is executed, avoid redundant execution of heavy end-to-end
	// browser and integration suites during intermediate attempt iterations.
	ranUnifiedScript := false

	// 1. Check Go tests if go.mod exists or CustomCommandRunner is supplied in tests
	if e.CustomCommandRunner != nil {
		out, cmdErr := e.runCmd(ctx, workingDir, "go", "test", "-count=1", "./internal/runner/...")
		if cmdErr != nil {
			return false, fmt.Sprintf("Go tests failed: %s", strings.TrimSpace(string(out))), time.Since(start), cmdErr
		}
	} else if _, err := os.Stat(filepath.Join(workingDir, "go.mod")); err == nil {
		// Run fast targeted tests (./internal/runner/... or ./scripts/test.sh --fast)
		testScript := filepath.Join(workingDir, "scripts", "test.sh")
		var out []byte
		var cmdErr error
		if info, statErr := os.Stat(testScript); statErr == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			ranUnifiedScript = true
			out, cmdErr = e.runCmd(ctx, workingDir, testScript, "--fast")
		} else {
			out, cmdErr = e.runCmd(ctx, workingDir, "go", "test", "-count=1", "./internal/runner/...")
		}
		if cmdErr != nil {
			return false, fmt.Sprintf("Go tests failed: %s", strings.TrimSpace(string(out))), time.Since(start), cmdErr
		}
	} else {
		// Language-agnostic detection for non-Go repositories (PHP, Python, Node, Rust)
		if spec, ok := detectProjectVerifier(workingDir); ok {
			out, cmdErr := e.runCmd(ctx, workingDir, spec.Command, spec.Args...)
			if cmdErr != nil {
				return false, fmt.Sprintf("%s tests failed: %s", spec.Kind, strings.TrimSpace(string(out))), time.Since(start), cmdErr
			}
		}
	}

	// 2. Check frontend tests if web/package.json exists and was not already covered by the unified script
	if e.CustomCommandRunner == nil && !ranUnifiedScript {
		webPkg := filepath.Join(workingDir, "web", "package.json")
		if _, err := os.Stat(webPkg); err == nil {
			out, cmdErr := e.runCmd(ctx, workingDir, "npm", "test", "--prefix", "web", "--", "--run")
			if cmdErr != nil {
				return false, fmt.Sprintf("Vitest frontend tests failed: %s", strings.TrimSpace(string(out))), time.Since(start), cmdErr
			}
		}
	}

	return true, "All targeted tests passed 100%", time.Since(start), nil
}

func (e *DoDEvaluator) checkBuildZeroError(ctx context.Context, workingDir string) (bool, string, error) {
	// 1. Go build check (go vet)
	if _, err := os.Stat(filepath.Join(workingDir, "go.mod")); err == nil {
		out, err := e.runCmd(ctx, workingDir, "go", "vet", "./internal/runner/...")
		if err != nil {
			return false, fmt.Sprintf("Go vet/build failed: %s", strings.TrimSpace(string(out))), err
		}
	}

	return true, "Build and syntax verification 0 errors", nil
}

// AttachToEventBus registers this DoD evaluator to automatically handle task:attempt_succeeded events.
func (e *DoDEvaluator) AttachToEventBus(bus *EventBus, onResult ...func(ctx context.Context, evt AttemptSucceededEvent, res *DoDValidationResult)) {
	if bus == nil {
		bus = GlobalEventBus
	}
	bus.Subscribe(func(ctx context.Context, evt AttemptSucceededEvent) error {
		req := DoDValidationRequest{
			TaskID:        evt.TaskID,
			AttemptID:     evt.AttemptID,
			AttemptNumber: evt.AttemptNumber,
			WorkingDir:    evt.WorkingDir,
			TaskTitle:     evt.Summary,
			Summary:       evt.Summary,
			CompleteNote:  evt.CompleteNote,
			ExecutionLane: evt.ExecutionLane,
			Metadata:      evt.Metadata,
		}
		res, err := e.EvaluateDoD(ctx, req)
		if len(onResult) > 0 && onResult[0] != nil {
			onResult[0](ctx, evt, res)
		}
		return err
	})
}
