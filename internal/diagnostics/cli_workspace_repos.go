package diagnostics

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func runRepoProjects(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("repo projects", flag.ContinueOnError)
	fs.SetOutput(errOut)
	jsonFlag := fs.Bool("json", false, "Output structured JSON response")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	capData, err := loadTaskSessionCapability()
	if err != nil {
		fmt.Fprintf(errOut, "repo projects requires an active task session capability: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodGet, "/workspace/projects", nil)
	if err != nil {
		fmt.Fprintf(errOut, "Could not list workspace projects: %v\n", err)
		return 1
	}
	if status < 200 || status >= 300 {
		fmt.Fprintf(errOut, "Workspace project catalog failed (HTTP %d): %s\n", status, strings.TrimSpace(string(raw)))
		return 1
	}
	if *jsonFlag {
		fmt.Fprintln(out, strings.TrimSpace(string(raw)))
		return 0
	}
	var payload struct {
		ContainerDir string `json:"container_dir"`
		Projects     []struct {
			ID                string `json:"id"`
			Name              string `json:"name"`
			RepoURL           string `json:"repo_url"`
			DefaultBranch     string `json:"default_branch"`
			CloneStatus       string `json:"clone_status"`
			OpenedInWorkspace bool   `json:"opened_in_workspace"`
			WorkspacePath     string `json:"workspace_path"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		fmt.Fprintln(out, strings.TrimSpace(string(raw)))
		return 0
	}
	if payload.ContainerDir != "" {
		fmt.Fprintf(out, "Container: %s\n", payload.ContainerDir)
	}
	for _, p := range payload.Projects {
		state := p.CloneStatus
		if p.OpenedInWorkspace {
			state = "opened -> " + p.WorkspacePath
		}
		fmt.Fprintf(out, "- %s (%s) [%s] %s\n", p.Name, p.ID, state, p.RepoURL)
	}
	return 0
}

func runRepoOpen(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("repo open", flag.ContinueOnError)
	fs.SetOutput(errOut)
	jsonFlag := fs.Bool("json", false, "Output structured JSON response")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		fmt.Fprintln(errOut, "Usage: cuan repo open <project-id-or-name> [--json]")
		return 2
	}
	capData, err := loadTaskSessionCapability()
	if err != nil {
		fmt.Fprintf(errOut, "repo open requires an active task session capability: %v\n", err)
		return 1
	}
	target := strings.TrimSpace(fs.Arg(0))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodPost, "/workspace/projects/"+url.PathEscape(target)+"/open", nil)
	if err != nil {
		fmt.Fprintf(errOut, "Could not open project %q: %v\n", target, err)
		return 1
	}
	if status < 200 || status >= 300 {
		fmt.Fprintf(errOut, "Failed to open project %q (HTTP %d): %s\n", target, status, strings.TrimSpace(string(raw)))
		return 1
	}
	if *jsonFlag {
		fmt.Fprintln(out, strings.TrimSpace(string(raw)))
		return 0
	}
	var res struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		BranchName string `json:"branch_name"`
		HeadCommit string `json:"head_commit"`
		Reused     bool   `json:"reused"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		fmt.Fprintln(out, strings.TrimSpace(string(raw)))
		return 0
	}
	action := "Opened"
	if res.Reused {
		action = "Reused"
	}
	fmt.Fprintf(out, "%s %s at %s (branch %s, head %s)\n", action, res.Name, res.Path, res.BranchName, res.HeadCommit)
	return 0
}
