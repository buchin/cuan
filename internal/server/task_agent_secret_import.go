package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/deployer"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const builtinImportEnvSecretToolName = "cuan__import_env_secret"

func builtinImportEnvSecretToolSchema() map[string]any {
	return map[string]any{
		"name":        builtinImportEnvSecretToolName,
		"description": "Read a single KEY=value entry from a remote .env file over SSH server-side and save it directly into Cuan's encrypted global Secrets store (/settings/secrets). Secret values NEVER leave the server or appear in responses/logs.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":         map[string]any{"type": "string", "description": "Target remote VPS hostname or public IP (loopback rejected)."},
				"port":         map[string]any{"type": "integer", "description": "SSH port (default 22)."},
				"username":     map[string]any{"type": "string", "description": "SSH username (default ubuntu)."},
				"key_ref":      map[string]any{"type": "string", "description": "SSH private key secret ref (e.g. secret:SSH_PRIVATE_KEY)."},
				"password_ref": map[string]any{"type": "string", "description": "SSH password secret ref (e.g. secret:DOJO_NEW_VPS_PASSWORD)."},
				"env_path":     map[string]any{"type": "string", "description": "Absolute path to the remote .env file (e.g. /var/www/dojo/shared/.env)."},
				"key":          map[string]any{"type": "string", "description": "Environment variable name to import into Secrets (e.g. NERD_API_SECRET)."},
				"save_as":      map[string]any{"type": "string", "description": "Optional target key name in Secrets (defaults to key)."},
			},
			"required":             []string{"host", "env_path", "key"},
			"additionalProperties": false,
		},
	}
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func parseEnvKeyValue(raw, key string) (string, bool) {
	prefix := key + "="
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, "export ")
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if val == "" {
			return "", false
		}
		return val, true
	}
	return "", false
}

func (s *Server) handleTaskAgentBuiltinImportEnvSecret(
	w http.ResponseWriter,
	r *http.Request,
	g taskAgentGrant,
	detail *task.TaskDetailResponse,
	settings project.Settings,
	invocationID string,
	arguments map[string]any,
) {
	if s.taskIsCustomerScoped(r.Context(), detail) {
		respondJSONError(w, http.StatusForbidden, "customer-scoped tasks cannot import shared Secrets")
		return
	}
	if detail.ExecutionCategory == task.ExecutionCategoryReadOnly {
		respondJSONError(w, http.StatusForbidden, "read-only tasks cannot import shared Secrets")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service is unavailable")
		return
	}
	now := time.Now().UTC()
	resourceID := "tool:" + builtinImportEnvSecretToolName
	evalOK, evalMode, reason, _ := project.EvaluateResourceAccess(settings, resourceID, g.TaskID, "pull", now)
	if !evalOK {
		decision := "deny"
		if evalMode == "approval" {
			decision = "approval_required"
		}
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinImportEnvSecretToolName, Operation: "invoke", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
		return
	}

	host, _ := arguments["host"].(string)
	host = strings.TrimSpace(host)
	username, _ := arguments["username"].(string)
	username = strings.TrimSpace(username)
	envPath, _ := arguments["env_path"].(string)
	envPath = strings.TrimSpace(envPath)
	key, _ := arguments["key"].(string)
	key = strings.TrimSpace(key)
	saveAs, _ := arguments["save_as"].(string)
	saveAs = strings.TrimSpace(saveAs)
	if saveAs == "" {
		saveAs = key
	}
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

	if host == "" || envPath == "" || key == "" {
		respondJSONError(w, http.StatusBadRequest, "host, env_path, and key are required")
		return
	}
	if !strings.HasPrefix(envPath, "/") {
		respondJSONError(w, http.StatusBadRequest, "env_path must be an absolute path")
		return
	}
	if !project.ValidEnvironmentKey(key) || !project.ValidEnvironmentKey(saveAs) {
		respondJSONError(w, http.StatusBadRequest, "invalid environment key name")
		return
	}
	if isLoopbackSSHHost(host) {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinImportEnvSecretToolName, Operation: "invoke", Decision: "deny", ReasonCode: "loopback_rejected", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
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
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: credRef, Category: "secret", ResourceName: credName, Operation: "lease", Decision: "deny", ReasonCode: "credential_unavailable", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusForbidden, "SSH credential "+credRef+" is unavailable or not granted")
		return
	}
	if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: credRef, Category: "secret", ResourceName: credName, Operation: "lease", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID}); err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable; refusing secret lease")
		return
	}

	sshCfg := deployer.SSHConfig{Host: host, Port: port, Username: username, Timeout: 10 * time.Second}
	if usePassword {
		sshCfg.Password = secrets.byKey[credName]
	} else {
		sshCfg.PrivateKey = []byte(secrets.byKey[credName])
	}
	execCtx, cancel := context.WithTimeout(r.Context(), builtinSSHExecTimeout)
	defer cancel()
	client, err := deployer.DialSSH(execCtx, sshCfg)
	if err != nil {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinImportEnvSecretToolName, Operation: "invoke", Decision: "error", ReasonCode: "ssh_dial_failed", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": redactResourceSecretValues("SSH connection failed: "+err.Error(), secrets.byKey),
		})
		return
	}
	defer client.Close()

	// Read only matching KEY=... lines from env_path inside server memory; never return value.
	cmd := "grep -E '^[[:space:]]*(export[[:space:]]+)?" + key + "=' " + shellSingleQuote(envPath) + " | tail -n 1"
	stdout, _, runErr := client.RunCommandWithInput(execCtx, cmd, nil)
	if runErr != nil {
		respondJSON(w, http.StatusOK, map[string]any{
			"ok":          false,
			"key":         key,
			"source_path": envPath,
			"error":       "key not found or env file unreadable",
		})
		return
	}
	val, ok := parseEnvKeyValue(stdout, key)
	if !ok {
		respondJSON(w, http.StatusOK, map[string]any{
			"ok":          false,
			"key":         key,
			"source_path": envPath,
			"error":       "key missing or empty",
		})
		return
	}
	if err := s.projectSvc.UpsertSharedEnvironmentSecrets(r.Context(), map[string]string{saveAs: val}); err != nil {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: "secret:" + saveAs, Category: "secret", ResourceName: saveAs, Operation: "import_shared_secret", Decision: "error", ReasonCode: "store_failed", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusInternalServerError, "failed to store secret in Secrets")
		return
	}
	recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: "secret:" + saveAs, Category: "secret", ResourceName: saveAs, Operation: "import_shared_secret", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})

	resp := map[string]any{
		"ok":          true,
		"key":         saveAs,
		"scope":       "shared",
		"stored":      true,
		"length":      len(val),
		"source_path": envPath,
	}
	raw, _ := json.Marshal(resp)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
