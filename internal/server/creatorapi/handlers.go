package creatorapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/creator"
	"github.com/buchin/cuan/internal/db"
)

// Handler exposes creator blueprint and task execution HTTP handlers.
type Handler struct {
	BlueprintEngine     *creator.BlueprintEngine
	TaskExecutionEngine *creator.TaskExecutionEngine
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

type instantiateRequestPayload struct {
	TemplateID    string          `json:"template_id"`
	BlueprintID   string          `json:"blueprint_id"`
	Type          string          `json:"type"`
	ProjectName   string          `json:"project_name"`
	Name          string          `json:"name"`
	RepoURL       string          `json:"repo_url,omitempty"`
	DefaultBranch string          `json:"default_branch,omitempty"`
	Token         string          `json:"token,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
}

// handleListCreatorTemplates returns the catalog of 4 creator blueprint templates.
// Routes: GET /api/creator/templates, GET /api/v1/creator/templates
func (h *Handler) ListCreatorTemplates(w http.ResponseWriter, r *http.Request) {
	var templates []creator.Template
	if h.BlueprintEngine != nil {
		templates = h.BlueprintEngine.ListTemplates()
	} else {
		templates = creator.DefaultTemplates()
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":    "success",
		"templates": templates,
		"count":     len(templates),
	})
}

// handleGetCreatorTemplate retrieves a single blueprint template by ID or synonym.
// Routes: GET /api/creator/templates/{id}, GET /api/v1/creator/templates/{id}
func (h *Handler) GetCreatorTemplate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "template id is required")
		return
	}

	var tmpl *creator.Template
	var err error

	if h.BlueprintEngine != nil {
		tmpl, err = h.BlueprintEngine.GetTemplate(id)
	} else {
		var ok bool
		tmpl, ok = creator.LookupTemplate(id)
		if !ok {
			err = fmt.Errorf("%w: %s", creator.ErrInvalidTemplateID, id)
		}
	}

	if err != nil {
		if errors.Is(err, creator.ErrInvalidTemplateID) {
			respondJSONError(w, http.StatusNotFound, fmt.Sprintf("creator blueprint template '%s' not found", id))
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get creator template: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":   "success",
		"template": tmpl,
	})
}

// handleInstantiateCreatorProject atomically creates a project, room, tasks pipeline, and agent persona.
// Routes: POST /api/creator/projects/instantiate, POST /api/v1/creator/projects/instantiate
func (h *Handler) InstantiateCreatorProject(w http.ResponseWriter, r *http.Request) {
	if h.BlueprintEngine == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "creator blueprint engine is not configured")
		return
	}

	var payload instantiateRequestPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	// Resolve template ID across synonyms
	templateID := strings.TrimSpace(payload.TemplateID)
	if templateID == "" {
		templateID = strings.TrimSpace(payload.BlueprintID)
	}
	if templateID == "" {
		templateID = strings.TrimSpace(payload.Type)
	}

	if templateID == "" {
		respondJSONError(w, http.StatusBadRequest, "template_id is required")
		return
	}

	// Resolve project name
	projectName := strings.TrimSpace(payload.ProjectName)
	if projectName == "" {
		projectName = strings.TrimSpace(payload.Name)
	}

	req := creator.InstantiateRequest{
		TemplateID:    templateID,
		ProjectName:   projectName,
		RepoURL:       strings.TrimSpace(payload.RepoURL),
		DefaultBranch: strings.TrimSpace(payload.DefaultBranch),
		Token:         strings.TrimSpace(payload.Token),
		Metadata:      payload.Metadata,
	}

	resp, err := h.BlueprintEngine.Instantiate(r.Context(), req)
	if err != nil {
		if errors.Is(err, creator.ErrInvalidTemplateID) {
			respondJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid creator blueprint template ID: %s", templateID))
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to instantiate creator project: "+err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, resp)
}

type executeTaskAgentRequestPayload struct {
	Instructions string `json:"instructions,omitempty"`
	UserID       string `json:"user_id,omitempty"`
	ModelID      string `json:"model_id,omitempty"`
	Provider     string `json:"provider,omitempty"`
}

// handleExecuteTaskAgent executes an AI agent for a specific project task.
// Routes: POST /api/v1/tasks/{id}/execute-agent, POST /api/tasks/{id}/execute-agent
// Aliases: POST /api/projects/tasks/{id}/execute-agent, POST /api/v1/projects/tasks/{id}/execute-agent
func (h *Handler) ExecuteTaskAgent(w http.ResponseWriter, r *http.Request) {
	if h.TaskExecutionEngine == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "task execution engine is not configured")
		return
	}

	taskID := strings.TrimSpace(chi.URLParam(r, "id"))
	if taskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}
	if !db.IsValidUUID(taskID) {
		respondJSONError(w, http.StatusBadRequest, "invalid task uuid format")
		return
	}

	var payload executeTaskAgentRequestPayload
	if r.Body != nil && r.ContentLength > 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload)
	}

	req := creator.ExecuteTaskRequest{
		TaskID:       taskID,
		UserID:       strings.TrimSpace(payload.UserID),
		Instructions: strings.TrimSpace(payload.Instructions),
		ModelID:      strings.TrimSpace(payload.ModelID),
		Provider:     strings.TrimSpace(payload.Provider),
	}

	resp, err := h.TaskExecutionEngine.ExecuteTask(r.Context(), req)
	if err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		if errors.Is(err, creator.ErrMissingGeminiKey) {
			respondJSON(w, http.StatusUnprocessableEntity, map[string]interface{}{
				"status":   "error",
				"code":     "MISSING_GEMINI_KEY",
				"error":    err.Error(),
				"help_url": "/studio/agents",
			})
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to execute task with agent: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, resp)
}
