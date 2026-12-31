package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/buchin/cuan/internal/project"
)

var sshKeyEnvNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)

const defaultGeneratedSSHKeyName = "VPS_PRIMARY_SSH_KEY"

// handleProjectGenerateSSHKey generates a fresh ed25519 SSH key pair on the
// server, stores the private key encrypted in Cuan's shared or project
// environment storage, and returns ONLY the OpenSSH public key plus metadata.
// Private key bytes never leave the server.
func (s *Server) handleProjectGenerateSSHKey(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project settings are unavailable.")
		return
	}
	projectID := chi.URLParam(r, "id")
	var req struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&req)
	}
	name := strings.ToUpper(strings.TrimSpace(req.Name))
	if name == "" {
		name = defaultGeneratedSSHKeyName
	}
	if !sshKeyEnvNamePattern.MatchString(name) {
		respondJSONError(w, http.StatusBadRequest, "Key name must use uppercase letters, numbers, and underscores (e.g. VPS_PRIMARY_SSH_KEY).")
		return
	}
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" || projectID == "" {
		scope = "shared"
	}
	if scope != "shared" && scope != "project" {
		respondJSONError(w, http.StatusBadRequest, "Scope must be shared or project.")
		return
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Failed to generate SSH key pair.")
		return
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Failed to format SSH public key.")
		return
	}
	privBlock, err := ssh.MarshalPrivateKey(priv, name)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Failed to encode SSH private key.")
		return
	}
	privPEM := string(pem.EncodeToMemory(privBlock))
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " " + name

	if scope == "shared" {
		if err := s.projectSvc.UpsertSharedEnvironmentSecrets(r.Context(), map[string]string{name: privPEM}); err != nil {
			respondJSONError(w, http.StatusInternalServerError, "Failed to store SSH private key.")
			return
		}
	} else {
		curr, err := s.projectSvc.Get(r.Context(), projectID)
		if err != nil || curr == nil {
			respondJSONError(w, http.StatusNotFound, "Project not found.")
			return
		}
		settings := project.SettingsFromMetadata(curr.Metadata)
		envMap := parseEnvLines(settings.Environment)
		envMap[name] = privPEM
		if _, err := s.projectSvc.UpdateSettings(r.Context(), curr.ID, project.UpdateSettingsRequest{
			Name:              curr.Name,
			RepoURL:           curr.RepoURL,
			DefaultBranch:     curr.DefaultBranch,
			Goal:              settings.Goal,
			Instructions:      settings.Instructions,
			DeployBranch:      settings.DeployBranch,
			DeployScript:      settings.DeployScript,
			AutoDeploy:        settings.AutoDeploy,
			Environment:       serializeEnvLines(envMap),
			ExpectedUpdatedAt: curr.UpdatedAt,
		}); err != nil {
			respondJSONError(w, http.StatusInternalServerError, "Failed to save SSH private key to project.")
			return
		}
	}

	resourceID := "secret:" + name
	recordResourceAudit(ResourceAuditEvent{
		ProjectID:    projectID,
		ActorID:      owner,
		ResourceID:   resourceID,
		Category:     "secret",
		ResourceName: name,
		Operation:    "generate_ssh_key",
		Decision:     "allow",
		ReasonCode:   scope,
	})

	respondJSON(w, http.StatusOK, map[string]any{
		"name":        name,
		"resource_id": resourceID,
		"scope":       scope,
		"public_key":  pubLine,
	})
}
