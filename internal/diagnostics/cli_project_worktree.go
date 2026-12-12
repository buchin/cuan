package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

func runProjectWorktreePatchCLI(args []string, out, errOut io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(errOut, "Usage: cuan project worktree-patch PROJECT_ID")
		return 2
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
	resp, err := client.doRequest(ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(args[0])+"/repo/worktree-patch", nil)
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
		BaseCommit string   `json:"base_commit"`
		Patch      []byte   `json:"patch_base64"`
		Untracked  []string `json:"untracked"`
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
