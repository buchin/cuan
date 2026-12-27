package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/publication"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

// Preparation transport accepts identity only. The target/path/environment are
// derived from canonical native evidence and frozen owner project configuration.
func (s *Server) handleRunnerNativeReleasePreparation(w http.ResponseWriter, r *http.Request) {
	var input struct {
		TaskID   string `json:"task_id"`
		RunnerID string `json:"runner_id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF || input.TaskID == "" || input.RunnerID == "" {
		respondJSONError(w, 400, "Invalid native preparation identity")
		return
	}
	attemptID := chi.URLParam(r, "id")
	d, _, err := s.authorizedNativeReleaseAttempt(r.Context(), input.TaskID, attemptID, input.RunnerID)
	if err != nil {
		respondNativePreparationFailure(w, 409, "authorization", "Native release authorization is no longer active")
		return
	}
	if s.projectSvc == nil {
		respondNativePreparationFailure(w, 503, "project_context", "Saved release project unavailable")
		return
	}
	p, err := s.projectSvc.TaskContext(r.Context(), d.ProjectID, d.Instructions)
	if err != nil || p == nil || p.IsArchived {
		respondNativePreparationFailure(w, 409, "project_context", "Saved native project context unavailable")
		return
	}
	selectedEnvironment := project.ParseEnvironment(project.SettingsFromMetadata(p.Metadata).Environment)
	sshConfig, configErr := publication.FromEnvironment(selectedEnvironment)
	if configErr != nil {
		respondNativePreparationFailure(w, 503, "publication_config", "Saved release verification and SSH host trust must be configured before native publication")
		return
	}
	prepared, err := s.ensureNativeReleasePreparation(r.Context(), d.ID, attemptID, input.RunnerID)
	if err != nil {
		if errors.Is(err, git.ErrMergeConflict) {
			event := &task.TaskActivity{ID: "native-release-merge-conflict:" + attemptID, TaskID: d.ID, AttemptID: &attemptID, ActivityType: "native_release_preparation_failed", Author: "cuan-native-release", Message: "source_merge_conflict", CreatedAt: time.Now().UTC()}
			if err := s.taskSvc.Store().CreateActivity(r.Context(), event); err != nil {
				respondJSONError(w, 503, "Native preparation diagnosis could not be saved")
				return
			}
			respondJSON(w, 409, map[string]string{"error": "Reviewed source conflicts with the release branch; reconcile source before requesting a new release", "code": "source_merge_conflict"})
			return
		}
		var failure *nativePreparationError
		if errors.Is(err, git.ErrWorkflowScopeRequired) {
			// A scope rejection is terminal for this connection: repeating the
			// identical push only burns attempts. Persist the safe category so the
			// coordinator can ask the owner to reconnect instead of retrying.
			const code = "source_workflow_scope"
			raw, _ := json.Marshal(map[string]string{"code": code, "source_commit": d.CommitSHA})
			event := &task.TaskActivity{ID: "native-release-workflow-scope:" + attemptID, TaskID: d.ID, AttemptID: &attemptID, ActivityType: "native_release_preparation_failed", Author: "cuan-native-release", Message: string(raw), CreatedAt: time.Now().UTC()}
			if err := s.taskSvc.Store().CreateActivity(r.Context(), event); err != nil {
				respondJSONError(w, 503, "Native preparation diagnosis could not be saved")
				return
			}
			respondJSON(w, 409, map[string]string{"error": git.ErrWorkflowScopeRequired.Error(), "code": code})
			return
		}
		if errors.As(err, &failure) {
			code := "native_preparation_" + failure.stage
			detail := nativePreparationDetail(failure.cause)
			// Persist only native stage identity and allowlisted static detail
			// categories, never Git/SSH stderr or project values. Preparation can
			// publish Git refs but cannot run the release.
			payload := map[string]string{"code": code, "source_commit": d.CommitSHA}
			resp := map[string]string{"error": failure.Error(), "code": code}
			if detail != "" {
				payload["detail"] = detail
				resp["detail"] = detail
			}
			raw, _ := json.Marshal(payload)
			event := &task.TaskActivity{ID: "native-release-preparation-failure:" + attemptID, TaskID: d.ID, AttemptID: &attemptID, ActivityType: "native_release_preparation_failed", Author: "cuan-native-release", Message: string(raw), CreatedAt: time.Now().UTC()}
			if err := s.taskSvc.Store().CreateActivity(r.Context(), event); err != nil {
				respondJSONError(w, 503, "Native preparation diagnosis could not be saved")
				return
			}
			respondJSON(w, 409, resp)
			return
		}
		respondNativePreparationFailure(w, 409, "source_preparation", "Native release source publication or preparation could not be verified")
		return
	}
	saved, err := task.NativeReleasePreparationForAttempt(r.Context(), s.taskSvc.Store(), &d.Task, attemptID)
	if err != nil || saved == nil {
		respondNativePreparationFailure(w, 409, "canonical_preparation", "Canonical native preparation unavailable")
		return
	}
	environment := selectedEnvironment
	// Runtime home/cache locations are private to this exact release checkout,
	// regardless of ambient host HOME or an old project execution path.
	root, err := os.OpenRoot(prepared.Path)
	if err != nil {
		respondNativePreparationFailure(w, 503, "runtime_paths", "Private native runtime unavailable")
		return
	}
	defer root.Close()
	paths := []string{".git/cuan-native-runtime", ".git/cuan-native-runtime/home", ".git/cuan-native-runtime/cache", ".git/cuan-native-runtime/config", ".git/cuan-native-runtime/data", ".git/cuan-native-runtime/tmp"}
	for _, path := range paths {
		if err := root.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			respondNativePreparationFailure(w, 503, "runtime_paths", "Private native runtime unavailable")
			return
		}
		info, err := root.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
			respondNativePreparationFailure(w, 503, "runtime_permissions", "Private native runtime changed")
			return
		}
	}
	base := filepath.Join(prepared.Path, ".git", "cuan-native-runtime")
	environment["HOME"] = filepath.Join(base, "home")
	environment["XDG_CACHE_HOME"] = filepath.Join(base, "cache")
	environment["XDG_CONFIG_HOME"] = filepath.Join(base, "config")
	environment["XDG_DATA_HOME"] = filepath.Join(base, "data")
	environment["TMPDIR"] = filepath.Join(base, "tmp")
	environment["GOCACHE"] = filepath.Join(base, "cache", "go")
	environment["GOPATH"] = filepath.Join(base, "data", "go")
	environment["NPM_CONFIG_CACHE"] = filepath.Join(base, "cache", "npm")
	npmrc := ".git/cuan-native-runtime/config/npmrc"
	if err := writeNativeRuntimeFile(root, npmrc, []byte{}, 0600); err != nil {
		respondNativePreparationFailure(w, 503, "npm_config", "Private npm configuration unavailable")
		return
	}
	environment["NPM_CONFIG_USERCONFIG"] = filepath.Join(base, "config", "npmrc")
	environment["NPM_CONFIG_GLOBALCONFIG"] = "/dev/null"
	environment["GIT_CONFIG_GLOBAL"] = "/dev/null"
	environment["GIT_CONFIG_NOSYSTEM"] = "1"

	if environment["PATH"] == "" {
		environment["PATH"] = "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"
	}
	sshBin, sshErr := prepareNativeReleaseSSH(r.Context(), root, prepared.Path, sshConfig)
	if sshErr != nil {
		respondNativePreparationFailure(w, 503, "ssh_runtime", "Private SSH runtime and saved host trust could not be prepared")
		return
	}
	environment["PATH"] = sshBin + string(os.PathListSeparator) + environment["PATH"]
	environment["CUAN_DEPLOY_BRANCH"] = prepared.Branch
	environment["CUAN_DEPLOY_EXCLUDE_TASK"] = d.ID
	environment["CUAN_DEPLOY_EXCLUDE_ATTEMPT"] = attemptID
	// Revalidate authorization after preparing runtime directories, before
	// returning any owner execution environment to the authenticated runner.
	fresh, _, err := s.authorizedNativeReleaseAttempt(r.Context(), d.ID, attemptID, input.RunnerID)
	if err != nil || fresh.ProjectID != d.ProjectID || fresh.Instructions != d.Instructions {
		respondNativePreparationFailure(w, 409, "context_changed", "Native release scope changed during preparation")
		return
	}
	currentProject, projectErr := s.projectSvc.TaskContext(r.Context(), fresh.ProjectID, fresh.Instructions)
	currentPreparation, preparationErr := task.NativeReleasePreparationForAttempt(r.Context(), s.taskSvc.Store(), &fresh.Task, attemptID)
	if projectErr != nil || currentProject == nil || currentProject.IsArchived || currentProject.RepoURL != p.RepoURL || currentProject.LocalPath != p.LocalPath || currentProject.DefaultBranch != p.DefaultBranch || string(currentProject.Metadata) != string(p.Metadata) || preparationErr != nil || currentPreparation == nil || *currentPreparation != *saved {
		respondNativePreparationFailure(w, 409, "context_changed", "Native release project or preparation changed")
		return
	}
	if err := s.projectSvc.CheckNativeReleaseTarget(r.Context(), d.ProjectID, d.Instructions, saved.Repository, saved.TargetBranch, saved.TargetCommit); err != nil {
		respondNativePreparationFailure(w, 409, "remote_target", "Prepared release no longer matches its remote branch")
		return
	}
	// These are execution context from native remote observation, not task
	// acceptance or an authorization grant conveyed by environment alone.
	environment["CUAN_NATIVE_RELEASE_SYNC_SHA"] = saved.TargetCommit
	environment["CUAN_NATIVE_RELEASE_SYNC_BRANCH"] = saved.TargetBranch
	keys := make([]string, 0, len(environment))
	for key := range environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	selected := make([]string, 0, len(keys))
	for _, key := range keys {
		selected = append(selected, key+"="+environment[key])
	}

	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, runner.NativeReleaseExecution{Workspace: prepared, Environment: selected})
}

// Only static native stage names cross this boundary. Do not include provider
// stderr, paths, environment values or credentials in preparation diagnostics.
func respondNativePreparationFailure(w http.ResponseWriter, status int, stage, message string) {
	respondJSON(w, status, map[string]string{"error": message, "code": "native_preparation_" + stage})
}
