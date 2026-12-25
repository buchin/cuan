package taskoutput

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestTaskOutputRecorderCleansTerminalFrames(t *testing.T) {
	secret := "sk_live_should_be_masked"
	rec := &Recorder{Secrets: []string{secret}}
	frames := []string{
		"\x1b[?2004h\x1b]11;?\x07\x1b[?u\x1b[c\x1b]0;⌘ Command Code · abc…\x07",
		" █   █ ▀ █ █ █   models:",
		"                 taste-1",
		"✔ Ran (git status -sb) 239 lines",
		"leaked " + secret + " here",
	}
	var got []string
	for _, f := range frames {
		line := f
		if cleaned := strings.TrimSpace(task.CleanTerminalStatusLine(strings.ReplaceAll(line, secret, "[REDACTED]"))); cleaned != "" {
			line = cleaned
		} else if strings.ContainsAny(line, "\x1b\x07") {
			continue
		}
		got = append(got, line)
	}
	for _, line := range got {
		if strings.ContainsAny(line, "\x1b\x07") {
			t.Fatalf("persisted escape bytes: %q", line)
		}
		if strings.Contains(line, secret) {
			t.Fatalf("secret leaked into the log: %q", line)
		}
	}
	if len(got) == 0 || !strings.Contains(strings.Join(got, "\n"), "Ran (git status -sb)") {
		t.Fatalf("real content was lost: %v", got)
	}
	_ = rec
}

func TestTaskOutputRetainsLateRedactedDiagnostics(t *testing.T) {
	svc := task.NewService(task.NewMemoryStore(), nil)
	recorder := NewRecorder(svc, "run")
	recorder.Secrets = append(recorder.Secrets, "fixture-private-value")
	for i := 0; i < 1200; i++ {
		recorder.Append([]byte("ordinary progress\n"))
	}
	recorder.Append([]byte("Individual quota reached; fixture-private-"))
	recorder.Append([]byte("value\n"))
	recorder.Flush()
	logs, err := svc.GetAttemptLogs(context.Background(), "run", 0, 1000)
	if err != nil || len(logs) != 1000 {
		t.Fatal("retained logs", len(logs), err)
	}
	last := logs[len(logs)-1].Line
	if !strings.Contains(last, "Individual quota reached") || strings.Contains(last, "fixture-private") {
		t.Fatal("late diagnosis or redaction failed", last)
	}
}

func TestTaskOutputRecorderLifecycleEventsAndUnretainableOutput(t *testing.T) {
	svc := task.NewService(task.NewMemoryStore(), nil)
	ctx := context.Background()

	recorder := NewRecorder(svc, "life")
	recorder.Secrets = append(recorder.Secrets, "fixture-token")
	recorder.Eventf("spawned harness=%s pid=%d token=%s", "codex", 42, "fixture-token")
	recorder.Eventf("exit code=%d status=%s", 130, "failed")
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

	dead := NewRecorder(svc, "dead")
	dead.Append([]byte("\x1b[?2004h\x1b]0;⌘ Codex\x07"))
	dead.Flush()
	logs, err = svc.GetAttemptLogs(ctx, "dead", 0, 100)
	if err != nil || len(logs) != 1 || !strings.Contains(logs[0].Line, "not retainable as text") {
		t.Fatalf("unretainable output left no trace: %v (%v)", logs, err)
	}
}

func TestTaskOutputRecognizesSplitNativeQuotaWarningOnce(t *testing.T) {
	svc := task.NewService(task.NewMemoryStore(), nil)
	r := NewRecorder(svc, "quota")
	seen := make(chan struct{}, 2)
	r.OnQuota = func() { seen <- struct{}{} }
	r.Append([]byte("Discussion of quota is not a provider warning.\n"))
	select {
	case <-seen:
		t.Fatal("ordinary text stopped work")
	default:
	}
	r.Append([]byte("\x1b[33m⚠ Individual quota rea"))
	r.Append([]byte("ched. Please upgrade your subscription to increase your\r\nlimits. Resets in 63h.\x1b[0m\n"))
	select {
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("native quota not detected")
	}
	r.Append([]byte("⚠ Individual quota reached. Please upgrade your subscription\n"))
	if !strings.Contains(r.FailureNote(), "usage limit") {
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
	r := NewRecorder(svc, "region")
	seen := make(chan struct{}, 1)
	r.OnRegion = func() { seen <- struct{}{} }
	r.Append([]byte("⚠ FAILED_PRECONDITION (code 400): User location is not supported for the API\r\n"))
	r.Append([]byte("use.\n"))
	select {
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("native location warning not detected")
	}
	if !strings.Contains(r.FailureNote(), "location restriction") {
		t.Fatal("wrong recovery reason")
	}
	if r.quotaDetected {
		t.Fatal("regional rejection labelled as quota")
	}
}
