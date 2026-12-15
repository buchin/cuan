package server

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	gitpkg "github.com/buchin/cuan/internal/git"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleProjectWorktreePatch(w http.ResponseWriter, r *http.Request) {
	if !s.requireOwnerRole(w, r) || !s.requireOAuthOwner(w, r) {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, 503, "Project storage is unavailable")
		return
	}
	project, err := s.projectSvc.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil || project == nil || project.LocalPath == "" {
		respondJSONError(w, 404, "Project checkout is unavailable")
		return
	}
	workDir := project.LocalPath
	if r.URL.Query().Get("terminal") == "1" {
		workDir, err = s.projectSvc.ExistingProjectTerminalWorkspace(r.Context(), project.ID, project)
		if err != nil || workDir == "" {
			respondJSONError(w, 404, "Project Terminal worktree is unavailable")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	git := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "-C", workDir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		return cmd
	}
	head, err := git("rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		respondJSONError(w, 409, "Project checkout has no readable HEAD")
		return
	}
	base := strings.TrimSpace(string(head))
	cmd := git("diff", "--no-ext-diff", "--no-textconv", "--binary", base, "--")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		respondJSONError(w, 503, "Could not read project changes")
		return
	}
	const maxPatch = 2 << 20
	patch, readErr := io.ReadAll(io.LimitReader(out, maxPatch+1))
	if len(patch) > maxPatch {
		cancel()
	}
	waitErr := cmd.Wait()
	if len(patch) > maxPatch {
		respondJSONError(w, 413, "Project changes exceed the patch download limit")
		return
	}
	if readErr != nil || waitErr != nil {
		respondJSONError(w, 503, "Could not read project changes")
		return
	}
	latest, err := git("rev-parse", "--verify", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(latest)) != base {
		respondJSONError(w, 409, "Project HEAD changed during export")
		return
	}
	var untracked []string
	names, err := git("ls-files", "--others", "--exclude-standard", "-z").Output()
	if err != nil {
		respondJSONError(w, 503, "Could not list untracked project files")
		return
	}
	if len(names) > 64<<10 {
		respondJSONError(w, 413, "Project has too many untracked file names to export")
		return
	}
	if len(names) > 0 {
		untracked = strings.Split(strings.TrimSuffix(string(names), "\x00"), "\x00")
	}
	w.Header().Set("Cache-Control", "no-store")
	result := map[string]any{"base_commit": base, "patch_base64": patch, "untracked": untracked}
	if r.URL.Query().Get("recover") == "1" {
		owner := s.accountOwner(w, r)
		if owner == "" {
			return
		}
		since := time.Now().Add(-24 * time.Hour)
		result["codex_patches"] = agent.RecoverCodexProjectPatches(owner, workDir, since)
		var candidates []string
		if objects, err := git("fsck", "--no-reflogs", "--unreachable", "--no-progress").Output(); err == nil {
			var commits []string
			for _, line := range strings.Split(string(objects), "\n") {
				hash := strings.TrimPrefix(line, "unreachable commit ")
				if hash != line && gitpkg.IsCommitHash(hash) {
					commits = append(commits, hash)
				}
			}
			if len(commits) > 0 {
				recent := git("rev-list", "--no-walk=sorted", "--since="+since.Format(time.RFC3339), "--max-count=64", "--stdin")
				recent.Stdin = strings.NewReader(strings.Join(commits, "\n") + "\n")
				if data, err := recent.Output(); err == nil {
					candidates = strings.Fields(string(data))
				}
			}
		}
		result["unreachable_commits"] = candidates
		stashes, err := git("stash", "list", "--format=%H").Output()
		if err == nil {
			result["stash_commits"] = strings.Fields(string(stashes))
		}
	}
	respondJSON(w, 200, result)
}
