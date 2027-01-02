// Package taskcli implements the task-bound agent tool built into cuan-server.
package taskcli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Capability struct {
	API          string `json:"api"`
	Token        string `json:"token"`
	TaskID       string `json:"task_id"`
	AttemptID    string `json:"attempt_id"`
	ArtifactsDir string `json:"artifacts_dir,omitempty"`
	ReportFile   string `json:"report_file,omitempty"`
}

type provisionRemotePayload struct {
	ID          string            `json:"id,omitempty"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	BaseURL     string            `json:"base_url"`
	Transport   string            `json:"transport,omitempty"`
	APIKey      string            `json:"api_key,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

func redactSecrets(raw []byte, secrets []string) []byte {
	out := raw
	for _, s := range secrets {
		if s == "" {
			continue
		}
		out = bytes.ReplaceAll(out, []byte(s), []byte("[REDACTED]"))
	}
	return out
}

func Run(args []string, out, errOut io.Writer) int {
	return RunWithInput(args, os.Stdin, out, errOut)
}

func RunWithInput(args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 1 && args[0] == "stop-hook" {
		return runStopHook(in, out)
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, "Usage: cuan-server task get | attachment --output FILE <attachment-id> | archive --owner OWNER --repo REPO [--format tarball|zipball] [--ref REF] --output FILE | report-template | push | provision-remote | env-import --key KEY [--file FILE] | report [--title TEXT] [--priority low|normal|high|urgent] [--summary TEXT] [--deliverable TEXT ...] [--complete-note TEXT] [--progress TEXT] [--state progress|review|blocked|done] [--result-kind answer|implementation] [--report-file FILE] [--dod-item TEXT --dod-evidence TEXT ...] [--artifact RELATIVE_PATH ...]\nUses CUAN_TASK_CAPABILITY_FILE or CUAN_TASK_CAPABILITY_JSON; reports affect only the current task/session. Human instructions cannot be changed. Done requests verified implementation completion; it does not bypass independent review. Review requires summary and verification evidence; workflow changes after process exit.")
		fmt.Fprintln(out, `Optional --report-file JSON example:
{"state":"review","summary":"Actual result","deliverables":["optional concrete output item requested by user"],"complete_note":"Verification and limitations","dod_checklist":[{"text":"Verified requirement","completed":true,"evidence":"Observed output or check result"}],"commit_sha":"optional commit","test_summary":"Actual checks"}
Use task report-template for current criterion IDs/text/order, or task get when more task context is needed. If the task has saved criteria, review/done require every original criterion with unchanged ID, text and order and current observed evidence. Use completed:false with a factual gap for unmet criteria, or state blocked for a blocker. Correct rejected reports within the same attempt. Only tasks without a saved checklist may use --state review --summary TEXT --complete-note TEXT alone. Final results require an explicit state; progress checkpoints do not finish the session.`)
		fmt.Fprintln(out, "For read-only verification, write output under CUAN_TASK_ARTIFACTS_DIR and use --artifact session:PATH. Ordinary artifact paths remain relative to WORKSPACE_DIR. Both sources share the eight-file and 25 MB limits.")
		fmt.Fprintln(out, "Use task report-template to print a review JSON template with current original criteria and empty evidence. Fill actual findings before task report --report-file FILE; generating a template does not submit or accept work.")
		return 0
	}
	command := args[0]
	if command != "get" && command != "attachment" && command != "archive" && command != "report" && command != "push" && command != "report-template" && command != "create-repo" && command != "inspect-repo" && command != "provision-remote" && command != "env-import" && command != "contact-credentials" && command != "contact-ssh" && command != "contact-upload" {
		fmt.Fprintln(errOut, "Unknown task command; use task --help")
		return 2
	}
	fs := flag.NewFlagSet("task "+command, flag.ContinueOnError)
	fs.SetOutput(errOut)
	if command == "report-template" {
		fs.Usage = func() {
			fmt.Fprintln(errOut, "Usage: task report-template\nPrint review JSON with current original criteria and empty evidence. Fill actual findings before submitting; this command performs one scoped read and no report mutation.")
		}
	}
	title := fs.String("title", "", "Refined task title")
	priority := fs.String("priority", "", "Task priority")
	summary := fs.String("summary", "", "Work plan or result summary")
	note := fs.String("complete-note", "", "Actual verification evidence or blocker")
	progress := fs.String("progress", "", "Progress checkpoint")
	state := fs.String("state", "", "progress, review, blocked or done")
	kind := fs.String("result-kind", "", "answer for conversation without file changes; implementation otherwise")
	file := fs.String("report-file", "", "Structured JSON report file (never human instructions)")
	repoName := fs.String("name", "", "Repository name for task create-repo (defaults to project name)")
	repoOwner := fs.String("owner", "", "GitHub owner for task inspect-repo metadata reads")
	repoDesc := fs.String("description", "", "Repository description for task create-repo")
	repoPrivate := fs.Bool("private", true, "Create repository as private (for task create-repo)")
	attachmentOutput := fs.String("output", "", "Workspace-relative destination for a task source attachment")
	archiveRepo := fs.String("repo", "", "GitHub repository name for task archive download")
	archiveFormat := fs.String("format", "tarball", "tarball or zipball")
	archiveRef := fs.String("ref", "", "Optional branch, tag or commit")
	envKey := fs.String("key", "", "Project environment key to create")
	envFile := fs.String("file", "", "Read secret value from this file (otherwise stdin)")
	credID := fs.String("id", "", "Contact credential UUID for contact-ssh / contact-upload")
	sshCommand := fs.String("command", "", "Remote SSH command to execute using the injected credential")
	localPath := fs.String("local", "", "Local file path to stream over SSH for contact-upload")
	remotePath := fs.String("remote", "", "Remote destination file path for contact-upload")
	sshTimeout := fs.Int("timeout", 0, "Timeout in seconds for contact-ssh (1–120) or contact-upload (1–300)")
	var artifacts []string
	fs.Func("artifact", "Output file relative to WORKSPACE_DIR, or session:PATH under CUAN_TASK_ARTIFACTS_DIR, to deliver privately in Inbox (repeatable)", func(path string) error { artifacts = append(artifacts, path); return nil })
	var deliverables []string
	fs.Func("deliverable", "Concrete user-requested output item (e.g. published URL, ID, or key answer) to display in Inbox chat (repeatable)", func(item string) error { deliverables = append(deliverables, item); return nil })
	var dodItems, dodEvidence []string
	fs.Func("dod-item", "Original acceptance criterion text, unchanged (repeatable; pair with --dod-evidence)", func(item string) error { dodItems = append(dodItems, item); return nil })
	fs.Func("dod-evidence", "Observed result for the corresponding --dod-item (repeatable)", func(value string) error { dodEvidence = append(dodEvidence, value); return nil })
	if e := fs.Parse(args[1:]); e != nil {
		if e == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if command == "attachment" {
		if fs.NArg() != 1 || strings.TrimSpace(*attachmentOutput) == "" || fs.NFlag() != 1 {
			fmt.Fprintln(errOut, "Usage: task attachment --output <workspace-relative-path> <attachment-id>")
			return 2
		}
	} else if fs.NArg() != 0 {
		fmt.Fprintln(errOut, "Unexpected arguments; use task --help")
		return 2
	}
	if command == "archive" {
		if fs.NArg() != 0 || strings.TrimSpace(*repoOwner) == "" || strings.TrimSpace(*archiveRepo) == "" || strings.TrimSpace(*attachmentOutput) == "" || (*archiveFormat != "tarball" && *archiveFormat != "zipball") {
			fmt.Fprintln(errOut, "Usage: task archive --owner OWNER --repo REPO [--format tarball|zipball] [--ref REF] --output <workspace-relative-path>")
			return 2
		}
	}
	if command == "inspect-repo" && *repoOwner != "" && *repoName == "" {
		fmt.Fprintln(errOut, "task inspect-repo --owner requires --name REPO")
		return 2
	}
	if command == "report-template" && fs.NFlag() != 0 {
		fmt.Fprintln(errOut, "task report-template does not accept report flags; fill the printed JSON with actual findings")
		return 2
	}
	if command == "env-import" {
		invalidFlag := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "key" && f.Name != "file" {
				invalidFlag = true
			}
		})
		if strings.TrimSpace(*envKey) == "" || invalidFlag {
			fmt.Fprintln(errOut, "Usage: task env-import --key KEY [--file FILE]")
			return 2
		}
	}
	if command != "attachment" && command != "archive" && *attachmentOutput != "" {
		fmt.Fprintln(errOut, "--output is only available for task attachment or archive")
		return 2
	}
	if command != "report" && (len(artifacts) > 0 || len(deliverables) > 0) {
		fmt.Fprintln(errOut, "Only task report accepts artifacts or deliverables")
		return 2
	}
	var raw []byte
	if inline := os.Getenv("CUAN_TASK_CAPABILITY_JSON"); inline != "" {
		raw = []byte(inline)
	} else {
		path := os.Getenv("CUAN_TASK_CAPABILITY_FILE")
		info, e := os.Stat(path)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			fmt.Fprintln(errOut, "Task capability is unavailable or not private. Run this tool inside the bound agent session.")
			return 1
		}
		raw, e = os.ReadFile(path)
		if e != nil {
			fmt.Fprintln(errOut, "Cannot read task capability")
			return 1
		}
	}
	var c Capability
	if e := json.Unmarshal(raw, &c); e != nil || c.Token == "" || c.TaskID == "" {
		fmt.Fprintln(errOut, "Invalid task capability")
		return 1
	}
	u, e := url.Parse(c.API)
	if e != nil || !ValidTaskAgentAPIURL(u) {
		fmt.Fprintln(errOut, "Task tool requires a loopback API or an HTTPS task-agent endpoint")
		return 1
	}
	method := "GET"
	var body io.Reader
	secretsToRedact := []string{c.Token}
	if command == "report" {
		method = "POST"
		data := map[string]any{}
		if *file != "" {
			f, e := os.Open(*file)
			if e != nil {
				fmt.Fprintln(errOut, "Cannot read report file")
				return 1
			}
			decoder := json.NewDecoder(io.LimitReader(f, 64001))
			e = decoder.Decode(&data)
			f.Close()
			if e != nil {
				fmt.Fprintln(errOut, "Invalid report JSON")
				return 2
			}
		}
		if data == nil {
			data = map[string]any{}
		}
		values := map[string]*string{"title": title, "priority": priority, "summary": summary, "complete-note": note, "progress": progress, "state": state, "result-kind": kind}
		fs.Visit(func(f *flag.Flag) {
			if v, ok := values[f.Name]; ok {
				data[strings.ReplaceAll(f.Name, "-", "_")] = *v
			}
		})
		if len(dodItems) != len(dodEvidence) {
			fmt.Fprintln(errOut, "Pair each --dod-item with one --dod-evidence, or use --report-file for criteria with IDs")
			return 2
		}
		if len(dodItems) > 0 {
			if data["complete_note"] == nil || data["complete_note"] == "" {
				var sb strings.Builder
				sb.WriteString("### Bukti Verifikasi Definition of Done (DoD)\n")
				for i, itm := range dodItems {
					sb.WriteString("- [x] ")
					sb.WriteString(itm + ": " + dodEvidence[i])
					sb.WriteString("\n")
				}
				data["complete_note"] = sb.String()
			}
			if _, exists := data["dod_checklist"]; !exists {
				var items []map[string]any
				for i, itm := range dodItems {
					items = append(items, map[string]any{
						"text": itm, "evidence": dodEvidence[i],
						"completed": true,
					})
				}
				data["dod_checklist"] = items
			}
		}
		if len(deliverables) > 0 {
			existingDeliverables := []string{}
			if rawList, ok := data["deliverables"].([]any); ok {
				for _, v := range rawList {
					if s, ok := v.(string); ok {
						existingDeliverables = append(existingDeliverables, s)
					}
				}
			}
			data["deliverables"] = append(existingDeliverables, deliverables...)
		}
		if len(artifacts) > 0 {
			data["artifacts"] = artifacts
		}
		encoded, e := json.Marshal(data)
		if e != nil || len(encoded) > 64000 {
			fmt.Fprintln(errOut, "Report too large or invalid")
			return 2
		}
		body = bytes.NewReader(encoded)
	}
	endpoint := c.API
	if command == "push" {
		if fs.NFlag() != 0 {
			fmt.Fprintln(errOut, "task push does not accept report flags")
			return 2
		}
		method = "POST"
		endpoint = strings.TrimRight(endpoint, "/") + "/push"
	} else if command == "contact-credentials" {
		if fs.NFlag() != 0 {
			fmt.Fprintln(errOut, "task contact-credentials does not accept flags")
			return 2
		}
		method = "GET"
		endpoint = strings.TrimRight(endpoint, "/") + "/contact-credentials"
	} else if command == "contact-ssh" {
		return runContactSSHCommand(c, *credID, *sshCommand, *sshTimeout, out, errOut)
	} else if command == "contact-upload" {
		return runContactSSHUpload(c, *credID, *localPath, *remotePath, *sshTimeout, out, errOut)
	} else if command == "inspect-repo" {
		method = "GET"
		if strings.TrimSpace(*repoOwner) != "" {
			endpoint = strings.TrimRight(endpoint, "/") + "/github/repository/" + url.PathEscape(strings.TrimSpace(*repoOwner)) + "/" + url.PathEscape(strings.TrimSpace(*repoName)) + "/metadata"
		} else {
			endpoint = strings.TrimRight(endpoint, "/") + "/github/repository"
			if strings.TrimSpace(*repoName) != "" {
				endpoint += "?name=" + url.QueryEscape(strings.TrimSpace(*repoName))
			}
		}
	} else if command == "create-repo" {
		method = "POST"
		endpoint = strings.TrimRight(endpoint, "/") + "/github/repository"
		payload := map[string]any{"private": *repoPrivate}
		if strings.TrimSpace(*repoName) != "" {
			payload["name"] = strings.TrimSpace(*repoName)
		}
		if strings.TrimSpace(*repoDesc) != "" {
			payload["description"] = strings.TrimSpace(*repoDesc)
		}
		encoded, e := json.Marshal(payload)
		if e != nil {
			fmt.Fprintln(errOut, "Invalid repository payload")
			return 2
		}
		body = bytes.NewReader(encoded)
	} else if command == "provision-remote" {
		if fs.NFlag() != 0 {
			fmt.Fprintln(errOut, "task provision-remote reads JSON from stdin and does not accept flags")
			return 2
		}
		if in == nil {
			fmt.Fprintln(errOut, "task provision-remote requires JSON input on stdin")
			return 2
		}
		rawPayload, readErr := io.ReadAll(io.LimitReader(in, 64*1024+1))
		if readErr != nil || len(bytes.TrimSpace(rawPayload)) == 0 || len(rawPayload) > 64*1024 {
			fmt.Fprintln(errOut, "task provision-remote payload must be non-empty JSON up to 65536 bytes")
			return 2
		}
		var payload provisionRemotePayload
		dec := json.NewDecoder(bytes.NewReader(rawPayload))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&payload); err != nil {
			fmt.Fprintln(errOut, "invalid provision-remote JSON payload")
			return 2
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			fmt.Fprintln(errOut, "invalid provision-remote JSON payload")
			return 2
		}
		payload.ID = strings.TrimSpace(payload.ID)
		payload.Name = strings.TrimSpace(payload.Name)
		payload.Description = strings.TrimSpace(payload.Description)
		payload.BaseURL = strings.TrimSpace(payload.BaseURL)
		payload.Transport = strings.ToLower(strings.TrimSpace(payload.Transport))
		payload.APIKey = strings.TrimSpace(payload.APIKey)
		if payload.APIKey != "" {
			secretsToRedact = append(secretsToRedact, payload.APIKey)
		}
		for _, v := range payload.Headers {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				secretsToRedact = append(secretsToRedact, trimmed)
			}
			if v != "" {
				secretsToRedact = append(secretsToRedact, v)
			}
		}
		if payload.Name == "" {
			fmt.Fprintln(errOut, "name is required")
			return 2
		}
		if payload.Transport != "" && payload.Transport != "http" && payload.Transport != "sse" {
			fmt.Fprintln(errOut, "only http or sse transport is permitted")
			return 2
		}
		parsedBase, parseErr := url.Parse(payload.BaseURL)
		if parseErr != nil || parsedBase.Scheme != "https" || parsedBase.Host == "" {
			fmt.Fprintln(errOut, "base_url must be a valid https:// URL")
			return 2
		}
		encoded, encodeErr := json.Marshal(payload)
		if encodeErr != nil || len(encoded) > 64*1024 {
			fmt.Fprintln(errOut, "invalid provision-remote JSON payload")
			return 2
		}
		method = "POST"
		endpoint = strings.TrimRight(endpoint, "/") + "/apps/provision-remote"
		body = bytes.NewReader(encoded)
	} else if command == "env-import" {
		var secret []byte
		if strings.TrimSpace(*envFile) != "" {
			file, openErr := os.Open(*envFile)
			if openErr != nil {
				fmt.Fprintln(errOut, "Cannot read secret file")
				return 1
			}
			secret, e = io.ReadAll(io.LimitReader(file, 32*1024+1))
			_ = file.Close()
		} else if in != nil {
			secret, e = io.ReadAll(io.LimitReader(in, 32*1024+1))
		}
		if e != nil || len(secret) == 0 || len(secret) > 32*1024 {
			fmt.Fprintln(errOut, "Secret input must be non-empty and no larger than 32768 bytes")
			return 2
		}
		method = "POST"
		endpoint = strings.TrimRight(endpoint, "/") + "/project-environment/import"
		body = bytes.NewReader(secret)
	} else if command == "attachment" {
		method = "GET"
		endpoint = strings.TrimRight(c.API, "/") + "/attachments/" + url.PathEscape(fs.Arg(0))
	} else if command == "archive" {
		method = "GET"
		endpoint = strings.TrimRight(c.API, "/") + "/github/archive/" + url.PathEscape(strings.TrimSpace(*repoOwner)) + "/" + url.PathEscape(strings.TrimSpace(*archiveRepo)) + "?format=" + url.QueryEscape(*archiveFormat)
		if strings.TrimSpace(*archiveRef) != "" {
			endpoint += "&ref=" + url.QueryEscape(strings.TrimSpace(*archiveRef))
		}
	}
	var archiveRootDir, archiveDestination string
	if command == "archive" {
		var ok bool
		archiveRootDir, archiveDestination, ok = resolveAttachmentDestination(*attachmentOutput, os.Getenv("CUAN_TASK_ARTIFACTS_DIR"))
		if !ok {
			fmt.Fprintln(errOut, "Choose a path inside the task workspace or CUAN_TASK_ARTIFACTS_DIR for the archive")
			return 2
		}
	}
	timeout := 10 * time.Second
	if command == "archive" {
		timeout = 10 * time.Minute
	} else if command == "push" || command == "create-repo" || command == "inspect-repo" {
		timeout = 65 * time.Second
	} else if command == "provision-remote" {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, method, endpoint, body)
	if e != nil {
		fmt.Fprintln(errOut, "Invalid task API")
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	if command == "env-import" {
		req.Header.Set("X-Cuan-Environment-Key", strings.TrimSpace(*envKey))
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		fmt.Fprintln(errOut, "Task API unavailable; the report was not confirmed. Retry from this session.")
		return 1
	}
	defer resp.Body.Close()
	if command == "archive" {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			fmt.Fprintf(errOut, "Task API %d: %s\n", resp.StatusCode, redactSecrets(bytes.TrimSpace(data), secretsToRedact))
			return 1
		}
		root, rootErr := os.OpenRoot(archiveRootDir)
		if rootErr != nil {
			fmt.Fprintln(errOut, "Cannot open the archive target directory")
			return 1
		}
		defer root.Close()
		if err := root.MkdirAll(filepath.Dir(archiveDestination), 0700); err != nil {
			fmt.Fprintln(errOut, "Cannot create the archive target directory")
			return 1
		}
		file, err := root.OpenFile(archiveDestination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			fmt.Fprintln(errOut, "Cannot create the archive file")
			return 1
		}
		_, copyErr := io.Copy(file, resp.Body)
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil {
			_ = root.Remove(archiveDestination)
			fmt.Fprintln(errOut, "Could not save the repository archive")
			return 1
		}
		fmt.Fprintln(out, "Repository archive saved")
		return 0
	}
	responseLimit := int64(1024 * 1024)
	if command == "attachment" {
		responseLimit = (10 << 20) + 1
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, responseLimit))
	if e != nil {
		fmt.Fprintln(errOut, "Could not read task response")
		return 1
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if command == "env-import" {
			fmt.Fprintf(errOut, "Task API %d: project environment import was rejected\n", resp.StatusCode)
			return 1
		}
		fmt.Fprintf(errOut, "Task API %d: %s\n", resp.StatusCode, redactSecrets(bytes.TrimSpace(data), secretsToRedact))
		return 1
	}
	if command == "attachment" {
		if int64(len(data)) > 10<<20 {
			fmt.Fprintln(errOut, "Task attachment exceeds the supported download size")
			return 1
		}
		rootDir, destination, ok := resolveAttachmentDestination(*attachmentOutput, os.Getenv("CUAN_TASK_ARTIFACTS_DIR"))
		if !ok {
			fmt.Fprintln(errOut, "Choose a path inside the task workspace or CUAN_TASK_ARTIFACTS_DIR for the attachment")
			return 2
		}
		root, rootErr := os.OpenRoot(rootDir)
		if rootErr != nil {
			fmt.Fprintln(errOut, "Cannot open the attachment target directory")
			return 1
		}
		defer root.Close()
		file, openErr := root.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr != nil {
			fmt.Fprintln(errOut, "Cannot save task attachment; choose a new file path")
			return 1
		}
		if n, writeErr := file.Write(data); writeErr != nil || n != len(data) {
			file.Close()
			_ = root.Remove(destination)
			fmt.Fprintln(errOut, "Could not save task attachment")
			return 1
		}
		if closeErr := file.Close(); closeErr != nil {
			_ = root.Remove(destination)
			fmt.Fprintln(errOut, "Could not finish saving task attachment")
			return 1
		}
		fmt.Fprintf(out, "Saved task attachment to %s\n", destination)
		return 0
	}
	if command == "report-template" {
		data, e = PrepareReportTemplate(data, c)
		if e != nil {
			fmt.Fprintln(errOut, e.Error())
			return 1
		}
	}
	if command == "provision-remote" {
		data = redactSecrets(data, secretsToRedact)
	}
	if command == "env-import" {
		var result struct {
			Key             string `json:"key"`
			Status          string `json:"status"`
			StoredAt        string `json:"stored_at"`
			RedactedPreview string `json:"redacted_preview"`
		}
		if json.Unmarshal(data, &result) != nil || result.Key != *envKey || result.Status != "stored" || result.RedactedPreview != "••••" {
			fmt.Fprintln(errOut, "Task API returned invalid project environment metadata")
			return 1
		}
		if _, parseErr := time.Parse(time.RFC3339Nano, result.StoredAt); parseErr != nil {
			fmt.Fprintln(errOut, "Task API returned invalid project environment metadata")
			return 1
		}
		data, _ = json.Marshal(result)
	}
	_, e = out.Write(data)
	if e != nil {
		return 1
	}
	fmt.Fprintln(out)
	return 0
}

// resolveAttachmentDestination restricts downloaded task attachments to either
// the task workspace (.) or CUAN_TASK_ARTIFACTS_DIR so read-only reviewers can
// inspect screenshots without dirtying the checked-out repository.
func resolveAttachmentDestination(raw, artifactsDir string) (rootDir, relPath string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "session:") {
		dir := strings.TrimSpace(artifactsDir)
		rel := filepath.Clean(strings.TrimSpace(strings.TrimPrefix(trimmed, "session:")))
		if dir == "" || rel == "" || rel == "." || !filepath.IsLocal(rel) {
			return "", "", false
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return "", "", false
		}
		return absDir, rel, true
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "" || cleaned == "." {
		return "", "", false
	}
	if filepath.IsLocal(cleaned) {
		return ".", cleaned, true
	}
	if dir := strings.TrimSpace(artifactsDir); dir != "" {
		absDir, err1 := filepath.Abs(dir)
		absTarget, err2 := filepath.Abs(cleaned)
		if err1 == nil && err2 == nil {
			if rel, err := filepath.Rel(absDir, absTarget); err == nil && rel != "." && filepath.IsLocal(rel) {
				return absDir, rel, true
			}
		}
	}
	return "", "", false
}

// ValidTaskAgentAPIURL accepts the local API and HTTPS task-agent endpoints.
func ValidTaskAgentAPIURL(u *url.URL) bool {
	if u == nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Scheme == "http" {
		return u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	}
	return u.Scheme == "https" && strings.HasPrefix(u.EscapedPath(), "/api/v1/task-agent/")
}
