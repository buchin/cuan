package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/buchin/cuan/internal/git"
)

func (r *Runner) publishTaskExecution(ctx context.Context, capability *TaskAgentCapability, result *CompleteAttemptRequest, branch string) error {
	return r.publishTaskExecutionWithBundle(ctx, capability, result, "", branch, "")
}

func (r *Runner) publishTaskExecutionWithBundle(ctx context.Context, capability *TaskAgentCapability, result *CompleteAttemptRequest, wsPath, branch, defaultBranch string) error {
	if capability == nil || capability.API == "" || capability.Token == "" || result.CommitSHA == "" {
		return errors.New("The bound task publication channel or committed result is unavailable")
	}
	var body io.Reader
	var bundleFile *os.File
	var cleanup func()
	if wsPath != "" && r.gitClient != nil {
		bundlePath, clean, bundleErr := r.gitClient.CreateBranchBundle(ctx, wsPath, branch, result.CommitSHA)
		if bundleErr != nil {
			return fmt.Errorf("create branch bundle for %s (%s): %w", branch, result.CommitSHA, bundleErr)
		}
		f, openErr := os.Open(bundlePath)
		if openErr != nil {
			clean()
			return fmt.Errorf("open branch bundle for %s (%s): %w", branch, result.CommitSHA, openErr)
		}
		bundleFile = f
		cleanup = clean
		body = f
	}
	if bundleFile != nil {
		defer func() {
			_ = bundleFile.Close()
			if cleanup != nil {
				cleanup()
			}
		}()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(capability.API, "/")+"/publish", body)
	if err != nil {
		return errors.New("The bound task publication channel is invalid")
	}
	req.Header.Set("Authorization", "Bearer "+capability.Token)
	if bundleFile != nil {
		req.Header.Set("Content-Type", "application/x-git-bundle")
		req.Header.Set("X-Cuan-Bundle-Branch", branch)
		req.Header.Set("X-Cuan-Bundle-Commit", result.CommitSHA)
	}
	response, err := r.httpClient.Do(req)
	if err != nil {
		return errors.New("The task publication receipt was not received")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		bodySnippet, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		detail := strings.TrimSpace(string(bodySnippet))
		if detail != "" {
			return fmt.Errorf("The project publication channel returned status %d: %s", response.StatusCode, detail)
		}
		return fmt.Errorf("The project publication channel returned status %d", response.StatusCode)
	}
	var receipt struct {
		Commit string                 `json:"commit_sha"`
		Branch string                 `json:"branch"`
		Pushed bool                   `json:"pushed"`
		PR     *git.PullRequestResult `json:"pull_request"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if decoder.Decode(&receipt) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("The publication receipt could not be parsed")
	}
	allowedBranch := receipt.Branch == branch || (defaultBranch != "" && receipt.Branch == defaultBranch)
	if !receipt.Pushed || receipt.Commit != result.CommitSHA || !allowedBranch {
		return fmt.Errorf("The publication receipt does not confirm this exact task branch and commit (expected branch=%s commit=%s, got pushed=%t branch=%s commit=%s)", branch, result.CommitSHA, receipt.Pushed, receipt.Branch, receipt.Commit)
	}
	if receipt.PR != nil {
		result.PRURL, result.PRNumber = receipt.PR.HTMLURL, receipt.PR.Number
	}
	return nil
}
