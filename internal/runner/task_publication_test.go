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
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

// A developer checkpoint that could not be saved to the registered remote is a
// failed delivery, not a successful attempt. Hiding that failure is what made
// the next attempt repeat the implementation instead of resuming the commit.
func TestUnconfirmedTaskPublicationFailsTheAttempt(t *testing.T) {
	gitBin, e := exec.LookPath("git")
	if e != nil {
		t.Fatal(e)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(gitBin, args...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	for _, scenario := range []string{"publish rejected", "channel missing", "confirmed"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			run("init", "--initial-branch=main", root)
			run("-C", root, "config", "user.email", "fixture@example.invalid")
			run("-C", root, "config", "user.name", "Fixture")
			os.WriteFile(filepath.Join(root, "feature.txt"), []byte("approved change\n"), 0600)
			run("-C", root, "add", "feature.txt")
			run("-C", root, "commit", "-m", "Implement once")
			commit := run("-C", root, "rev-parse", "HEAD")
			run("-C", root, "checkout", "-b", "task/fixture")

			calls := 0
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/task/publish" || r.Header.Get("Authorization") != "Bearer bound-capability" {
					t.Error("publication escaped the bound capability")
				}
				if scenario == "publish rejected" {
					w.WriteHeader(409)
					return
				}
				fmt.Fprintf(w, `{"commit_sha":%q,"branch":"task/fixture","pushed":true}`, commit)
			}))
			defer api.Close()

			claim := ClaimTaskResponse{
				RepoURL:   "https://github.com/fixture/repo.git",
				RepoOwner: "fixture",
				RepoName:  "repo",
			}
			if scenario != "channel missing" {
				claim.TaskAgent = &TaskAgentCapability{API: api.URL + "/task", Token: "bound-capability"}
			}
			worker := NewRunner(&config.Config{}, nil)
			outcome := CompleteAttemptRequest{Status: task.AttemptStatusSucceeded}
			worker.postExecutionGitFlow(context.Background(), &git.TaskWorkspace{Path: root, BranchName: "task/fixture"}, &task.Task{ID: "task", Title: "Ship one change"}, &task.TaskAttempt{ID: "attempt"}, claim, &outcome, task.ExecutionCategoryCode)

			if outcome.CommitSHA != commit {
				t.Fatalf("local checkpoint identity lost: %q", outcome.CommitSHA)
			}
			resumed := strings.Contains(outcome.ErrorMessage, "resume publication of that commit") && strings.Contains(outcome.ErrorMessage, commit)
			switch scenario {
			case "confirmed":
				if outcome.Status != task.AttemptStatusSucceeded || calls != 1 {
					t.Fatalf("confirmed publication not delivered: %+v calls=%d", outcome.Status, calls)
				}
			case "channel missing":
				if outcome.Status != task.AttemptStatusFailed || !resumed || calls != 0 {
					t.Fatalf("missing channel did not fail fast with an actionable reason: %+v calls=%d", outcome.ErrorMessage, calls)
				}
			default:
				if outcome.Status != task.AttemptStatusFailed || !resumed || calls != 1 {
					t.Fatalf("unconfirmed push reported success: %+v calls=%d", outcome.ErrorMessage, calls)
				}
			}
			if run("-C", root, "rev-parse", "HEAD") != commit || run("-C", root, "status", "--porcelain") != "" {
				t.Fatal("publication failure changed or lost the retained commit")
			}
		})
	}
}

// A local archive repository has no remote to push to; its commit already is the
// durable result and must not be reported as a failed publication.
func TestLocalRepositoryKeepsSucceededWithoutPush(t *testing.T) {
	root := t.TempDir()
	gitBin, e := exec.LookPath("git")
	if e != nil {
		t.Fatal(e)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(gitBin, args...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--initial-branch=main", root)
	run("-C", root, "config", "user.email", "fixture@example.invalid")
	run("-C", root, "config", "user.name", "Fixture")
	os.WriteFile(filepath.Join(root, "guide.md"), []byte("archived work\n"), 0600)
	run("-C", root, "add", "guide.md")
	run("-C", root, "commit", "-m", "Saved work")

	worker := NewRunner(&config.Config{}, nil)
	outcome := CompleteAttemptRequest{Status: task.AttemptStatusSucceeded}
	worker.postExecutionGitFlow(context.Background(), &git.TaskWorkspace{Path: root, BranchName: "main"}, &task.Task{ID: "archive", Title: "Archive work"}, &task.TaskAttempt{ID: "attempt"}, ClaimTaskResponse{RepoURL: "file://" + root}, &outcome, task.ExecutionCategoryCode)
	if outcome.Status != task.AttemptStatusSucceeded {
		t.Fatalf("local archive result was failed for having no remote: %+v", outcome.ErrorMessage)
	}
}

func TestTaskPublicationRequiresExactSavedReceipt(t *testing.T) {
	commit := strings.Repeat("a", 40)
	for _, scenario := range []string{"confirmed", "wrong commit", "wrong branch", "not pushed", "empty response", "rejected", "trailing response"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("GH_TOKEN", "AMBIENT_HOST_TOKEN")
			t.Setenv("GITHUB_TOKEN", "AMBIENT_OTHER_TOKEN")
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/task/publish" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer bound-capability" || r.ContentLength > 0 {
					t.Error("publication escaped bound capability contract")
				}
				if scenario == "rejected" {
					w.WriteHeader(409)
					return
				}
				if scenario == "empty response" {
					return
				}
				actual, branch, pushed := commit, "task/id", true
				if scenario == "wrong commit" {
					actual = strings.Repeat("b", 40)
				}
				if scenario == "wrong branch" {
					branch = "task/other"
				}
				if scenario == "not pushed" {
					pushed = false
				}
				fmt.Fprintf(w, `{"commit_sha":%q,"branch":%q,"pushed":%t,"pull_request":{"number":7,"html_url":"https://github.com/owner/repo/pull/7"}}`, actual, branch, pushed)
				if scenario == "trailing response" {
					fmt.Fprint(w, `{}`)
				}
			}))
			defer api.Close()
			r := &Runner{httpClient: api.Client()}
			result := &CompleteAttemptRequest{CommitSHA: commit}
			err := r.publishTaskExecution(context.Background(), &TaskAgentCapability{API: api.URL + "/task", Token: "bound-capability"}, result, "task/id")
			if scenario == "confirmed" {
				if err != nil || result.PRNumber != 7 {
					t.Fatal("confirmed publication lost", err, result)
				}
			} else if err == nil || result.PRNumber != 0 || result.CommitSHA != commit {
				t.Fatal("invalid receipt accepted or local result lost", err, result)
			}
		})
	}
}
