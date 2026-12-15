package runner

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	cuangit "github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

func TestVerificationSourceTransferFromServerOnlyCommit(t *testing.T) {
	ctx := context.Background()
	source := privateCompletionFixture(t)
	head, err := exec.Command("git", "-C", source, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.TrimSpace(string(head))
	client := cuangit.NewClient()
	snapshot, err := client.PrepareVerificationSnapshot(ctx, source, filepath.Join(t.TempDir(), "server-snapshot"), commit, commit)
	if err != nil {
		t.Fatal(err)
	}
	var bundle bytes.Buffer
	if err := client.WriteVerificationBundle(ctx, snapshot, commit, &bundle); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Runner-Token") != "test-token" ||
			req.URL.Path != "/api/v1/runner/attempts/fixture-attempt/verification-source" ||
			req.URL.Query().Get("task_id") != "fixture" || req.URL.Query().Get("runner_id") != "fixture-runner" {
			http.Error(w, "unexpected attempt binding", http.StatusForbidden)
			return
		}
		http.ServeContent(w, req, "source.bundle", time.Time{}, bytes.NewReader(bundle.Bytes()))
	}))
	defer server.Close()
	r := &Runner{cfg: &config.Config{RunnerID: "fixture-runner", RunnerToken: "test-token"}, baseURL: server.URL,
		httpClient: server.Client(), gitClient: client}
	claim := ClaimTaskResponse{Task: &task.Task{ID: "fixture"}, Attempt: &task.TaskAttempt{ID: "fixture-attempt"},
		Verification: &task.VerificationIntent{SourceCommit: commit, IsolatedWorkspace: true}}
	destination := filepath.Join(t.TempDir(), "runner-snapshot")
	path, err := r.downloadVerificationSource(ctx, claim, destination)
	if err != nil || path != destination {
		t.Fatalf("transfer: %s, %v", path, err)
	}
	if err := client.VerifySnapshotCommit(ctx, path, commit, commit); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if _, err := r.downloadVerificationSource(ctx, claim, destination); err != nil {
		t.Fatalf("runner should reuse retained exact source: %v", err)
	}
}
