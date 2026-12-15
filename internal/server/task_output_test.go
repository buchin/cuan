package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestTaskOutputRetainsLateRedactedDiagnostics(t *testing.T) {
	svc := task.NewService(task.NewMemoryStore(), nil)
	recorder := newTaskOutputRecorder(svc, "run")
	recorder.secrets = append(recorder.secrets, "fixture-private-value")
	for i := 0; i < 1200; i++ {
		recorder.append([]byte("ordinary progress\n"))
	}
	recorder.append([]byte("Individual quota reached; fixture-private-"))
	recorder.append([]byte("value\n"))
	recorder.flush()
	logs, err := svc.GetAttemptLogs(context.Background(), "run", 0, 1000)
	if err != nil || len(logs) != 1000 {
		t.Fatal("retained logs", len(logs), err)
	}
	last := logs[len(logs)-1].Line
	if !strings.Contains(last, "Individual quota reached") || strings.Contains(last, "fixture-private") {
		t.Fatal("late diagnosis or redaction failed", last)
	}
}

// Production 2026-12-14: attempts att_08ab6ace / att_8b477c5b were killed by
// signal ~0.4s after spawn and left completely empty logs, so the failure was
// indistinguishable from "nothing ran". Lifecycle events must always land,
// and output that exists but is not retainable as text must say so.
func TestTaskOutputRecorderLifecycleEventsAndUnretainableOutput(t *testing.T) {
	svc := task.NewService(task.NewMemoryStore(), nil)
	ctx := context.Background()

	recorder := newTaskOutputRecorder(svc, "life")
	recorder.secrets = append(recorder.secrets, "fixture-token")
	recorder.eventf("spawned harness=%s pid=%d token=%s", "codex", 42, "fixture-token")
	recorder.eventf("exit code=%d status=%s", 130, "failed")
	logs, err := svc.GetAttemptLogs(ctx, "life", 0, 100)
	if err != nil || len(logs) != 2 {
		t.Fatalf("lifecycle events retained = %v (%v)", len(logs), err)
	}
	if !strings.Contains(logs[0].Line, "spawned harness=codex pid=42") || strings.Contains(logs[0].Line, "fixture-token") {
		t.Fatalf("spawn event wrong or unredacted: %q", logs[0].Line)
	}
	if !strings.Contains(logs[1].Line, "exit code=130") {
		t.Fatalf("exit event missing: %q", logs[1].Line)
	}

	dead := newTaskOutputRecorder(svc, "dead")
	dead.append([]byte("\x1b[?2004h\x1b]0;⌘ Codex\x07"))
	dead.flush()
	logs, err = svc.GetAttemptLogs(ctx, "dead", 0, 100)
	if err != nil || len(logs) != 1 || !strings.Contains(logs[0].Line, "not retainable as text") {
		t.Fatalf("unretainable output left no trace: %v (%v)", logs, err)
	}
}

func TestTaskOutputRecognizesSplitNativeQuotaWarningOnce(t *testing.T) {
	svc := task.NewService(task.NewMemoryStore(), nil)
	r := newTaskOutputRecorder(svc, "quota")
	seen := make(chan struct{}, 2)
	r.onQuota = func() { seen <- struct{}{} }
	r.append([]byte("Discussion of quota is not a provider warning.\n"))
	select {
	case <-seen:
		t.Fatal("ordinary text stopped work")
	default:
	}
	r.append([]byte("\x1b[33m⚠ Individual quota rea"))
	r.append([]byte("ched. Please upgrade your subscription to increase your\r\nlimits. Resets in 63h.\x1b[0m\n"))
	select {
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("native quota not detected")
	}
	r.append([]byte("⚠ Individual quota reached. Please upgrade your subscription\n"))
	if !strings.Contains(r.failureNote(), "usage limit") {
		t.Fatal("quota outcome missing")
	}
	select {
	case <-seen:
		t.Fatal("duplicate stop callback")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestTaskOutputRecognizesNativeLocationRestriction(t *testing.T) {
	svc := task.NewService(task.NewMemoryStore(), nil)
	r := newTaskOutputRecorder(svc, "region")
	seen := make(chan struct{}, 1)
	r.onRegion = func() { seen <- struct{}{} }
	r.append([]byte("⚠ FAILED_PRECONDITION (code 400): User location is not supported for the API\r\n"))
	r.append([]byte("use.\n"))
	select {
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("native location warning not detected")
	}
	if !strings.Contains(r.failureNote(), "location restriction") {
		t.Fatal("wrong recovery reason")
	}
	if r.quotaDetected {
		t.Fatal("regional rejection labelled as quota")
	}
}
