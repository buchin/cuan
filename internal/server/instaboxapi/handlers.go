package instaboxapi

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
)

var instaboxSettingsMu sync.RWMutex

// Handler exposes encrypted Instabox remote browser settings and endpoint validation handlers.
type Handler struct {
	ProjectIntegrationRepo cuanDB.ProjectIntegrationRepository
	AuthSecret             string
	WorkspacesDir          string
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// InstaboxSettings represents the configuration for the remote Instabox browser service.
type InstaboxSettings struct {
	EndpointURL      string     `json:"endpoint_url"`
	APIKey           string     `json:"api_key,omitempty"`
	Enabled          bool       `json:"enabled"`
	LastValidatedAt  *time.Time `json:"last_validated_at,omitempty"`
	ValidationStatus string     `json:"validation_status,omitempty"`
}

// InstaboxSettingsDTO is the public safe transfer object with zero secret leakage.
type InstaboxSettingsDTO struct {
	HasAPIKey        bool       `json:"has_api_key"`
	MaskedAPIKey     string     `json:"masked_api_key"`
	EndpointURL      string     `json:"endpoint_url"`
	Enabled          bool       `json:"enabled"`
	LastValidatedAt  *time.Time `json:"last_validated_at,omitempty"`
	ValidationStatus string     `json:"validation_status"`
}

// ToDTO transforms internal settings to a safe DTO.
func (s *InstaboxSettings) ToDTO() InstaboxSettingsDTO {
	hasKey := strings.TrimSpace(s.APIKey) != ""
	masked := ""
	if hasKey {
		masked = agent.MaskAPIKey(s.APIKey)
	}
	valStatus := s.ValidationStatus
	if valStatus == "" {
		valStatus = "untested"
	}
	return InstaboxSettingsDTO{
		HasAPIKey:        hasKey,
		MaskedAPIKey:     masked,
		EndpointURL:      s.EndpointURL,
		Enabled:          s.Enabled,
		LastValidatedAt:  s.LastValidatedAt,
		ValidationStatus: valStatus,
	}
}

func (h *Handler) settingsFilePath() string {
	dir := "data"
	if h.WorkspacesDir != "" {
		dir = filepath.Dir(h.WorkspacesDir)
	}
	return filepath.Join(dir, "instabox_settings.json")
}

func (h *Handler) secret() string {
	if h.AuthSecret != "" {
		return h.AuthSecret
	}
	return "cuan-default-instabox-vault-secret-32b"
}

// GetSettings reads encrypted settings from project_integrations repo or local cache.
func (h *Handler) GetSettings(ctx context.Context) (*InstaboxSettings, error) {
	instaboxSettingsMu.RLock()
	defer instaboxSettingsMu.RUnlock()

	secret := h.secret()

	if h.ProjectIntegrationRepo != nil {
		in, err := h.ProjectIntegrationRepo.GetIntegrationByProjectAndType(ctx, "default", "instabox")
		if err == nil && in != nil && in.ConfigEncrypted != "" {
			decrypted, err := crypto.DecryptStringAES256GCM(in.ConfigEncrypted, secret)
			if err == nil && decrypted != "" {
				var settings InstaboxSettings
				if err := json.Unmarshal([]byte(decrypted), &settings); err == nil {
					return &settings, nil
				}
			}
		}
	}

	if data, err := os.ReadFile(h.settingsFilePath()); err == nil && len(data) > 0 {
		decrypted, err := crypto.DecryptStringAES256GCM(string(data), secret)
		if err == nil && decrypted != "" {
			var settings InstaboxSettings
			if err := json.Unmarshal([]byte(decrypted), &settings); err == nil {
				return &settings, nil
			}
		}
	}

	if envURL := os.Getenv("CUAN_REMOTE_BROWSER_URL"); envURL != "" {
		return &InstaboxSettings{
			EndpointURL:      envURL,
			Enabled:          true,
			ValidationStatus: "untested",
		}, nil
	}

	return &InstaboxSettings{
		ValidationStatus: "untested",
	}, nil
}

// SaveSettings encrypts and saves Instabox settings to both DB and local fallback cache.
func (h *Handler) SaveSettings(ctx context.Context, settings *InstaboxSettings) error {
	instaboxSettingsMu.Lock()
	defer instaboxSettingsMu.Unlock()

	secret := h.secret()

	raw, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal settings: %w", err)
	}

	encrypted, err := crypto.EncryptStringAES256GCM(string(raw), secret)
	if err != nil {
		return fmt.Errorf("encrypt settings: %w", err)
	}

	if h.ProjectIntegrationRepo != nil {
		in, err := h.ProjectIntegrationRepo.GetIntegrationByProjectAndType(ctx, "default", "instabox")
		status := "active"
		if !settings.Enabled {
			status = "inactive"
		}
		if err == nil && in != nil {
			in.ConfigEncrypted = encrypted
			in.Status = status
			in.UpdatedAt = time.Now()
			_ = h.ProjectIntegrationRepo.UpdateIntegration(ctx, in)
		} else {
			newIn := &cuanDB.ProjectIntegration{
				ID:              cuanDB.GenerateUUID(),
				ProjectID:       "default",
				IntegrationType: "instabox",
				ConfigEncrypted: encrypted,
				Status:          status,
			}
			_ = h.ProjectIntegrationRepo.CreateIntegration(ctx, newIn)
		}
	}

	filePath := h.settingsFilePath()
	if err := os.MkdirAll(filepath.Dir(filePath), 0755); err == nil {
		_ = os.WriteFile(filePath, []byte(encrypted), 0600)
	}

	if settings.Enabled && settings.EndpointURL != "" {
		_ = os.Setenv("CUAN_REMOTE_BROWSER_URL", settings.EndpointURL)
	} else if !settings.Enabled {
		_ = os.Unsetenv("CUAN_REMOTE_BROWSER_URL")
	}

	return nil
}

// GetInstaboxSettingsHandler returns current Instabox settings.
func (h *Handler) GetInstaboxSettingsHandler(w http.ResponseWriter, r *http.Request) {
	settings, err := h.GetSettings(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal memuat pengaturan Instabox: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"settings": settings.ToDTO(),
	})
}

// SaveInstaboxSettingsHandler updates and securely encrypts Instabox configuration.
func (h *Handler) SaveInstaboxSettingsHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		EndpointURL string `json:"endpoint_url"`
		APIKey      string `json:"api_key"`
		Enabled     *bool  `json:"enabled"`
	}

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&input); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return
	}

	current, err := h.GetSettings(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal membaca konfigurasi yang ada: "+err.Error())
		return
	}

	if strings.TrimSpace(input.EndpointURL) != "" {
		current.EndpointURL = strings.TrimSpace(input.EndpointURL)
	}
	if strings.TrimSpace(input.APIKey) != "" {
		current.APIKey = strings.TrimSpace(input.APIKey)
	}
	if input.Enabled != nil {
		current.Enabled = *input.Enabled
	}

	if err := h.SaveSettings(r.Context(), current); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Gagal menyimpan konfigurasi: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"message":  "Pengaturan Instabox berhasil disimpan",
		"settings": current.ToDTO(),
	})
}

// ValidateInstaboxEndpoint validates reachability of the Instabox browser service endpoint.
func (h *Handler) ValidateInstaboxEndpoint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EndpointURL string `json:"endpoint_url"`
		APIKey      string `json:"api_key"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&req)

	endpoint := strings.TrimSpace(req.EndpointURL)
	if endpoint == "" {
		current, _ := h.GetSettings(r.Context())
		if current != nil {
			endpoint = current.EndpointURL
			if req.APIKey == "" {
				req.APIKey = current.APIKey
			}
		}
	}

	if endpoint == "" {
		respondJSON(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"valid":   false,
			"message": "Endpoint URL wajib diisi untuk pengujian koneksi",
		})
		return
	}

	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "ws" && parsed.Scheme != "wss") {
		respondJSON(w, http.StatusBadRequest, map[string]any{
			"status":  "error",
			"valid":   false,
			"message": "Skema endpoint harus http://, https://, ws://, atau wss://",
		})
		return
	}

	probeURL := endpoint
	if parsed.Scheme == "ws" {
		probeURL = "http://" + parsed.Host + parsed.Path
	} else if parsed.Scheme == "wss" {
		probeURL = "https://" + parsed.Host + parsed.Path
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, probeURL, nil)
	if err != nil {
		respondJSON(w, http.StatusOK, map[string]any{
			"status":  "error",
			"valid":   false,
			"message": "Gagal menyiapkan probe HTTP: " + err.Error(),
		})
		return
	}

	if req.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+req.APIKey)
	}

	resp, err := client.Do(httpReq)
	now := time.Now()
	current, _ := h.GetSettings(r.Context())
	if err != nil {
		if current != nil {
			current.ValidationStatus = "invalid"
			current.LastValidatedAt = &now
			_ = h.SaveSettings(r.Context(), current)
		}
		respondJSON(w, http.StatusOK, map[string]any{
			"status":  "error",
			"valid":   false,
			"message": fmt.Sprintf("Koneksi gagal: %v", err),
		})
		return
	}
	defer resp.Body.Close()

	isValid := resp.StatusCode < 500
	statusText := "valid"
	if !isValid {
		statusText = "invalid"
	}
	if current != nil {
		current.ValidationStatus = statusText
		current.LastValidatedAt = &now
		_ = h.SaveSettings(r.Context(), current)
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":      "success",
		"valid":       isValid,
		"http_status": resp.StatusCode,
		"message":     fmt.Sprintf("Endpoint terhubung dengan respons HTTP %d", resp.StatusCode),
	})
}
