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

// IsFrontendUIChangedFile reports whether a changed file can affect the rendered
// product UI and therefore requires browser-visual verification. It is a narrow,
// deterministic classifier over repo paths (not task text). Backend/Go, docs,
// tests, and workflow-only changes stay out; web UI source and its build/runtime
// config stay in.
func IsFrontendUIChangedFile(name string) bool {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasPrefix(name, "../") || filepath.IsAbs(name) {
		return false
	}
	switch name {
	case "web/package.json", "web/package-lock.json", "web/pnpm-lock.yaml", "web/yarn.lock",
		"web/index.html", "web/vite.config.ts", "web/vite.config.js", "web/tailwind.config.js", "web/tailwind.config.ts",
		"web/postcss.config.js", "web/postcss.config.cjs", "web/tsconfig.json", "web/tsconfig.app.json":
		return true
	// The Mermaid loader family feeds the diagrams visual area: the Vite
	// plugin serving the lazy asset, its __CUAN_MERMAID_URL__ declaration,
	// and the browser-check fixture that builds the real diagram surfaces.
	// Keep this exact list in sync with MERMAID_LOADER_FILES in
	// web/scripts/ui-visual-areas.mjs. These pass through before the
	// generic web/scripts exclusion below; unrelated scripts stay out.
	case "web/mermaid-assets.ts", "web/src/vite-env.d.ts",
		"web/scripts/check-mermaid.mjs", "web/scripts/mermaid-browser-checks.mjs":
		return true
	}
	if !strings.HasPrefix(name, "web/") {
		return false
	}
	// Tests/fixtures/scripts under web do not render product UI by themselves.
	if strings.Contains(name, "/tests/") || strings.Contains(name, "/__tests__/") || strings.Contains(name, "/scripts/") || strings.Contains(name, "/fixtures/") {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".ts", ".tsx", ".js", ".jsx", ".css", ".scss", ".sass", ".less", ".html", ".svg":
		return true
	default:
		return false
	}
}

// FrontendUIChangedFiles returns the deduplicated subset of paths that touch frontend/UI.
func FrontendUIChangedFiles(paths []string) []string {
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, name := range paths {
		name = strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(name, "\\", "/")), "./")
		if name == "" || seen[name] || !IsFrontendUIChangedFile(name) {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// HasFrontendUIChanges reports whether any changed repository path touches frontend/UI.
func HasFrontendUIChanges(paths []string) bool {
	return len(FrontendUIChangedFiles(paths)) > 0
}
