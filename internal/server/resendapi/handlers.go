package resendapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"database/sql"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/resend"
	"github.com/go-chi/chi/v5"
)

// Service owns Resend email provider settings, validation, test dispatch, and terminal email sending.
type Service struct {
	DB                     *sql.DB
	Cfg                    *config.Config
	AuthSvc                *auth.Service
	ProjectSvc             *project.Service
	ProjectIntegrationRepo cuanDB.ProjectIntegrationRepository
	Client                 *resend.Client
	RequireOwnerRole       func(http.ResponseWriter, *http.Request) bool
	ValidateWebhookSecret  func(string) error
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

var resendSettingsMu sync.RWMutex

// ResendSettings represents the internal configuration for Resend email provider.
type ResendSettings struct {
	WebhookSecret        string     `json:"webhook_secret,omitempty"`
	APIKey               string     `json:"api_key"` // Plain text in memory when decrypted, never exposed in API DTO
	FromEmail            string     `json:"from_email"`
	FromName             string     `json:"from_name"`
	NotificationEmail    string     `json:"notification_email"`
	IdleThresholdMinutes int        `json:"idle_threshold_minutes"`
	Enabled              bool       `json:"enabled"`
	LastValidatedAt      *time.Time `json:"last_validated_at,omitempty"`
	ValidationStatus     string     `json:"validation_status,omitempty"` // "untested", "valid", "invalid"
}

// ResendSettingsDTO is the public transfer object for Resend settings with zero secret leakage.
type ResendSettingsDTO struct {
	HasWebhookSecret     bool       `json:"has_webhook_secret"`
	HasAPIKey            bool       `json:"has_api_key"`
	MaskedAPIKey         string     `json:"masked_api_key"`
	FromEmail            string     `json:"from_email"`
	FromName             string     `json:"from_name"`
	NotificationEmail    string     `json:"notification_email"`
	IdleThresholdMinutes int        `json:"idle_threshold_minutes"`
	Enabled              bool       `json:"enabled"`
	LastValidatedAt      *time.Time `json:"last_validated_at,omitempty"`
	ValidationStatus     string     `json:"validation_status"`
}

// ToDTO transforms internal settings to safe DTO.
func (s *ResendSettings) ToDTO() ResendSettingsDTO {
	hasKey := strings.TrimSpace(s.APIKey) != ""
	masked := ""
	if hasKey {
		masked = agent.MaskAPIKey(s.APIKey)
	}
	fromEmail := s.FromEmail
	if fromEmail == "" {
		fromEmail = "onboarding@resend.dev"
	}
	fromName := s.FromName
	if fromName == "" {
		fromName = "Cuan Support"
	}
	threshold := s.IdleThresholdMinutes
	if threshold <= 0 {
		threshold = 5
	}
	valStatus := s.ValidationStatus
	if valStatus == "" {
		valStatus = "untested"
	}

	return ResendSettingsDTO{
		HasWebhookSecret:     s.WebhookSecret != "",
		HasAPIKey:            hasKey,
		MaskedAPIKey:         masked,
		FromEmail:            fromEmail,
		FromName:             fromName,
		NotificationEmail:    s.NotificationEmail,
		IdleThresholdMinutes: threshold,
		Enabled:              s.Enabled,
		LastValidatedAt:      s.LastValidatedAt,
		ValidationStatus:     valStatus,
	}
}

// resendSettingsFilePath returns the local fallback file path for resend configuration.
func (svc *Service) resendSettingsFilePath() string {
	dir := "data"
	if svc.Cfg != nil && svc.Cfg.WorkspacesDir != "" {
		dir = filepath.Dir(svc.Cfg.WorkspacesDir)
	}
	return filepath.Join(dir, "resend_settings.json")
}

// GetResendSettings loads the Resend configuration from project_integrations repo or local disk cache.
func (svc *Service) GetResendSettings(ctx context.Context) (*ResendSettings, error) {
	resendSettingsMu.RLock()
	defer resendSettingsMu.RUnlock()

	secret := svc.Cfg.AuthSecret
	if secret == "" {
		secret = "cuan-default-resend-vault-secret-key-32b"
	}

	// 1. Try to load from project_integrations repo
	if svc.ProjectIntegrationRepo != nil {
		in, err := svc.ProjectIntegrationRepo.GetIntegrationByProjectAndType(ctx, "default", "resend")
		if err == nil && in != nil && in.ConfigEncrypted != "" {
			decrypted, err := crypto.DecryptStringAES256GCM(in.ConfigEncrypted, secret)
			if err == nil && decrypted != "" {
				var settings ResendSettings
				if err := json.Unmarshal([]byte(decrypted), &settings); err == nil {
					return &settings, nil
				}
			}
		}
	}

	// 2. Fallback to local encrypted disk file cache
	filePath := svc.resendSettingsFilePath()
	if data, err := os.ReadFile(filePath); err == nil && len(data) > 0 {
		decrypted, err := crypto.DecryptStringAES256GCM(string(data), secret)
		if err == nil && decrypted != "" {
			var settings ResendSettings
			if err := json.Unmarshal([]byte(decrypted), &settings); err == nil {
				return &settings, nil
			}
		}
	}

	// 3. Return default unconfigured settings
	return &ResendSettings{
		FromEmail:            "onboarding@resend.dev",
		FromName:             "Cuan Support",
		IdleThresholdMinutes: 5,
		Enabled:              false,
		ValidationStatus:     "untested",
	}, nil
}

// SaveResendSettings encrypts and saves Resend settings to project_integrations and local disk cache.
func (svc *Service) SaveResendSettings(ctx context.Context, settings *ResendSettings) error {
	resendSettingsMu.Lock()
	defer resendSettingsMu.Unlock()

	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}

	secret := svc.Cfg.AuthSecret
	if secret == "" {
		secret = "cuan-default-resend-vault-secret-key-32b"
	}

	rawJSON, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal resend settings: %w", err)
	}

	encrypted, err := crypto.EncryptStringAES256GCM(string(rawJSON), secret)
	if err != nil {
		return fmt.Errorf("encrypt resend settings: %w", err)
	}

	// 1. Save to project_integrations repo
	if svc.ProjectIntegrationRepo != nil {
		in, err := svc.ProjectIntegrationRepo.GetIntegrationByProjectAndType(ctx, "default", "resend")
		if err == nil && in != nil {
			in.ConfigEncrypted = encrypted
			status := "active"
			if !settings.Enabled {
				status = "inactive"
			}
			in.Status = status
			_ = svc.ProjectIntegrationRepo.UpdateIntegration(ctx, in)
		} else {
			status := "active"
			if !settings.Enabled {
				status = "inactive"
			}
			newIn := &cuanDB.ProjectIntegration{
				ID:              cuanDB.GenerateUUID(),
				ProjectID:       "default",
				IntegrationType: "resend",
				ConfigEncrypted: encrypted,
				Status:          status,
			}
			_ = svc.ProjectIntegrationRepo.CreateIntegration(ctx, newIn)
		}
	}

	// 2. Save encrypted copy to local disk cache
	filePath := svc.resendSettingsFilePath()
	_ = os.MkdirAll(filepath.Dir(filePath), 0755)
	_ = os.WriteFile(filePath, []byte(encrypted), 0600)

	// Invalidate any cached client instance so next call uses updated key
	*svc.Client = nil

	return nil
}

// ResendClient returns a ready-to-use Resend client with current settings.
func (svc *Service) ResendClient(ctx context.Context) (resend.Client, error) {
	if *svc.Client != nil {
		return *svc.Client, nil
	}

	settings, err := svc.GetResendSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve resend settings: %w", err)
	}
	if strings.TrimSpace(settings.APIKey) == "" {
		return nil, resend.ErrEmptyAPIKey
	}

	return resend.NewClient(settings.APIKey), nil
}

// SetResendClient injects a mock or custom resend client for testing.
func (svc *Service) SetResendClient(c resend.Client) {
	*svc.Client = c
}

// ============================================================================
// HTTP Handlers
// ============================================================================

// handleGetResendSettings returns the current Resend settings as a safe DTO.
// Route: GET /api/v1/settings/resend
func (svc *Service) HandleGetResendSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := svc.GetResendSettings(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal memuat pengaturan Resend: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"settings": settings.ToDTO(),
	})
}

// handleSaveResendSettings updates and securely encrypts Resend configuration.
// Route: POST /api/v1/settings/resend, PATCH /api/v1/settings/resend
func (svc *Service) HandleSaveResendSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		WebhookSecret        *string `json:"webhook_secret"`
		APIKey               string  `json:"api_key"`
		FromEmail            string  `json:"from_email"`
		FromName             string  `json:"from_name"`
		NotificationEmail    string  `json:"notification_email"`
		IdleThresholdMinutes int     `json:"idle_threshold_minutes"`
		Enabled              *bool   `json:"enabled"`
	}

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&input); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return
	}

	current, err := svc.GetResendSettings(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal membaca konfigurasi yang ada: "+err.Error())
		return
	}

	// Update API key if non-empty string provided
	if input.WebhookSecret != nil {
		secret := strings.TrimSpace(*input.WebhookSecret)
		if secret != "" && svc.ValidateWebhookSecret != nil {
			if err := svc.ValidateWebhookSecret(secret); err != nil {
				respondJSONError(w, 400, "Invalid webhook signing secret")
				return
			}
		}
		current.WebhookSecret = secret
	}
	rawKey := strings.TrimSpace(input.APIKey)
	if rawKey != "" {
		// Basic format sanity check for Resend API keys
		if !strings.HasPrefix(rawKey, "re_") && len(rawKey) < 10 {
			respondJSONError(w, http.StatusBadRequest, "Format API Key Resend tidak valid. Kunci biasanya diawali dengan 're_'.")
			return
		}
		current.APIKey = rawKey
		current.ValidationStatus = "untested"
	}

	if input.FromEmail != "" {
		current.FromEmail = strings.TrimSpace(input.FromEmail)
	}
	if input.FromName != "" {
		current.FromName = strings.TrimSpace(input.FromName)
	}
	if input.NotificationEmail != "" {
		current.NotificationEmail = strings.TrimSpace(input.NotificationEmail)
	}
	if input.IdleThresholdMinutes > 0 {
		if input.IdleThresholdMinutes < 1 {
			current.IdleThresholdMinutes = 1
		} else if input.IdleThresholdMinutes > 1440 {
			current.IdleThresholdMinutes = 1440
		} else {
			current.IdleThresholdMinutes = input.IdleThresholdMinutes
		}
	}
	if input.Enabled != nil {
		if *input.Enabled && current.APIKey == "" {
			respondJSONError(w, http.StatusBadRequest, "Tidak dapat mengaktifkan integrasi Resend tanpa API Key.")
			return
		}
		current.Enabled = *input.Enabled
	}

	if err := svc.SaveResendSettings(r.Context(), current); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal menyimpan pengaturan: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"message":  "Pengaturan Resend berhasil disimpan dengan aman.",
		"settings": current.ToDTO(),
	})
}

// handleValidateResendKey checks if the Resend API key is valid against Resend API.
// Route: POST /api/v1/settings/resend/validate
func (svc *Service) HandleValidateResendKey(w http.ResponseWriter, r *http.Request) {
	var input struct {
		APIKey string `json:"api_key"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input)

	keyToValidate := strings.TrimSpace(input.APIKey)
	current, err := svc.GetResendSettings(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if keyToValidate == "" {
		keyToValidate = current.APIKey
	}
	if keyToValidate == "" {
		respondJSONError(w, http.StatusBadRequest, "Masukkan API Key Resend untuk divalidasi.")
		return
	}

	var client resend.Client
	if *svc.Client != nil {
		client = *svc.Client
	} else {
		client = resend.NewClient(keyToValidate)
	}

	valErr := client.ValidateAPIKey(r.Context())
	now := time.Now().UTC()
	current.LastValidatedAt = &now

	if valErr != nil {
		current.ValidationStatus = "invalid"
		_ = svc.SaveResendSettings(r.Context(), current)
		respondJSON(w, http.StatusOK, map[string]any{
			"status":            "invalid",
			"valid":             false,
			"error":             valErr.Error(),
			"validation_status": "invalid",
			"last_validated_at": now,
		})
		return
	}

	current.ValidationStatus = "valid"
	_ = svc.SaveResendSettings(r.Context(), current)

	respondJSON(w, http.StatusOK, map[string]any{
		"status":            "valid",
		"valid":             true,
		"message":           "API Key Resend valid dan berhasil terhubung!",
		"validation_status": "valid",
		"last_validated_at": now,
	})
}

// handleTestResendEmail sends a verification test email using configured or provided details.
// Route: POST /api/v1/settings/resend/test
func (svc *Service) HandleTestResendEmail(w http.ResponseWriter, r *http.Request) {
	var input struct {
		RecipientEmail string `json:"recipient_email"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input)

	settings, err := svc.GetResendSettings(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if strings.TrimSpace(settings.APIKey) == "" {
		respondJSONError(w, http.StatusBadRequest, "API Key Resend belum dikonfigurasi. Harap simpan API Key terlebih dahulu.")
		return
	}

	recipient := strings.TrimSpace(input.RecipientEmail)
	if recipient == "" {
		recipient = strings.TrimSpace(settings.NotificationEmail)
	}
	if recipient == "" && svc.AuthSvc != nil {
		if info, err := svc.AuthSvc.OwnerIdentity(r.Context()); err == nil && info.Email != "" {
			recipient = info.Email
		}
	}
	if recipient == "" {
		respondJSONError(w, http.StatusBadRequest, "Masukkan alamat email penerima untuk pengujian.")
		return
	}

	fromName := settings.FromName
	if fromName == "" {
		fromName = "Cuan Support"
	}
	fromEmail := settings.FromEmail
	if fromEmail == "" {
		fromEmail = "onboarding@resend.dev"
	}
	fromHeader := fmt.Sprintf("%s <%s>", fromName, fromEmail)

	client, err := svc.ResendClient(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal menginisialisasi client Resend: "+err.Error())
		return
	}

	testHTML := `<!doctype html><html lang="id"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head><body style="margin:0;background:#f7f7f5;color:#292a2d;font-family:Geist,-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif"><div style="max-width:600px;margin:0 auto;padding:40px 24px"><p style="font-size:16px;font-weight:600;margin:0 0 32px">Cuan</p><h1 style="font-size:24px;line-height:1.3;font-weight:600;margin:0 0 12px">Email pengujian Cuan</h1><p style="font-size:15px;line-height:1.6;color:#62646a;margin:0">Jika email ini sampai di kotak masuk Anda, konfigurasi pengiriman email Cuan berhasil digunakan.</p><p style="font-size:12px;line-height:1.6;color:#707278;margin:32px 0 0">Email ini dikirim karena Anda menjalankan pengujian integrasi.</p></div></body></html>`
	testText := "Email pengujian Cuan\n\nJika email ini sampai di kotak masuk Anda, konfigurasi pengiriman email Cuan berhasil digunakan.\n\nEmail ini dikirim karena Anda menjalankan pengujian integrasi."

	resp, err := client.SendEmail(r.Context(), resend.EmailRequest{
		From:    fromHeader,
		To:      []string{recipient},
		Subject: "Email pengujian Cuan",
		HTML:    testHTML,
		Text:    testText,
	})
	if err != nil {
		respondJSONError(w, http.StatusBadGateway, "Gagal mengirim email pengujian via Resend: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":          "success",
		"message":         "Email pengujian berhasil dikirim ke " + recipient,
		"resend_email_id": resp.ID,
		"recipient":       recipient,
	})
}

// handleProjectTerminalSendEmail sends one email through Cuan's connected
// Resend integration for an authenticated Owner Project Terminal.
// Route:
// POST /api/v1/projects/{id}/terminal/send-email
// (Dispatched either via auth.Middleware for Owner Project Terminals or via
// projectTerminalCapabilityMiddleware for terminal-capability tokens.)
//
// This is the one deliberate write carve-out for integrations: a project
// terminal previously had no way to use the Resend connection at all (every
// settings route stayed Owner-login-only and there was no agent send path),
// so "send an email from this terminal" always dead-ended. The capability
// token or Owner session scopes it to the requested project, the sender is
// forced from server settings (the payload cannot spoof it, unknown fields are
// rejected), recipients must be plain addresses, and the Resend credential
// itself never leaves the server. Settings changes remain Owner-only.
func (svc *Service) HandleProjectTerminalSendEmail(w http.ResponseWriter, r *http.Request) {
	if !svc.RequireOwnerRole(w, r) {
		return
	}
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}
	if svc.ProjectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service unavailable")
		return
	}
	proj, err := svc.ProjectSvc.Get(r.Context(), projectID)
	if err != nil || proj == nil {
		if err != nil && !errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusInternalServerError, "Gagal memuat project: "+err.Error())
			return
		}
		respondJSONError(w, http.StatusNotFound, "Project not found")
		return
	}

	var input struct {
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		Text    string   `json:"text"`
		HTML    string   `json:"html"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
		respondJSONError(w, http.StatusBadRequest, "Invalid email request.")
		return
	}
	subject := strings.TrimSpace(input.Subject)
	if subject == "" || len([]rune(subject)) > 200 || strings.ContainsAny(subject, "\r\n") {
		respondJSONError(w, http.StatusBadRequest, "Provide a subject without line breaks (max 200 characters).")
		return
	}
	if len(input.To) == 0 || len(input.To) > 5 {
		respondJSONError(w, http.StatusBadRequest, "Provide between 1 and 5 recipients.")
		return
	}
	recipients := make([]string, 0, len(input.To))
	for _, raw := range input.To {
		addr := strings.TrimSpace(raw)
		parsed, err := mail.ParseAddress(addr)
		if err != nil || parsed.Address != addr || strings.ContainsAny(addr, "\r\n") {
			respondJSONError(w, http.StatusBadRequest, "Each recipient must be a plain email address.")
			return
		}
		recipients = append(recipients, addr)
	}
	if strings.TrimSpace(input.Text) == "" && strings.TrimSpace(input.HTML) == "" {
		respondJSONError(w, http.StatusBadRequest, "Provide email text or HTML content.")
		return
	}
	if len(input.Text) > 100_000 || len(input.HTML) > 200_000 {
		respondJSONError(w, http.StatusBadRequest, "Email content is too large.")
		return
	}

	settings, err := svc.GetResendSettings(r.Context())
	if err != nil {
		svc.recordProjectTerminalEmailLog(r.Context(), proj.ID, recipients, subject, "", "failed", err.Error())
		respondJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if strings.TrimSpace(settings.APIKey) == "" {
		const msg = "Resend belum terhubung. Simpan API Key Resend di Settings terlebih dahulu."
		svc.recordProjectTerminalEmailLog(r.Context(), proj.ID, recipients, subject, "", "failed", msg)
		respondJSONError(w, http.StatusBadRequest, msg)
		return
	}
	fromName := strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(settings.FromName))
	if fromName == "" {
		fromName = "Cuan"
	}
	fromEmail := strings.TrimSpace(settings.FromEmail)
	if fromEmail == "" {
		fromEmail = "onboarding@resend.dev"
	}
	client, err := svc.ResendClient(r.Context())
	if err != nil {
		msg := "Gagal menginisialisasi client Resend: " + err.Error()
		svc.recordProjectTerminalEmailLog(r.Context(), proj.ID, recipients, subject, "", "failed", msg)
		respondJSONError(w, http.StatusInternalServerError, msg)
		return
	}
	resp, err := client.SendEmail(r.Context(), resend.EmailRequest{
		From:    fmt.Sprintf("%s <%s>", fromName, fromEmail),
		To:      recipients,
		Subject: subject,
		HTML:    input.HTML,
		Text:    input.Text,
	})
	if err != nil {
		msg := "Gagal mengirim email via Resend: " + err.Error()
		svc.recordProjectTerminalEmailLog(r.Context(), proj.ID, recipients, subject, "", "failed", msg)
		respondJSONError(w, http.StatusBadGateway, msg)
		return
	}
	if resp == nil || strings.TrimSpace(resp.ID) == "" {
		const msg = "Provider tidak mengembalikan konfirmasi ID email"
		svc.recordProjectTerminalEmailLog(r.Context(), proj.ID, recipients, subject, "", "failed", msg)
		respondJSONError(w, http.StatusBadGateway, msg)
		return
	}
	svc.recordProjectTerminalEmailLog(r.Context(), proj.ID, recipients, subject, resp.ID, "sent", "")
	respondJSON(w, http.StatusOK, map[string]any{
		"status":          "sent",
		"resend_email_id": resp.ID,
		"recipients":      recipients,
	})
}

func (svc *Service) recordProjectTerminalEmailLog(ctx context.Context, projectID string, recipients []string, subject, resendEmailID, status, errMsg string) {
	if svc.DB == nil {
		return
	}
	scopeID := truncateUTF8("project:"+strings.TrimSpace(projectID), 64)
	recipientSummary := truncateUTF8(strings.Join(recipients, ", "), 255)
	subjectSummary := truncateUTF8(subject, 255)
	emailID := truncateUTF8(strings.TrimSpace(resendEmailID), 128)
	count := len(recipients)
	if count < 1 {
		count = 1
	}
	if _, err := svc.DB.ExecContext(ctx, `
		INSERT INTO resend_email_logs (id, room_id, recipient_email, subject, resend_email_id, message_count, status, error_message, sent_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, cuanDB.GenerateUUID(), scopeID, recipientSummary, subjectSummary, emailID, count, status, errMsg, time.Now().UTC()); err != nil {
		log.Printf("[Resend] failed to persist project terminal email log for project %s: %v", projectID, err)
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	for len(s) > maxBytes {
		_, size := utf8.DecodeLastRuneInString(s)
		if size <= 0 {
			return s[:maxBytes]
		}
		s = s[:len(s)-size]
	}
	return s
}
