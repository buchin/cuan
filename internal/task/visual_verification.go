package task

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

const VisualVerificationScript = "scripts/verify-ui.sh"
const ActivityVisualRecipe = "visual_recipe_bound"
const ActivityVisualVerification = "visual_verification"

type VisualRecipe struct {
	Script       string `json:"script"`
	ScriptHash   string `json:"script_hash"`
	SourceCommit string `json:"source_commit"`
}

func (r *VisualRecipe) Valid() bool {
	return r != nil && r.Script == VisualVerificationScript && validVerificationHash(r.ScriptHash) && fullObjectID(r.SourceCommit)
}

type VisualCapture struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type VisualVerification struct {
	Recipe     VisualRecipe    `json:"recipe"`
	Baseline   string          `json:"baseline"`
	Components []string        `json:"components"`
	Captures   []VisualCapture `json:"captures"`
}

func (v *VisualVerification) Valid() bool {
	if v == nil || !v.Recipe.Valid() || !validVerificationHash(v.Baseline) || len(v.Components) == 0 || len(v.Components) > 32 || len(v.Captures) == 0 || len(v.Captures) > 32 {
		return false
	}
	seen := map[string]bool{}
	for _, component := range v.Components {
		if !visualPath(component) || seen[component] {
			return false
		}
		seen[component] = true
	}
	seen = map[string]bool{}
	for _, capture := range v.Captures {
		if !visualPath(capture.Path) || !strings.HasPrefix(capture.Path, "native-visual/") || !strings.HasSuffix(capture.Path, ".png") || !validVerificationHash(capture.SHA256) || capture.Width < 1 || capture.Height < 1 || capture.Width > 16384 || capture.Height > 16384 || seen[capture.Path] {
			return false
		}
		seen[capture.Path] = true
	}
	return true
}
func visualPath(path string) bool {
	if !filepath.IsLocal(path) || len(path) > 512 || strings.ContainsAny(path, "\\\r\n\t") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, ".") || part == "" {
			return false
		}
	}
	return true
}
func VisualCaptureAttachmentKey(taskID, attemptID string, capture VisualCapture) string {
	// The same delivery identity used by readTaskArtifacts for session files.
	if !validVerificationHash(capture.SHA256) {
		return ""
	}
	return "task-artifact:" + taskID + ":" + attemptID + ":session:" + capture.Path + ":" + capture.SHA256
}

func BoundVisualRecipe(activities []*TaskActivity, taskID, attemptID string) (*VisualRecipe, error) {
	var found *VisualRecipe
	for _, activity := range activities {
		if activity == nil || activity.TaskID != taskID || activity.AttemptID == nil || *activity.AttemptID != attemptID || activity.ActivityType != ActivityVisualRecipe || activity.Author != "coordinator" {
			continue
		}
		var recipe VisualRecipe
		if json.Unmarshal([]byte(activity.Message), &recipe) != nil || !recipe.Valid() || (found != nil && *found != recipe) {
			return nil, ErrInvalidTaskInput
		}
		found = &recipe
	}
	return found, nil
}

func VisualVerificationForAttempt(activities []*TaskActivity, taskID, attemptID, runnerID string) *VisualVerification {
	recipe, err := BoundVisualRecipe(activities, taskID, attemptID)
	if err != nil || recipe == nil {
		return nil
	}
	for _, activity := range activities {
		if activity == nil || activity.TaskID != taskID || activity.AttemptID == nil || *activity.AttemptID != attemptID || activity.Author != runnerID || activity.ActivityType != ActivityVisualVerification {
			continue
		}
		var receipt VisualVerification
		if json.Unmarshal([]byte(activity.Message), &receipt) == nil && receipt.Valid() && receipt.Recipe == *recipe {
			return &receipt
		}
	}
	return nil
}

// IsFrontendUIChangedFile classifies whether a repository path touches frontend/UI
// code or visual verification tooling, excluding documentation and backend files.
func IsFrontendUIChangedFile(path string) bool {
	clean := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(path)), "./")
	if clean == "" {
		return false
	}
	lower := strings.ToLower(clean)
	if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".txt") {
		return false
	}
	if clean == VisualVerificationScript {
		return true
	}
	for _, prefix := range []string{
		"web/src/",
		"web/scripts/",
		"web/public/",
		"frontend/src/",
		"frontend/app/",
		"frontend/pages/",
		"frontend/components/",
		"client/src/",
		"resources/views/",
		"resources/js/",
		"resources/css/",
		"src/components/",
		"src/pages/",
		"src/views/",
		"app/views/",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	switch lower {
	case "web/index.html", "web/vite.config.ts", "web/tailwind.config.js", "web/tailwind.config.ts":
		return true
	}
	for _, ext := range []string{".tsx", ".jsx", ".css", ".scss", ".sass", ".less", ".html", ".htm", ".vue", ".svelte", ".astro", ".blade.php", ".ejs", ".hbs", ".pug", ".twig"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// HasFrontendUIChanges reports whether any changed repository path touches frontend/UI.
func HasFrontendUIChanges(paths []string) bool {
	for _, p := range paths {
		if IsFrontendUIChangedFile(p) {
			return true
		}
	}
	return false
}

// FrontendUIChangedFiles returns the subset of paths that touch frontend/UI.
func FrontendUIChangedFiles(paths []string) []string {
	var out []string
	for _, p := range paths {
		if IsFrontendUIChangedFile(p) {
			out = append(out, filepath.ToSlash(strings.TrimSpace(p)))
		}
	}
	return out
}
