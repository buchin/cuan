package diagnostics

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

type environmentNames []string

func (n *environmentNames) String() string { return strings.Join(*n, ",") }
func (n *environmentNames) Set(value string) error {
	if !environmentKey.MatchString(value) {
		return fmt.Errorf("invalid environment variable name")
	}
	*n = append(*n, value)
	return nil
}

// RunProjectCLI manages project environments through the authenticated Cuan API.
func RunProjectCLI(args []string, in io.Reader, out, errOut io.Writer) int {
	const help = `Cuan project environments (same settings as the application UI)

Usage:
  cuan project list [--limit N]
  cuan project get PROJECT_ID
  cuan project delete PROJECT_ID
  cuan project commit PROJECT_ID SHA
  cuan project deployments PROJECT_ID [--limit N]
  cuan project deployment PROJECT_ID DEPLOY_ID
  cuan project terminal-status PROJECT_ID
  cuan project terminal-check PROJECT_ID [--isolated NAME | --recovery NAME] [--expect-output TEXT] [--codex-mcp] [--prompt-stdin]
  cuan project worktree-patch PROJECT_ID [--terminal] [--recover]
  cuan project settings show PROJECT_ID
  cuan project settings set PROJECT_ID [--deploy-script TEXT] [--auto-deploy true|false] [--deploy-branch TEXT]
  cuan project guidance show PROJECT_ID
  cuan project guidance set PROJECT_ID --goal TEXT [--instructions TEXT]
  cuan project env list PROJECT_ID [--reveal]
  cuan project env set PROJECT_ID --from-env NAME [--from-env OTHER_NAME]
  cuan project env set PROJECT_ID --file PATH   (use --file - for stdin)
  cuan project env unset PROJECT_ID --key NAME [--key OTHER_NAME]

Output is JSON, with values redacted unless list --reveal is explicit.
Set merges selected keys; unset removes only selected keys. Other settings stay intact.
--from-env imports only named process variables; values never appear in arguments.
Files/stdin accept KEY=VALUE lines with optional surrounding quotes and # comments.
Updates require project owner access and reject concurrent settings changes.
Changes apply to new tasks; existing tasks retain their environment snapshot.`
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, help)
		return 0
	}
	if args[0] == "list" {
		return runProjectListCLI(args[1:], out, errOut)
	}
	if args[0] == "get" {
		return runProjectGetCLI(args[1:], out, errOut)
	}
	if args[0] == "delete" {
		return runProjectDeleteCLI(args[1:], out, errOut)
	}
	if args[0] == "commit" {
		return runProjectCommitCLI(args[1:], out, errOut)
	}
	if args[0] == "deployments" {
		return runProjectDeploymentsCLI(args[1:], out, errOut)
	}
	if args[0] == "deployment" {
		return runProjectDeploymentCLI(args[1:], out, errOut)
	}
	if args[0] == "terminal-status" {
		return runProjectTerminalStatusCLI(args[1:], out, errOut)
	}
	if args[0] == "terminal-check" {
		return runProjectTerminalCheckCLI(args[1:], in, out, errOut)
	}
	if args[0] == "worktree-patch" {
		return runProjectWorktreePatchCLI(args[1:], out, errOut)
	}
	if args[0] == "settings" {
		return runProjectSettingsCLI(args[1:], out, errOut)
	}
	if args[0] == "guidance" {
		return runProjectGuidanceCLI(args[1:], out, errOut)
	}
	if len(args) < 2 || args[0] != "env" {
		fmt.Fprintln(errOut, help)
		return 2
	}
	if args[1] == "--help" || args[1] == "help" {
		fmt.Fprintln(out, help)
		return 0
	}
	action := args[1]
	if action != "list" && action != "set" && action != "unset" {
		fmt.Fprintln(errOut, "Use project env list, set, or unset.")
		return 2
	}
	if len(args) < 3 || strings.HasPrefix(args[2], "-") {
		fmt.Fprintln(errOut, "project ID is required before flags")
		return 2
	}
	fs := flag.NewFlagSet("project env "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var names, unset environmentNames
	var file string
	var reveal bool
	switch action {
	case "list":
		fs.BoolVar(&reveal, "reveal", false, "Explicitly include secret values in output")
	case "set":
		fs.Var(&names, "from-env", "Name of a process environment variable to import (repeatable)")
		fs.StringVar(&file, "file", "", "Read dotenv input from a file, or - for stdin")
	case "unset":
		fs.Var(&unset, "key", "Environment key to remove (repeatable)")
	}
	if err := fs.Parse(args[3:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(errOut, "Unexpected positional arguments; values must come from --from-env or --file.")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := GetCuanClient()
	var result ProjectEnvironmentResult
	var err error
	if action == "list" {
		result, err = client.GetProjectEnvironment(ctx, args[2], reveal)
	} else {
		values := map[string]string{}
		if file != "" {
			reader := in
			if file != "-" {
				f, openErr := os.Open(file)
				if openErr != nil {
					fmt.Fprintln(errOut, "Could not open environment file.")
					return 1
				}
				defer f.Close()
				reader = f
			}
			data, readErr := io.ReadAll(io.LimitReader(reader, 128001))
			if readErr != nil || len(data) > 128000 {
				fmt.Fprintln(errOut, "Could not read environment input (max 128,000 bytes).")
				return 1
			}
			values, err = parseEnvironmentInput(string(data))
			if err != nil {
				fmt.Fprintln(errOut, err)
				return 2
			}
		}
		if err = environmentFromProcess(names, values); err == nil {
			result, err = client.UpdateProjectEnvironment(ctx, args[2], values, unset)
		}
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		fmt.Fprintln(errOut, "Could not write environment result.")
		return 1
	}
	return 0
}

func parseEnvironmentInput(raw string) (map[string]string, error) {
	values := map[string]string{}
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || !environmentKey.MatchString(key) {
			return nil, fmt.Errorf("invalid environment assignment on line %d", i+1)
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate environment key on line %d", i+1)
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		values[key] = value
	}
	return values, nil
}

func runProjectListCLI(args []string, out, errOut io.Writer) int {
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		fmt.Fprintln(errOut, "configure Cuan API URL and auth token first")
		return 1
	}
	fs := flag.NewFlagSet("project list", flag.ContinueOnError)
	fs.SetOutput(errOut)
	limit := fs.Int("limit", 20, "Maximum projects to return")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	projects, err := client.ListProjects(ctx, *limit)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"projects": projects, "total": len(projects)})
	return 0
}

func runProjectGetCLI(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errOut, "project ID or name is required")
		return 2
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		fmt.Fprintln(errOut, "configure Cuan API URL and auth token first")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	proj, err := client.GetProject(ctx, args[0])
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	redactProjectSensitiveSettings(proj)
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(proj)
	return 0
}

func runProjectDeleteCLI(args []string, out, errOut io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(errOut, "usage: cuan project delete PROJECT_ID")
		return 2
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		fmt.Fprintln(errOut, "configure Cuan API URL and auth token first")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := client.DeleteProject(ctx, args[0])
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
	return 0
}

func runProjectDeploymentsCLI(args []string, out, errOut io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(errOut, "project ID is required before flags")
		return 2
	}
	fs := flag.NewFlagSet("project deployments", flag.ContinueOnError)
	fs.SetOutput(errOut)
	limit := fs.Int("limit", 20, "Maximum number of deployments")
	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		fmt.Fprintln(errOut, "configure Cuan API URL and auth token first")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := client.ListProjectDeployments(ctx, args[0], *limit)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
	return 0
}

func runProjectDeploymentCLI(args []string, out, errOut io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(errOut, "project ID and deployment ID are required")
		return 2
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		fmt.Fprintln(errOut, "configure Cuan API URL and auth token first")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := client.GetProjectDeployment(ctx, args[0], args[1])
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
	return 0
}

func runProjectTerminalStatusCLI(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errOut, "project ID is required")
		return 2
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		fmt.Fprintln(errOut, "configure Cuan API URL and auth token first")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := client.GetProjectTerminalStatus(ctx, args[0])
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
	return 0
}
