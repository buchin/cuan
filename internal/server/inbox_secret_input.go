package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/project"
	"github.com/go-chi/chi/v5"
)

const (
	secretInputMarker   = "```cuan-secret\n"
	secretReceiptMarker = "```cuan-secret-receipt\n"
)

// InboxSecretInputField describes one field inside a multi-field chat input form.
type InboxSecretInputField struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Secret      *bool  `json:"secret,omitempty"`   // defaults to true; false renders plain text (e.g. IP, username)
	Required    *bool  `json:"required,omitempty"` // defaults to true
}

func (f InboxSecretInputField) isSecret() bool {
	return f.Secret == nil || *f.Secret
}

func (f InboxSecretInputField) isRequired() bool {
	return f.Required == nil || *f.Required
}

// InboxSecretInput represents an interactive single- or multi-field input form
// (masked for secrets, plain text for non-secret fields like IP/username)
// rendered inside an assistant chat bubble.
type InboxSecretInput struct {
	Label       string                  `json:"label"`
	Placeholder string                  `json:"placeholder,omitempty"`
	SubmitLabel string                  `json:"submit_label,omitempty"`
	Target      string                  `json:"target,omitempty"` // "mcp_connect", "brain_configure", "project_env", "vault"
	Params      map[string]string       `json:"params,omitempty"`
	Fields      []InboxSecretInputField `json:"fields,omitempty"`
	Submitted   bool                    `json:"submitted,omitempty"`
}

type inboxSecretReceipt struct {
	MessageID string `json:"message_id"`
}

func parseInboxSecretInput(content string) (string, *InboxSecretInput, error) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.LastIndex(trimmed, secretInputMarker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid secret_input action.")
	if !strings.HasSuffix(trimmed, "```") || strings.Count(trimmed, secretInputMarker) != 1 {
		return "", nil, bad
	}
	raw := strings.TrimSpace(trimmed[start+len(secretInputMarker) : len(trimmed)-3])
	if len(raw) > 16000 {
		return "", nil, bad
	}
	var s InboxSecretInput
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&s) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	s.Label = strings.TrimSpace(s.Label)
	if s.Label == "" || len([]rune(s.Label)) > 120 {
		return "", nil, errors.New("Secret input label is required (max 120 characters).")
	}
	s.Placeholder = strings.TrimSpace(s.Placeholder)
	if len([]rune(s.Placeholder)) > 120 {
		return "", nil, errors.New("Secret input placeholder exceeds 120 characters.")
	}
	s.SubmitLabel = strings.TrimSpace(s.SubmitLabel)
	if len([]rune(s.SubmitLabel)) > 40 {
		return "", nil, errors.New("Secret input submit_label exceeds 40 characters.")
	}
	s.Target = strings.ToLower(strings.TrimSpace(s.Target))
	if s.Target == "" {
		s.Target = "vault"
	}
	if len(s.Fields) > 10 {
		return "", nil, errors.New("Secret input supports at most 10 fields.")
	}
	seenFieldNames := make(map[string]bool, len(s.Fields))
	for i := range s.Fields {
		f := &s.Fields[i]
		f.Name = strings.TrimSpace(f.Name)
		f.Label = strings.TrimSpace(f.Label)
		f.Placeholder = strings.TrimSpace(f.Placeholder)
		if f.Name == "" || len([]rune(f.Name)) > 120 || seenFieldNames[f.Name] {
			return "", nil, errors.New("Each secret_input field requires a unique name (max 120 characters).")
		}
		seenFieldNames[f.Name] = true
		if f.Label == "" || len([]rune(f.Label)) > 120 {
			return "", nil, errors.New("Each secret_input field requires a label (max 120 characters).")
		}
		if len([]rune(f.Placeholder)) > 120 {
			return "", nil, errors.New("Secret input field placeholder exceeds 120 characters.")
		}
		if s.Target == "project_env" && !project.ValidEnvironmentKey(f.Name) {
			return "", nil, errors.New("invalid environment variable name")
		}
	}
	switch s.Target {
	case "mcp_connect":
		if len(s.Fields) > 0 {
			return "", nil, errors.New("Multi-field secret_input is not supported for mcp_connect.")
		}
		if strings.TrimSpace(s.Params["url"]) == "" {
			return "", nil, errors.New("params.url is required for mcp_connect secret input.")
		}
	case "brain_configure":
		if len(s.Fields) > 0 {
			return "", nil, errors.New("Multi-field secret_input is not supported for brain_configure.")
		}
		if strings.TrimSpace(s.Params["provider"]) == "" {
			return "", nil, errors.New("params.provider is required for brain_configure secret input.")
		}
	case "project_env":
		if strings.TrimSpace(s.Params["project_id"]) == "" {
			return "", nil, errors.New("params.project_id is required for project_env secret input.")
		}
		if len(s.Fields) == 0 {
			if strings.TrimSpace(s.Params["env_key"]) == "" {
				return "", nil, errors.New("params.env_key or fields is required for project_env secret input.")
			}
			if !project.ValidEnvironmentKey(strings.TrimSpace(s.Params["env_key"])) {
				return "", nil, errors.New("invalid environment variable name")
			}
		}
	case "shared_env":
		// Owner-level encrypted secrets stored in Server Ops project (Single Source of Truth).
	case "vault":
		// General encrypted storage; no required params
	default:
		return "", nil, errors.New("Unsupported secret_input target.")
	}
	return strings.TrimSpace(trimmed[:start]), &s, nil
}

func splitInboxSecretInput(author, content string) (string, *InboxSecretInput) {
	if author != "agent" {
		return content, nil
	}
	clean, secret, err := parseInboxSecretInput(content)
	if err != nil || secret == nil {
		return content, nil
	}
	return clean, secret
}

func splitInboxSecretReceipt(content string) (string, string) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.LastIndex(trimmed, secretReceiptMarker)
	if start < 0 || !strings.HasSuffix(trimmed, "```") || strings.Count(trimmed, secretReceiptMarker) != 1 {
		return content, ""
	}
	raw := strings.TrimSpace(trimmed[start+len(secretReceiptMarker) : len(trimmed)-3])
	var r inboxSecretReceipt
	if json.Unmarshal([]byte(raw), &r) != nil || strings.TrimSpace(r.MessageID) == "" {
		return content, ""
	}
	return strings.TrimSpace(trimmed[:start]), strings.TrimSpace(r.MessageID)
}

type submitInboxSecretRequest struct {
	Value  string            `json:"value,omitempty"`
	Values map[string]string `json:"values,omitempty"`
}

// handleSubmitInboxSecret handles POST /api/v1/chat/conversations/{id}/messages/{messageID}/secret.
// It processes sensitive input directly to its secure target without ever storing or echoing the raw secret in chat history.
func (s *Server) handleSubmitInboxSecret(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}

	convID := strings.TrimSpace(chi.URLParam(r, "id"))
	messageID := strings.TrimSpace(chi.URLParam(r, "messageID"))
	if !db.IsValidUUID(messageID) {
		respondJSONError(w, http.StatusBadRequest, "ID pesan tidak valid")
		return
	}

	resolved := s.resolveConversationContext(r.Context(), convID, "")
	roomID := strings.TrimSpace(resolved.RoomID)
	if roomID == "" {
		roomID = convID
	}
	if s.projectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Penyimpanan percakapan tidak tersedia")
		return
	}

	var req submitInboxSecretRequest
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, "Permintaan tidak valid")
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Format payload JSON tidak valid")
		return
	}
	secretValue := strings.TrimSpace(req.Value)
	rawMsgs, err := s.projectStudioRepo.ListMessagesByRoomID(r.Context(), roomID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal memuat pesan percakapan")
		return
	}

	var targetMsg *db.ProjectMessage
	alreadySubmitted := false
	for i := range rawMsgs {
		m := &rawMsgs[i]
		if m.ID == messageID {
			targetMsg = m
		}
		if _, receiptMsgID := splitInboxSecretReceipt(m.Content); receiptMsgID == messageID {
			alreadySubmitted = true
		}
	}
	if targetMsg == nil {
		respondJSONError(w, http.StatusNotFound, "Pesan tidak ditemukan")
		return
	}

	_, secretInput := splitInboxSecretInput(targetMsg.AuthorType, targetMsg.Content)
	if secretInput == nil {
		respondJSONError(w, http.StatusBadRequest, "Pesan ini tidak memiliki formulir input rahasia")
		return
	}
	if alreadySubmitted {
		respondJSON(w, http.StatusOK, map[string]any{
			"status":    "already_submitted",
			"submitted": true,
		})
		return
	}

	var confirmation string
	var statusCode int
	var processErr error
	if len(secretInput.Fields) > 0 {
		cleaned := make(map[string]string, len(secretInput.Fields))
		for _, f := range secretInput.Fields {
			val := strings.TrimSpace(req.Values[f.Name])
			if val == "" && f.isRequired() {
				respondJSONError(w, http.StatusBadRequest, fmt.Sprintf("Kolom %s tidak boleh kosong", f.Label))
				return
			}
			if val != "" {
				cleaned[f.Name] = val
			}
		}
		if len(cleaned) == 0 {
			respondJSONError(w, http.StatusBadRequest, "Minimal satu kolom harus diisi")
			return
		}
		confirmation, statusCode, processErr = s.processInboxSecretFieldsTarget(r.Context(), roomID, messageID, secretInput, cleaned)
	} else {
		if secretValue == "" {
			respondJSONError(w, http.StatusBadRequest, "Nilai rahasia tidak boleh kosong")
			return
		}
		confirmation, statusCode, processErr = s.processInboxSecretTarget(r.Context(), roomID, messageID, secretInput, secretValue)
	}
	if processErr != nil {
		respondJSONError(w, statusCode, processErr.Error())
		return
	}

	receiptBytes, _ := json.Marshal(inboxSecretReceipt{MessageID: messageID})
	now := time.Now().UTC()
	receiptMsg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "system",
		AuthorID:   "cuan_secret",
		AuthorName: "Cuan",
		Content:    confirmation + "\n" + secretReceiptMarker + string(receiptBytes) + "\n```",
		ReplyToID:  &messageID,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.projectStudioRepo.CreateMessage(r.Context(), receiptMsg); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Kredensial diproses, tetapi gagal mencatat konfirmasi")
		return
	}

	if s.roomEventBroker != nil {
		s.roomEventBroker.Broadcast(roomID, "inbox.updated", nil)
	}
	s.resumeInboxAfterSecretSubmission(r.Context(), roomID, messageID, owner, confirmation)

	respondJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"submitted": true,
		"message":   confirmation,
	})
}

// resumeInboxAfterSecretSubmission wakes the room coordinator once a secret
// form is saved so blocked work continues automatically without forcing the
// Owner to send a manual "lanjut" reply. Never includes any secret value.
func (s *Server) resumeInboxAfterSecretSubmission(ctx context.Context, roomID, messageID, ownerID, confirmation string) {
	if s == nil || s.projectStudioRepo == nil || ownerID == "" || s.isCustomerRoom(ctx, roomID) {
		return
	}
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return
	}
	room, err := s.projectStudioRepo.GetRoomByID(ctx, roomID)
	if err != nil || room == nil {
		return
	}
	agentID := roomAgentID(room.Topic)
	if agentID == "" {
		agentID = db.AgentIDCuan
	}
	resumeText := "Kredensial baru sudah tersimpan. Lanjutkan pekerjaan yang tadi tertahan tanpa meminta ulang nilai rahasia tersebut."
	requestID := delegationMessageID("secret-resume:" + roomID + ":" + messageID)
	now := time.Now().UTC()
	q := db.InboxRequest{
		RoomID:      roomID,
		RequestID:   requestID,
		PayloadHash: fmt.Sprintf("%x", sha256.Sum256([]byte(resumeText))),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		OwnerID:     ownerID,
		AgentID:     agentID,
		State:       "queued",
		CreatedAt:   now,
		Deadline:    now.Add(24 * time.Hour),
	}
	msg := &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     roomID,
		AuthorType: "system",
		AuthorID:   "cuan_secret_resume",
		AuthorName: "Cuan",
		Content:    resumeText,
		ReplyToID:  &messageID,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if _, fresh, err := store.AcceptInboxRequest(ctx, q, msg); err == nil && fresh {
		s.publishInbox(roomID)
		s.kickInboxRoom(roomID)
	}
}

func (s *Server) processInboxSecretFieldsTarget(ctx context.Context, roomID, messageID string, input *InboxSecretInput, values map[string]string) (string, int, error) {
	savedNames := make([]string, 0, len(input.Fields))
	for _, f := range input.Fields {
		if _, ok := values[f.Name]; ok {
			savedNames = append(savedNames, "`"+f.Name+"`")
		}
	}
	switch input.Target {
	case "project_env":
		if s.projectSvc == nil {
			return "", http.StatusServiceUnavailable, errors.New("Project service tidak tersedia")
		}
		projID := strings.TrimSpace(input.Params["project_id"])
		for _, f := range input.Fields {
			if val, ok := values[f.Name]; ok {
				if err := project.ValidateEnvironmentEntry(f.Name, val); err != nil {
					return "", http.StatusBadRequest, err
				}
			}
		}
		curr, err := s.projectSvc.Get(ctx, projID)
		if err != nil || curr == nil {
			return "", http.StatusNotFound, errors.New("Project tidak ditemukan")
		}
		settings := project.SettingsFromMetadata(curr.Metadata)
		envMap := parseEnvLines(settings.Environment)
		for k, v := range values {
			envMap[k] = v
		}
		_, err = s.projectSvc.UpdateSettings(ctx, curr.ID, project.UpdateSettingsRequest{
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
		})
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal menyimpan environment variable: %v", err)
		}
		return fmt.Sprintf("✓ Environment variable %s untuk project **%s** berhasil disimpan dengan aman.", strings.Join(savedNames, ", "), curr.Name), http.StatusOK, nil

	case "shared_env":
		if s.projectSvc == nil {
			return "", http.StatusServiceUnavailable, errors.New("Project service tidak tersedia")
		}
		if err := s.projectSvc.UpsertSharedEnvironmentSecrets(ctx, values); err != nil {
			return "", http.StatusBadRequest, fmt.Errorf("Gagal menyimpan kredensial bersama: %v", err)
		}
		return fmt.Sprintf("✓ Kredensial bersama (%s) berhasil disimpan terenkripsi dan otomatis tersedia untuk seluruh proyek.", strings.Join(savedNames, ", ")), http.StatusOK, nil

	default:
		secret, err := s.remoteMCPSecret()
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal mengenkripsi kredensial: %v", err)
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal mengenkripsi kredensial: %v", err)
		}
		encrypted, err := crypto.EncryptStringAES256GCM(string(encoded), secret)
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal mengenkripsi kredensial: %v", err)
		}
		s.secretVault.Store(roomID+":"+messageID, encrypted)
		return fmt.Sprintf("✓ **%s** (%s) berhasil dikirim dan disimpan secara terenkripsi.", input.Label, strings.Join(savedNames, ", ")), http.StatusOK, nil
	}
}

func (s *Server) processInboxSecretTarget(ctx context.Context, roomID, messageID string, input *InboxSecretInput, secretValue string) (string, int, error) {
	switch input.Target {
	case "mcp_connect":
		if s.mcpRegistry == nil {
			return "", http.StatusServiceUnavailable, errors.New("MCP registry tidak tersedia")
		}
		targetID := strings.TrimSpace(input.Params["id"])
		if targetID == "" {
			targetID = strings.TrimSpace(input.Params["app_id"])
		}
		if targetID == "" && strings.TrimSpace(input.Params["url"]) != "" {
			if _, existingApp, findErr := s.findRemoteMCPConnector(ctx, strings.TrimSpace(input.Params["url"])); findErr == nil && existingApp != nil {
				targetID = existingApp.ID
			}
		}
		name := strings.TrimSpace(input.Params["name"])
		if name == "" && targetID == "" {
			name = "Custom MCP Service"
		}
		cfg := mcp.ServerConfig{
			ID:          targetID,
			Name:        name,
			BaseURL:     strings.TrimSpace(input.Params["url"]),
			Transport:   mcp.TransportType(strings.TrimSpace(input.Params["transport"])),
			APIKey:      secretValue,
			Description: strings.TrimSpace(input.Params["description"]),
			Enabled:     true,
		}
		app, tools, _, err := s.upsertAndPersistRemoteMCP(ctx, cfg, false)
		if err != nil {
			return "", http.StatusBadRequest, fmt.Errorf("Gagal menghubungkan MCP server: %v", err)
		}
		return fmt.Sprintf("✓ **Konektor MCP Terhubung:** **%s** (`%s`) dengan %d tools aktif siap digunakan.", app.Name, app.ID, len(tools)), http.StatusOK, nil

	case "brain_configure":
		store := s.AIProviderStore()
		if store == nil {
			return "", http.StatusServiceUnavailable, errors.New("AI Provider Store tidak tersedia")
		}
		providerID := strings.ToLower(strings.TrimSpace(input.Params["provider"]))
		cfg := store.GetConfig(providerID)
		if mode := strings.ToLower(strings.TrimSpace(input.Params["mode"])); mode != "" {
			cfg.Mode = mode
		}
		if baseURL := strings.TrimSpace(input.Params["base_url"]); baseURL != "" {
			cfg.BaseURL = baseURL
		}
		if strings.EqualFold(strings.TrimSpace(input.Params["enabled"]), "true") {
			cfg.Enabled = true
		} else if cfg.Mode == "" {
			cfg.Enabled = true
		}
		encKey, err := agent.EncryptCredential(secretValue)
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal mengenkripsi kredensial: %v", err)
		}
		cfg.EncryptedAPIKey = encKey
		if err := store.SaveConfig(cfg); err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal menyimpan konfigurasi provider: %v", err)
		}
		return fmt.Sprintf("✓ Kredensial provider AI **%s** berhasil disimpan secara terenkripsi.", providerID), http.StatusOK, nil

	case "project_env":
		if s.projectSvc == nil {
			return "", http.StatusServiceUnavailable, errors.New("Project service tidak tersedia")
		}
		projID := strings.TrimSpace(input.Params["project_id"])
		envKey := strings.TrimSpace(input.Params["env_key"])
		if err := project.ValidateEnvironmentEntry(envKey, secretValue); err != nil {
			return "", http.StatusBadRequest, err
		}
		curr, err := s.projectSvc.Get(ctx, projID)
		if err != nil || curr == nil {
			return "", http.StatusNotFound, errors.New("Project tidak ditemukan")
		}
		settings := project.SettingsFromMetadata(curr.Metadata)
		envMap := parseEnvLines(settings.Environment)
		envMap[envKey] = secretValue
		_, err = s.projectSvc.UpdateSettings(ctx, curr.ID, project.UpdateSettingsRequest{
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
		})
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal menyimpan environment variable: %v", err)
		}
		return fmt.Sprintf("✓ Environment variable `%s` untuk project **%s** berhasil disimpan dengan aman.", envKey, curr.Name), http.StatusOK, nil

	default:
		secret, err := s.remoteMCPSecret()
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal mengenkripsi kredensial: %v", err)
		}
		encrypted, err := crypto.EncryptStringAES256GCM(secretValue, secret)
		if err != nil {
			return "", http.StatusInternalServerError, fmt.Errorf("Gagal mengenkripsi kredensial: %v", err)
		}
		s.secretVault.Store(roomID+":"+messageID, encrypted)
		return fmt.Sprintf("✓ **%s** berhasil dikirim dan disimpan secara terenkripsi.", input.Label), http.StatusOK, nil
	}
}
