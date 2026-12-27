package server

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestVisualReviewReadsExactDeliveredImageDimensionsAndRejectsTextOnlyPass(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	dir := t.TempDir()
	file, err := os.Create(filepath.Join(dir, "mobile-390px.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 768, 1376))); err != nil {
		t.Fatal(err)
	}
	file.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{"mobile-390px.png"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.publishTaskArtifacts(ctx, d, "owner", files); err != nil {
		t.Fatal(err)
	}
	images := s.inboxReviewImages(ctx, d)
	if len(images) != 1 || images[0].Width != 768 || images[0].Height != 1376 {
		t.Fatalf("accepted filename instead of real dimensions: %+v", images)
	}
	paths := s.inboxReviewImagePaths(ctx, q)
	if len(paths) != 1 || paths[0] != images[0].Path {
		t.Fatal("review omitted actual image")
	}
	data := s.inboxReviewData(ctx, d)
	if !strings.Contains(data, "delivered_images") || !strings.Contains(data, `"width":768`) {
		t.Fatal("review context omitted actual evidence")
	}
	for _, id := range []string{"old-one", "old-two"} {
		if err = s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: id, TaskID: d.ID, Status: task.AttemptStatusFailed, CreatedAt: d.LatestAttempt.CreatedAt.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	visualDecision := s.requireVisualReview(ctx, d, inboxReviewEvaluation{Decision: "pass"})
	if visualDecision.Decision != "revise" || !strings.Contains(visualDecision.Explanation, "belum diperiksa secara visual") {
		t.Fatal("visual gate accepted uninspected images", visualDecision)
	}
	output := s.applyInboxReviewEvaluation(ctx, q, `{"decision":"pass","finding":"Report says screenshots passed.","remaining_work":"none","explanation":"Accepted.","revision":""}`)
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status == task.TaskStatusDone || strings.TrimSpace(output) == "" {
		t.Fatal("text-only acceptance bypassed visual review", output)
	}
	saved, ok := reviewAssessment(after, q.RequestID)
	if !ok || saved.Decision == "pass" {
		t.Fatal("persisted unchecked image acceptance")
	}
	other := *d
	other.LatestAttempt = &task.TaskAttempt{ID: "different-attempt"}
	if len(s.inboxReviewImages(ctx, &other)) != 0 {
		t.Fatal("inherited images from another attempt")
	}
}

func publishReviewFixtureImage(t *testing.T, s *Server, d *task.TaskDetailResponse) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	file, err := os.Create(filepath.Join(dir, "mobile.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 390, 844))); err != nil {
		t.Fatal(err)
	}
	file.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{"mobile.png"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.publishTaskArtifacts(context.Background(), d, "owner", files); err != nil {
		t.Fatal(err)
	}
}

func TestVisualReviewPreservesPreCaptureDependencyFailure(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	d.LatestAttempt.Status = task.AttemptStatusFailed
	d.LatestAttempt.ErrorMessage = "locked frontend dependency preparation failed; saved source is preserved: npm ERR code EAI_AGAIN"
	for _, initial := range []string{"pass", "revise"} {
		decision := s.requireVisualReview(context.Background(), d, inboxReviewEvaluation{Decision: initial, Revision: "Inspect generated screenshots"})
		if decision.Decision != "revise" || decision.RemainingWork != "verification" || !strings.Contains(decision.Revision, "EAI_AGAIN") || !strings.Contains(decision.Revision, "before visual capture") {
			t.Fatal("setup failure became a missing-image task", decision)
		}
	}
}

func TestVisualReviewKeepsFeatureEvidenceAfterFullNativeCaptureSet(t *testing.T) {
	s, d, old := stalledReviewFixture(t, "completed")
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	var names []string
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("evidence-%02d.png", i)
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 390, 844)))
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, names[:8])
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = s.publishTaskArtifactsWithKey(ctx, d, "owner", files[:8], "task-visual-delivery:"+d.LatestAttempt.ID); err != nil {
		t.Fatal(err)
	}
	supplemental, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, names[8:])
	if err != nil {
		t.Fatal(err)
	}
	if err = s.publishTaskArtifacts(ctx, d, "owner", supplemental); err != nil {
		t.Fatal(err)
	}
	images := s.inboxReviewImages(ctx, d)
	if len(images) != 12 {
		t.Fatalf("feature evidence crowded out: got %d images", len(images))
	}
	if images[8].Name != names[8] {
		t.Fatal("supplemental feature evidence missing", images)
	}
	// Reconcile the affected historical input without replaying any execution.
	message, err := s.projectStudioRepo.GetMessageByID(ctx, old.MessageID)
	if err != nil || message == nil {
		t.Fatal("missing historical input", err)
	}
	message.Content = "Review [/tasks/" + d.ID + "]\nReview evidence digest: " + inboxReviewEvidenceDigest(d) + "\n" + strings.Join([]string{inboxReportProvenancePolicy, inboxReviewAssessmentPolicy, inboxSourceReviewPolicy, inboxVerificationReviewPolicy, "Visual evidence review policy: v1", inboxOperationalReviewPolicy, inboxPublicationReviewPolicy, inboxOwnershipPolicy, inboxReviewProviderPolicy}, "\n")
	if err := s.projectStudioRepo.UpdateMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	before, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	for i := 0; i < 3; i++ {
		s.queueInboxTaskReview(ctx, d)
	}
	requests, err := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		t.Fatal(err)
	}
	// The historical input predates the current contract, so the policy bundle
	// migrates it exactly once. That review carries the current visual policy;
	// the late feature artifact stays review input rather than being crowded out.
	expected := delegationMessageID("task-review:" + d.LatestAttempt.ID + ":policy:" + inboxReviewPolicyBundleID() + ":" + inboxReviewEvidenceDigest(d))
	found := 0
	for _, request := range requests {
		if request.RequestID == expected {
			found++
			if request.State != "queued" {
				t.Fatal("repair not queued", request.State)
			}
			message, err := s.projectStudioRepo.GetMessageByID(ctx, request.MessageID)
			if err != nil || message == nil || !strings.Contains(message.Content, inboxVisualReviewPolicy) {
				t.Fatal("visual repair missing the current visual policy", err)
			}
		}
	}
	if found != 1 {
		t.Fatalf("expected one deterministic visual repair, got %d", found)
	}
	after, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if len(after.Attempts) != len(before.Attempts) || after.Status == task.TaskStatusDone {
		t.Fatal("review repair replayed work or accepted it")
	}

}

// The completion funnel and the visual acceptance audit must agree about a task
// whose delivered screenshots have not been inspected. Closing the task first
// made the audit reopen it and the funnel close it again seconds later:
// production flipped tasks between done and review 25 times, and every cycle
// created another verification attempt that held the project's code lane.
func TestCompletionFunnelDefersToUninspectedVisualEvidence(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	publishReviewFixtureImage(t, s, d)
	ctx := context.Background()

	// Give the task a satisfiable non-publishing report so the funnel would
	// otherwise converge it without any visual evidence at all.
	row, err := s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.ExecutionCategory = task.ExecutionCategoryOps
	row.Title = "Audit hasil pencarian Inbox"
	row.Summary = "Perubahan selesai dan terverifikasi."
	row.CompleteNote = "Semua kriteria terpenuhi."
	row.DoDChecklist = []task.DoDItem{{ID: "dod_1", Text: "Fitur berfungsi", Completed: true}}
	if err = s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.inboxReviewImages(ctx, detail)) == 0 {
		t.Fatal("fixture delivered no review images")
	}
	if !s.visualAcceptancePending(ctx, detail) {
		t.Fatal("uninspected delivered evidence did not block completion")
	}
	attempts := len(detail.Attempts)

	// The funnel sees an approvable, reported task. The pending visual review is
	// the only thing holding it back.
	s.reconcileVerifiedPublicationTasks(ctx)
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status == task.TaskStatusDone {
		t.Fatal("completion funnel accepted work before its images were inspected")
	}
	if len(current.Attempts) != attempts {
		t.Fatal("deferring completion started another attempt")
	}

	// Once a review records the actual inspection, the gate releases without
	// replaying any work.
	if _, err = s.saveReviewAssessment(ctx, detail, q, inboxReviewEvaluation{Decision: "pass", Finding: "Gambar diperiksa.", Explanation: "Gambar diperiksa.", VisualInspection: "Memeriksa gambar aplikasi 390px yang dikirim.", RemainingWork: "none"}); err != nil {
		t.Fatal(err)
	}
	inspected, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.visualAcceptancePending(ctx, inspected) {
		t.Fatal("inspected evidence still blocked completion")
	}
	if len(inspected.Attempts) != attempts {
		t.Fatal("releasing the gate replayed work")
	}
}

// Acceptance completes the DoD checklist in the same update that closes a
// task. That bookkeeping must not change the evidence identity of the saved
// verdict: production flipped a routine audit task done -> review (visual
// audit) and stranded it there because the digest-bound assessment vanished
// the moment the funnel applied it. Genuine evidence edits (a changed
// criterion text) must still invalidate the verdict.
func TestReviewEvidenceDigestIgnoresDoDCompletion(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	publishReviewFixtureImage(t, s, d)
	ctx := context.Background()

	row, err := s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.ExecutionCategory = task.ExecutionCategoryOps
	row.Title = "Audit hasil pencarian Inbox"
	row.Summary = "Perubahan selesai dan terverifikasi."
	row.CompleteNote = "Semua kriteria terpenuhi."
	row.DoDChecklist = []task.DoDItem{
		{ID: "dod_1", Text: "Fitur berfungsi", Completed: false},
		{ID: "dod_2", Text: "Bukti visual rapi", Completed: true},
	}
	if err = s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	digestBefore := inboxReviewEvidenceDigest(detail)

	completed := *detail
	completed.DoDChecklist = []task.DoDItem{
		{ID: "dod_1", Text: "Fitur berfungsi", Completed: true},
		{ID: "dod_2", Text: "Bukti visual rapi", Completed: true},
	}
	if got := inboxReviewEvidenceDigest(&completed); got != digestBefore {
		t.Fatal("completing DoD items changed the evidence digest")
	}
	edited := *detail
	edited.DoDChecklist = []task.DoDItem{
		{ID: "dod_1", Text: "Fitur berfungsi dengan cara lain", Completed: false},
		{ID: "dod_2", Text: "Bukti visual rapi", Completed: true},
	}
	if got := inboxReviewEvidenceDigest(&edited); got == digestBefore {
		t.Fatal("editing a DoD criterion did not change the evidence digest")
	}

	if _, err = s.saveReviewAssessment(ctx, detail, q, inboxReviewEvaluation{Decision: "pass", Finding: "Gambar diperiksa.", Explanation: "Gambar diperiksa.", VisualInspection: "Memeriksa gambar aplikasi 390px yang dikirim.", RemainingWork: "none"}); err != nil {
		t.Fatal(err)
	}

	// Simulate the completion funnel: complete every DoD item and record the
	// applied marker in the note, exactly as production stored it.
	row, err = s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.DoDChecklist = []task.DoDItem{
		{ID: "dod_1", Text: "Fitur berfungsi", Completed: true},
		{ID: "dod_2", Text: "Bukti visual rapi", Completed: true},
	}
	row.CompleteNote = sanitizePostPublicationCompleteNote(row.CompleteNote + "\n\n🚀 Perubahan telah berhasil diterapkan (Commit abcdef0123456789). Verifikasi deployment production belum dikonfirmasi.")
	if err = s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	accepted, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := reviewAssessment(accepted, ""); !found {
		t.Fatal("saved visual verdict vanished after acceptance bookkeeping")
	}
	if s.visualAcceptancePending(ctx, accepted) {
		t.Fatal("accepted task still reports uninspected visual evidence")
	}

	// A real evidence edit still supersedes the verdict.
	row, err = s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.DoDChecklist[0].Text = "Fitur berfungsi dengan cara lain"
	if err = s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	editedDetail, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := reviewAssessment(editedDetail, ""); found {
		t.Fatal("verdict survived a genuine evidence edit")
	}
}

func TestVisualReviewRefreshOnlyForAffectedInputs(t *testing.T) {
	for _, tt := range []struct {
		previous string
		count    int
		want     bool
	}{
		{"Visual evidence review policy: v1", 8, false},
		{"Visual evidence review policy: v1", 12, true},
		{inboxVisualReviewPolicy, 12, false},
		{"legacy text-only review", 1, true},
		{"legacy text-only review", 0, false},
	} {
		if got := visualReviewNeedsRefresh(tt.previous, tt.count); got != tt.want {
			t.Fatalf("previous=%q images=%d got=%v", tt.previous, tt.count, got)
		}
	}
}

func TestInboxReviewImages_PreservesSameCommitCapturesOnly(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	store := s.taskSvc.Store()

	commitSame := strings.Repeat("a", 40)
	commitOld := strings.Repeat("b", 40)
	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.CommitSHA = commitSame
	if err := store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	writePNG := func(name string, fill color.RGBA) []preparedTaskArtifact {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 390, 844))
		img.SetRGBA(0, 0, fill)
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		arts, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{name})
		if err != nil {
			t.Fatal(err)
		}
		return arts
	}

	// Older attempt with a DIFFERENT commit must NOT carry forward.
	oldAtt := &task.TaskAttempt{ID: "att-old-commit", TaskID: d.ID, Status: task.AttemptStatusSucceeded, CreatedAt: d.LatestAttempt.CreatedAt.Add(-2 * time.Hour)}
	if err := store.CreateAttempt(ctx, oldAtt); err != nil {
		t.Fatal(err)
	}
	oldDetail := *d
	oldDetail.LatestAttempt = oldAtt
	if err := s.publishTaskArtifactsWithKey(ctx, &oldDetail, "owner", writePNG("stale-old.png", color.RGBA{R: 255, A: 255}), "task-delivery:"+oldAtt.ID); err != nil {
		t.Fatal(err)
	}
	oldRec, _ := json.Marshal(task.RunnerVerificationRecord{Changes: &task.RunnerChangeRecord{ResultCommit: commitOld, Summary: "old"}})
	if err := store.CreateActivity(ctx, &task.TaskActivity{ID: "rv-old", TaskID: d.ID, AttemptID: &oldAtt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: "runner", Message: string(oldRec), CreatedAt: oldAtt.CreatedAt}); err != nil {
		t.Fatal(err)
	}

	// Prior attempt with the EXACT SAME commit MUST carry forward missing PNGs
	// (including when publishTaskArtifactsWithKey deduplicates identical bytes).
	sameAtt := &task.TaskAttempt{ID: "att-same-commit", TaskID: d.ID, Status: task.AttemptStatusSucceeded, CreatedAt: d.LatestAttempt.CreatedAt.Add(-time.Hour)}
	if err := store.CreateAttempt(ctx, sameAtt); err != nil {
		t.Fatal(err)
	}
	sameDetail := *d
	sameDetail.LatestAttempt = sameAtt
	sameFiles := append(writePNG("terminal-header.png", color.RGBA{G: 255, A: 255}), writePNG("inbox-status.png", color.RGBA{B: 255, A: 255})...)
	if err := s.publishTaskArtifactsWithKey(ctx, &sameDetail, "owner", sameFiles, "task-delivery:"+sameAtt.ID); err != nil {
		t.Fatal(err)
	}
	sameRec, _ := json.Marshal(task.RunnerVerificationRecord{Changes: &task.RunnerChangeRecord{ResultCommit: commitSame, Summary: "same"}})
	if err := store.CreateActivity(ctx, &task.TaskActivity{ID: "rv-same", TaskID: d.ID, AttemptID: &sameAtt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: "runner", Message: string(sameRec), CreatedAt: sameAtt.CreatedAt}); err != nil {
		t.Fatal(err)
	}

	// Current attempt re-submits identical inbox-status.png bytes (folded by room dedup).
	if err := s.publishTaskArtifactsWithKey(ctx, d, "owner", writePNG("inbox-status.png", color.RGBA{B: 255, A: 255}), "task-delivery:"+d.LatestAttempt.ID); err != nil {
		t.Fatal(err)
	}

	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := s.inboxReviewImages(ctx, fresh)
	names := make([]string, 0, len(got))
	for _, img := range got {
		names = append(names, img.Name)
	}
	if len(got) != 2 {
		owner, ownerErr := s.taskArtifactOwner(ctx, fresh)
		t.Fatalf("expected 2 deduplicated images (current inbox-status.png + same-commit terminal-header.png), got %v (latest=%s orig=%s same=%s old=%s owner=%q ownerErr=%v acts=%d)", names, fresh.LatestAttempt.ID, d.LatestAttempt.ID, sameAtt.ID, oldAtt.ID, owner, ownerErr, len(fresh.Activities))
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "inbox-status.png") || !strings.Contains(joined, "terminal-header.png") || strings.Contains(joined, "stale-old.png") {
		t.Fatalf("unexpected carried-forward image set: %v", names)
	}
}
