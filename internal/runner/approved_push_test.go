package runner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

// An approved `allow_push=true` contract must actually publish the task branch.
// This task's own instructions parsed to allow_push=true, yet a checkpoint was
// reported as delivered only while the remote branch was missing. Prove the
// approved policy reaches a confirmed push instead of a silent no-op.
func TestAllowPushContractPublishesTheTaskBranch(t *testing.T) {
	instructions := executionpolicy.FormatContract(true, true, false) + "\nImplement the approved change and commit it to the task branch."
	policy := executionpolicy.FromInstructions(instructions)
	if policy.DenyPush || policy.ReadOnlyRepository || policy.DenyDeploy {
		t.Fatalf("approved allow_push=true was not honoured: %+v", policy)
	}

	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--initial-branch=main")
	run("config", "user.email", "fixture@example.invalid")
	run("config", "user.name", "Fixture")
	if err := os.WriteFile(filepath.Join(root, "feature.txt"), []byte("approved change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "feature.txt")
	run("commit", "-m", "Implement once")
	commit := run("rev-parse", "HEAD")
	run("checkout", "-b", "task/approved")

	published := ""
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/task/publish" || r.Header.Get("Authorization") != "Bearer bound-capability" {
			t.Error("publication escaped the bound capability")
		}
		published = commit
		fmt.Fprintf(w, `{"commit_sha":%q,"branch":"task/approved","pushed":true}`, commit)
	}))
	defer api.Close()

	claim := ClaimTaskResponse{
		RepoURL:   "https://github.com/fixture/repo.git",
		RepoOwner: "fixture",
		RepoName:  "repo",
		// The claim may not narrow an approved contract.
		PublicationLimits: executionpolicy.PublicationPolicy{},
		TaskAgent:         &TaskAgentCapability{API: api.URL + "/task", Token: "bound-capability"},
		Task:              &task.Task{ID: "approved", Title: "Ship approved change", Instructions: instructions},
	}
	worker := NewRunner(&config.Config{}, nil)
	outcome := CompleteAttemptRequest{Status: task.AttemptStatusSucceeded}
	worker.postExecutionGitFlow(context.Background(), &git.TaskWorkspace{Path: root, BranchName: "task/approved"}, claim.Task, &task.TaskAttempt{ID: "attempt"}, claim, &outcome, task.ExecutionCategoryCode)

	if outcome.Status != task.AttemptStatusSucceeded {
		t.Fatalf("approved publication failed the attempt: %+v", outcome.ErrorMessage)
	}
	if published != commit || outcome.CommitSHA != commit {
		t.Fatalf("task branch was not published: published=%q commit=%q outcome=%q", published, commit, outcome.CommitSHA)
	}
	if outcome.BranchName != "task/approved" {
		t.Fatalf("published branch identity lost: %q", outcome.BranchName)
	}
}
