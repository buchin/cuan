package runner

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

func (r *Runner) requestNativeReleasePreparation(ctx context.Context, claim ClaimTaskResponse) (*NativeReleaseExecution, string) {
	if r.cfg.RunnerToken == "" || claim.Task == nil || claim.Attempt == nil || claim.NativeRelease == nil {
		return nil, ""
	}
	response, err := r.doRequest(ctx, http.MethodPost, "/api/v1/runner/attempts/"+url.PathEscape(claim.Attempt.ID)+"/release/prepare", map[string]string{"task_id": claim.Task.ID, "runner_id": r.cfg.RunnerID})
	if err != nil {
		return nil, ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		}
		decoder := json.NewDecoder(io.LimitReader(response.Body, 2048))
		if (response.StatusCode == http.StatusConflict || response.StatusCode == http.StatusServiceUnavailable) && decoder.Decode(&failure) == nil && decoder.Decode(new(any)) == io.EOF {
			if response.StatusCode == http.StatusConflict && failure.Code == "source_merge_conflict" {
				return nil, task.NativeReleaseMergeConflictMessage
			}
			if response.StatusCode == http.StatusConflict && failure.Code == "source_workflow_scope" {
				return nil, task.NativeReleaseWorkflowScopeMessage
			}
			stage := strings.TrimPrefix(failure.Code, "native_preparation_")
			switch stage {
			case "publication_config", "source_preparation", "canonical_preparation", "runtime_paths", "runtime_permissions", "npm_config", "ssh_runtime", "context_changed", "remote_target", "authorization", "saved_preparation", "source_workspace", "project_context", "source_lease", "source_identity", "release_manifest", "runtime", "source_push", "merge", "release_workspace":
				if failure.Code == "native_preparation_"+stage {
					switch failure.Detail {
					case "invalid_object_id", "rev_parse_head_failed", "head_mismatch", "ancestry_failed", "status_failed", "build_output_invalid", "foreign_worktree_changes", "cold_snapshot", "git_metadata_invalid", "sparse_checkout":
						return nil, "Native release preparation failed at " + stage + " (" + failure.Detail + "); no release process started"
					}
					return nil, "Native release preparation failed at " + stage + "; no release process started"
				}
			}
		}
		return nil, ""
	}
	var preparation NativeReleaseExecution
	decoder := json.NewDecoder(io.LimitReader(response.Body, 256<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&preparation) != nil || decoder.Decode(&struct{}{}) != io.EOF || preparation.Workspace == nil || preparation.Environment == nil || preparation.Workspace.SourceCommit != claim.NativeRelease.SourceCommit || preparation.Workspace.Branch != claim.NativeRelease.TargetBranch || preparation.Workspace.ManifestHash != claim.NativeRelease.ManifestHash {
		return nil, ""
	}
	return &preparation, ""
}
