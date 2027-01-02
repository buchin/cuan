package diagnostics

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/buchin/cuan/internal/taskcli"
)

// RunBoundTaskMCP serves the regular MCP protocol within a claimed task.
// The runner never uses this entry point to fall back to an Owner session.
func RunBoundTaskMCP(in io.Reader, out io.Writer, errOut io.Writer) int {
	if !boundTaskSession() {
		fmt.Fprintln(errOut, "This MCP server requires a bound task capability.")
		return 1
	}
	return RunMCP(in, out, errOut)
}

var taskSessionMCPTools = []mcpToolDefinition{
	{Name: "prepare_current_task_report", Description: "Read the bound current task and prepare review JSON with unchanged original acceptance IDs/text/order and empty evidence. This does not submit a report or accept work. Fill factual observations and leave unmet criteria false before report_current_task. No task IDs or Owner credentials are accepted.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	{Name: "get_current_task", Description: "Read the task and attempt bound to this worker session using its private task capability. No task ID or Owner credentials are accepted.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	{Name: "list_current_task_contact_credentials", Description: "List encrypted CRM access credential metadata (label, host, username, notes, id — never plaintext secrets) strictly scoped to the customer contact bound to this task's source room.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	{Name: "run_current_task_contact_ssh", Description: "Run a remote SSH command using a saved CRM contact credential strictly scoped to this task's source room. The secret is injected directly into the SSH subprocess environment and scrubbed from all output — never returned to the model.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"credential_id": map[string]any{"type": "string", "description": "Credential UUID returned by list_current_task_contact_credentials"}, "command": map[string]any{"type": "string", "description": "Remote shell command to execute over SSH"}, "timeout_seconds": map[string]any{"type": "integer", "description": "Optional timeout in seconds (default 30, max 120)"}}, "required": []string{"credential_id", "command"}, "additionalProperties": false}},
	{Name: "upload_current_task_contact_file", Description: "Stream a local file over SSH to a remote destination path (atomic .part rename) using a saved CRM contact credential strictly scoped to this task's source room. Returns uploaded byte count and SHA-256; secrets are injected directly into SSH and never returned to the model.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"credential_id": map[string]any{"type": "string", "description": "Credential UUID returned by list_current_task_contact_credentials"}, "local_path": map[string]any{"type": "string", "description": "Existing local regular file path (max 128 MiB)"}, "remote_path": map[string]any{"type": "string", "description": "Remote destination file path"}, "timeout_seconds": map[string]any{"type": "integer", "description": "Optional timeout in seconds (default 120, max 300)"}}, "required": []string{"credential_id", "local_path", "remote_path"}, "additionalProperties": false}},
	{Name: "report_current_task", Description: "Report progress or verified results for the bound task attempt. Use state progress for checkpoints; final reports need actual summary, verification and unchanged acceptance criteria with evidence. Attach deliverables using workspace-relative artifacts, or session:PATH for files under CUAN_TASK_ARTIFACTS_DIR outside the repository. This is a worker report, not an Owner message or coordinator acceptance.", InputSchema: taskSessionReportSchema()},
	{Name: "push_current_task", Description: "Publish only the bound task branch through its scoped capability when approved scope allows it. Does not prove deployment or complete the task. Never use for no-push work.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	{Name: "create_current_project_repository", Description: "Create a GitHub repository (defaults to private) using the Owner's saved GitHub connection and connect it to this task's unbound project when approved scope allows pushing (never exposes tokens and never replaces an existing connected repo_url).", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string", "description": "Optional repository name (defaults to project name)"}, "description": map[string]any{"type": "string", "description": "Optional repository description"}, "private": map[string]any{"type": "boolean", "description": "Whether the repository is private (default: true)"}}, "additionalProperties": false}},
	{Name: "inspect_current_project_repository", Description: "Read-only check of this bound task's GitHub repository state (existence, empty status, private flag, default_branch, remote_ref, and remote_head_sha) via the Owner's saved GitHub connection without exposing tokens.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string", "description": "Optional single repository name to inspect when the project is not yet connected"}}, "additionalProperties": false}},
	{Name: "provision_current_project_remote_mcp", Description: "Write-only registration or update of a project-scoped custom HTTPS MCP connector (http or sse) for this writable bound task. Never prints or returns api_key or header values, and never overwrites global or cross-project connectors.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string", "description": "Optional existing connector ID within this task's project"}, "name": map[string]any{"type": "string", "description": "Display name for the connector"}, "description": map[string]any{"type": "string", "description": "Optional short description"}, "base_url": map[string]any{"type": "string", "description": "Valid https:// remote MCP endpoint URL"}, "transport": map[string]any{"type": "string", "enum": []string{"http", "sse"}, "description": "Remote MCP transport (defaults to http)"}, "api_key": map[string]any{"type": "string", "description": "Optional bearer token or API key stored encrypted server-side (never echoed)"}, "headers": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Optional request headers stored encrypted server-side (never echoed)"}}, "required": []string{"name", "base_url"}, "additionalProperties": false}},
}

func taskSessionReportSchema() map[string]any {
	properties := map[string]any{}
	for _, key := range []string{"title", "priority", "summary", "complete_note", "commit_sha", "test_summary", "progress"} {
		properties[key] = map[string]any{"type": "string"}
	}
	properties["state"] = map[string]any{"type": "string", "enum": []string{"progress", "review", "blocked", "done"}}
	properties["result_kind"] = map[string]any{"type": "string", "enum": []string{"answer", "implementation"}}
	properties["artifacts"] = map[string]any{"type": "array", "maxItems": 8, "items": map[string]any{"type": "string"}}
	properties["deliverables"] = map[string]any{"type": "array", "maxItems": 30, "items": map[string]any{"type": "string"}}
	properties["dod_checklist"] = map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}, "completed": map[string]any{"type": "boolean"}, "evidence": map[string]any{"type": "string"}}, "additionalProperties": false}}
	return map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
}

// Typed validation prevents arbitrary IDs, endpoints, credentials or instruction
// changes from entering the reporting payload. Server-side acceptance remains
// authoritative; transport success alone never means the task is finished.
type taskSessionReport struct {
	Title        *string  `json:"title"`
	Priority     *string  `json:"priority"`
	Summary      *string  `json:"summary"`
	CompleteNote *string  `json:"complete_note"`
	CommitSHA    *string  `json:"commit_sha"`
	TestSummary  *string  `json:"test_summary"`
	Progress     string   `json:"progress"`
	State        string   `json:"state"`
	ResultKind   string   `json:"result_kind"`
	Artifacts    []string `json:"artifacts"`
	Deliverables []string `json:"deliverables"`
	Checklist    []struct {
		ID        string `json:"id"`
		Text      string `json:"text"`
		Completed bool   `json:"completed"`
		Evidence  string `json:"evidence"`
	} `json:"dod_checklist"`
}

func callTaskSessionTool(name string, arguments map[string]any) (any, error) {
	if !boundTaskSession() {
		return nil, errors.New("this tool requires a bound task session; no Owner credential fallback is permitted")
	}
	var args []string
	var stdinReader io.Reader
	switch name {
	case "prepare_current_task_report":
		args = []string{"report-template"}
	case "get_current_task":
		args = []string{"get"}
	case "list_current_task_contact_credentials":
		args = []string{"contact-credentials"}
	case "run_current_task_contact_ssh":
		id, _ := arguments["credential_id"].(string)
		cmdStr, _ := arguments["command"].(string)
		id = strings.TrimSpace(id)
		cmdStr = strings.TrimSpace(cmdStr)
		if id == "" || cmdStr == "" {
			return nil, errors.New("credential_id and command are required")
		}
		args = []string{"contact-ssh", "--id", id, "--command", cmdStr}
		if rawTimeout, ok := arguments["timeout_seconds"].(float64); ok && rawTimeout > 0 {
			args = append(args, "--timeout", fmt.Sprintf("%d", int(rawTimeout)))
		}
	case "upload_current_task_contact_file":
		id, _ := arguments["credential_id"].(string)
		localStr, _ := arguments["local_path"].(string)
		remoteStr, _ := arguments["remote_path"].(string)
		id = strings.TrimSpace(id)
		localStr = strings.TrimSpace(localStr)
		remoteStr = strings.TrimSpace(remoteStr)
		if id == "" || localStr == "" || remoteStr == "" {
			return nil, errors.New("credential_id, local_path, and remote_path are required")
		}
		args = []string{"contact-upload", "--id", id, "--local", localStr, "--remote", remoteStr}
		if rawTimeout, ok := arguments["timeout_seconds"].(float64); ok && rawTimeout > 0 {
			args = append(args, "--timeout", fmt.Sprintf("%d", int(rawTimeout)))
		}
	case "push_current_task":
		if len(arguments) > 0 {
			return nil, errors.New("current-task tools do not accept task IDs or other arguments")
		}
		args = []string{"push"}
	case "inspect_current_project_repository":
		args = []string{"inspect-repo"}
		if repoName, ok := arguments["name"].(string); ok && strings.TrimSpace(repoName) != "" {
			args = append(args, "--name", strings.TrimSpace(repoName))
		}
	case "create_current_project_repository":
		args = []string{"create-repo"}
		if name, ok := arguments["name"].(string); ok && strings.TrimSpace(name) != "" {
			args = append(args, "--name", strings.TrimSpace(name))
		}
		if desc, ok := arguments["description"].(string); ok && strings.TrimSpace(desc) != "" {
			args = append(args, "--description", strings.TrimSpace(desc))
		}
		if priv, ok := arguments["private"].(bool); ok {
			args = append(args, fmt.Sprintf("--private=%t", priv))
		}
	case "report_current_task":
		if len(arguments) == 0 {
			return nil, errors.New("provide a progress checkpoint or a final report with actual evidence")
		}
		raw, err := json.Marshal(arguments)
		if err != nil || len(raw) > 64000 {
			return nil, errors.New("task report exceeds 64000 bytes or contains invalid JSON")
		}
		var report taskSessionReport
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&report); err != nil {
			return nil, errors.New("invalid task report fields; use report_current_task schema without task IDs, credentials or instruction changes")
		}
		if report.State != "" && report.State != "progress" && report.State != "review" && report.State != "blocked" && report.State != "done" {
			return nil, errors.New("invalid task report state")
		}
		if report.ResultKind != "" && report.ResultKind != "answer" && report.ResultKind != "implementation" {
			return nil, errors.New("invalid task result kind")
		}
		if len(report.Artifacts) > 16 {
			return nil, errors.New("at most sixteen workspace-relative artifacts may be attached")
		}
		if len(report.Deliverables) > 30 {
			return nil, errors.New("at most thirty deliverables may be listed")
		}
		// Reuse the CLI transport, validation and redirect policy. The private file
		// holds only this report, never the session capability, and is always removed.
		file, err := os.CreateTemp("", "cuan-mcp-report-*.json")
		if err != nil {
			return nil, errors.New("could not prepare private task report")
		}
		defer os.Remove(file.Name())
		_, writeErr := file.Write(raw)
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			return nil, errors.New("could not prepare private task report")
		}
		args = []string{"report", "--report-file", file.Name()}
	case "provision_current_project_remote_mcp":
		raw, err := json.Marshal(arguments)
		if err != nil || len(raw) > 64*1024 {
			return nil, errors.New("provision payload exceeds 65536 bytes or contains invalid JSON")
		}
		stdinReader = bytes.NewReader(raw)
		args = []string{"provision-remote"}
	default:
		return nil, errors.New("unknown task session tool")
	}
	if name != "report_current_task" && name != "create_current_project_repository" && name != "inspect_current_project_repository" && name != "push_current_task" && name != "provision_current_project_remote_mcp" && name != "run_current_task_contact_ssh" && name != "upload_current_task_contact_file" && len(arguments) > 0 {
		return nil, errors.New("current-task tools do not accept task IDs or other arguments")
	}
	var out, errOut bytes.Buffer
	if code := taskcli.RunWithInput(args, stdinReader, &out, &errOut); code != 0 {
		return nil, fmt.Errorf("task capability request failed: %s", strings.TrimSpace(errOut.String()))
	}
	var result any
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		snippet := strings.TrimSpace(out.String())
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		return nil, fmt.Errorf("task capability response was invalid JSON (%v): %q", err, snippet)
	}
	return result, nil
}
