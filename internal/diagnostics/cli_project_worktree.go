package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

func runProjectWorktreePatchCLI(args []string, out, errOut io.Writer) int {
	if len(args) < 1 || strings.HasPrefix(args[0], "-") || args[0] == "" {
		fmt.Fprintln(errOut, "Usage: cuan project worktree-patch PROJECT_ID [--terminal] [--recover]")
		return 2
	}
	query := url.Values{}
	for _, arg := range args[1:] {
		switch arg {
		case "--terminal":
			query.Set("terminal", "1")
		case "--recover":
			query.Set("recover", "1")
		default:
			fmt.Fprintln(errOut, "Usage: cuan project worktree-patch PROJECT_ID [--terminal] [--recover]")
			return 2
		}
	}
	if err := taskSessionOwnerWriteError(); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := GetCuanClient()
	if !client.IsConfigured() {
		fmt.Fprintln(errOut, "Configure the Cuan connection first.")
		return 1
	}
	path := "/api/v1/projects/" + url.PathEscape(args[0]) + "/repo/worktree-patch"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	resp, err := client.doRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(errOut, "Project worktree patch could not be downloaded (HTTP %d).\n", resp.StatusCode)
		return 1
	}
	var result struct {
		BaseCommit string                    `json:"base_commit"`
		Patch      []byte                    `json:"patch_base64"`
		Untracked  []string                  `json:"untracked"`
		Codex      []agent.CodexProjectPatch `json:"codex_patches,omitempty"`
		Commits    []string                  `json:"unreachable_commits,omitempty"`
		Stashes    []string                  `json:"stash_commits,omitempty"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&result) != nil || result.BaseCommit == "" {
		fmt.Fprintln(errOut, "Invalid project worktree patch.")
		return 1
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}

func runProjectCommitCLI(args []string, out, errOut io.Writer) int {
	if len(args) != 2 || strings.TrimSpace(args[0]) == "" || strings.TrimSpace(args[1]) == "" {
		fmt.Fprintln(errOut, "Usage: cuan project commit PROJECT_ID SHA")
		return 2
	}
	client := GetCuanClient()
	if !client.IsConfigured() {
		fmt.Fprintln(errOut, "Configure the Cuan connection first.")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	path := "/api/v1/projects/" + url.PathEscape(args[0]) + "/commits/" + url.PathEscape(args[1])
	resp, err := client.doRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(errOut, "Project commit could not be read (HTTP %d).\n", resp.StatusCode)
		return 1
	}
	var result json.RawMessage
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result) != nil {
		fmt.Fprintln(errOut, "Invalid project commit response.")
		return 1
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}
