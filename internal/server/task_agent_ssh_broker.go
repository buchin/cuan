package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/deployer"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const (
	builtinSSHExecToolName  = "cuan__ssh_exec"
	builtinSSHExecMaxOutput = 32 * 1024
	builtinSSHExecMaxCmdLen = 4096
	builtinSSHExecTimeout   = 30 * time.Second
)

func builtinSSHExecToolSchema() map[string]any {
	return map[string]any{
		"name":        builtinSSHExecToolName,
		"description": "Execute a bounded SSH command on a remote VPS using a server-side leased SSH private key (key_ref) or password (password_ref); credential bytes never leave the server, output is redacted, and calls are audited.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":         map[string]any{"type": "string", "description": "Target remote VPS hostname or public IP (loopback rejected)."},
				"port":         map[string]any{"type": "integer", "description": "SSH port (default 22)."},
				"username":     map[string]any{"type": "string", "description": "SSH username (default ubuntu)."},
				"command":      map[string]any{"type": "string", "description": "Shell command to run (max 4096 chars)."},
				"key_ref":          map[string]any{"type": "string", "description": "Resource ID of the SSH private key credential (default secret:SSH_PRIVATE_KEY when password_ref is omitted)."},
				"password_ref":     map[string]any{"type": "string", "description": "Resource ID of the SSH password credential (e.g. secret:NEW_VPS_PASSWORD), leased server-side only."},
				"stdin_secret_ref": map[string]any{"type": "string", "description": "Optional secret ref (e.g. secret:NERD_API_SECRET) piped directly to SSH stdin server-side without ever exposing its value to the model or logs."},
			},
			"required":             []string{"host", "command"},
			"additionalProperties": false,
		},
	}
}

func isLoopbackSSHHost(host string) bool {
	h := strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(h, "localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func truncateSSHOutput(s string) string {
	if len(s) <= builtinSSHExecMaxOutput {
		return s
	}
	return s[:builtinSSHExecMaxOutput] + "\n...[truncated]"
}

func (s *Server) handleTaskAgentBuiltinSSHExec(
	w http.ResponseWriter,
	r *http.Request,
	g taskAgentGrant,
	detail *task.TaskDetailResponse,
	settings project.Settings,
	invocationID string,
	arguments map[string]any,
) {
	now := time.Now().UTC()
	resourceID := "tool:" + builtinSSHExecToolName
	evalOK, evalMode, reason, _ := project.EvaluateResourceAccess(settings, resourceID, g.TaskID, "pull", now)
	if !evalOK {
		decision := "deny"
		if evalMode == "approval" {
			decision = "approval_required"
		}
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinSSHExecToolName, Operation: "invoke", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
		return
	}

	host, _ := arguments["host"].(string)
	host = strings.TrimSpace(host)
	command, _ := arguments["command"].(string)
	command = strings.TrimSpace(command)
	username, _ := arguments["username"].(string)
	username = strings.TrimSpace(username)
	keyRef, _ := arguments["key_ref"].(string)
	keyRef = strings.TrimSpace(keyRef)
	passwordRef, _ := arguments["password_ref"].(string)
	passwordRef = strings.TrimSpace(passwordRef)
	if keyRef == "" && passwordRef == "" {
		keyRef = "secret:SSH_PRIVATE_KEY"
	}
	port := deployer.DefaultSSHPort
	if rawPort, ok := arguments["port"].(float64); ok && int(rawPort) > 0 && int(rawPort) <= 65535 {
		port = int(rawPort)
	}

	if host == "" || command == "" {
		respondJSONError(w, http.StatusBadRequest, "host and command are required")
		return
	}
	if len(command) > builtinSSHExecMaxCmdLen {
		respondJSONError(w, http.StatusBadRequest, "command exceeds maximum length")
		return
	}
	if isLoopbackSSHHost(host) {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinSSHExecToolName, Operation: "invoke", Decision: "deny", ReasonCode: "loopback_rejected", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusForbidden, "loopback SSH targets are not allowed")
		return
	}
	credRef := keyRef
	usePassword := false
	if passwordRef != "" && (keyRef == "" || keyRef == "secret:SSH_PRIVATE_KEY") {
		credRef = passwordRef
		usePassword = true
	}
	if !strings.HasPrefix(credRef, "secret:") {
		respondJSONError(w, http.StatusBadRequest, "key_ref and password_ref must reference a secret: resource")
		return
	}

	secrets := &taskResourceSecretLeases{byKey: map[string]string{}, byMarker: map[string]string{}}
	credName := strings.TrimPrefix(credRef, "secret:")
	if _, err := s.resolveResourceSecretReferences(r.Context(), settings, detail.ProjectID, g.TaskID, map[string]any{"cred": map[string]any{"$cuan_secret": credRef}}, secrets); err != nil || secrets.byKey[credName] == "" {
		reasonCode := "credential_unavailable"
		if err != nil {
			reasonCode = err.Error()
		}
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: credRef, Category: "secret", ResourceName: credName, Operation: "lease", Decision: "deny", ReasonCode: reasonCode, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusForbidden, "SSH credential "+credRef+" is unavailable or not granted")
		return
	}
	if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: credRef, Category: "secret", ResourceName: credName, Operation: "lease", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID}); err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable; refusing secret lease")
		return
	}

	sshCfg := deployer.SSHConfig{
		Host:     host,
		Port:     port,
		Username: username,
		Timeout:  10 * time.Second,
	}
	if usePassword {
		sshCfg.Password = secrets.byKey[credName]
	} else {
		sshCfg.PrivateKey = []byte(secrets.byKey[credName])
	}
	execCtx, cancel := context.WithTimeout(r.Context(), builtinSSHExecTimeout)
	defer cancel()
	client, err := deployer.DialSSH(execCtx, sshCfg)
	if err != nil {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinSSHExecToolName, Operation: "invoke", Decision: "error", ReasonCode: "ssh_dial_failed", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		// Return 200 with structured ok=false instead of HTTP 502 so reverse proxies
		// (e.g. Cloudflare) never mask the real SSH error as origin_bad_gateway.
		respondJSON(w, http.StatusOK, map[string]any{
			"host":  host,
			"ok":    false,
			"error": redactResourceSecretValues("SSH connection failed: "+err.Error(), secrets.byKey),
		})
		return
	}
	defer client.Close()

	var stdinReader io.Reader
	if stdinRef, _ := arguments["stdin_secret_ref"].(string); strings.TrimSpace(stdinRef) != "" {
		stdinRef = strings.TrimSpace(stdinRef)
		if !strings.HasPrefix(stdinRef, "secret:") {
			respondJSONError(w, http.StatusBadRequest, "stdin_secret_ref must reference a secret: resource")
			return
		}
		stdinName := strings.TrimPrefix(stdinRef, "secret:")
		if _, err := s.resolveResourceSecretReferences(r.Context(), settings, detail.ProjectID, g.TaskID, map[string]any{"stdin": map[string]any{"$cuan_secret": stdinRef}}, secrets); err != nil || secrets.byKey[stdinName] == "" {
			recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: stdinRef, Category: "secret", ResourceName: stdinName, Operation: "lease", Decision: "deny", ReasonCode: "credential_unavailable", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
			respondJSONError(w, http.StatusForbidden, "stdin secret "+stdinRef+" is unavailable or not granted")
			return
		}
		stdinReader = bytes.NewReader([]byte(secrets.byKey[stdinName] + "\n"))
	}

	stdout, stderr, runErr := client.RunCommandWithInput(execCtx, command, stdinReader)
	stdout = redactResourceSecretValues(truncateSSHOutput(stdout), secrets.byKey)
	stderr = redactResourceSecretValues(truncateSSHOutput(stderr), secrets.byKey)
	decision := "allow"
	errMsg := ""
	if runErr != nil {
		decision = "error"
		errMsg = redactResourceSecretValues(runErr.Error(), secrets.byKey)
	}
	recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinSSHExecToolName, Operation: "invoke", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})

	resp := map[string]any{
		"host":   host,
		"stdout": stdout,
		"stderr": stderr,
		"ok":     runErr == nil,
	}
	if errMsg != "" {
		resp["error"] = errMsg
	}
	raw, _ := json.Marshal(resp)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
