package inboxtool

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxmcp"
	"github.com/buchin/cuan/internal/server/taskoutput"
	"github.com/buchin/cuan/internal/terminal"
)

var (
	privateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----`)
	sensitiveFile   = regexp.MustCompile(`(?i)(^|[/\\"\s])(?:\.env(?:[.\/\\"\s]|$)|\.(?:ssh|cuan|gemini|claude|codex|antigravity)[/\\]|credentials(?:[.\/\\"\s]|$)|(?:oauth[^/\\]*|auth|mcp_config)\.json)`)
	credentialLine  = regexp.MustCompile(`(?im)^.*(?:password|passwd|secret|token|key|credential|authorization|cookie|database_url)[a-z0-9_]*\s*["']?\s*[:=].*$`)
)

// Recorder captures redacted, bounded tool_info excerpts for owner timelines.
type Recorder struct {
	Secrets      []string
	Workspace    string
	Steps        map[int]map[string]string
	Private      map[int]bool
	AllowedTools map[string]bool
	CleanName    func(string) string
	IsSafeTool   func(string) bool
}

// SensitiveDetailKey reports whether key carries sensitive credential data.
func SensitiveDetailKey(key string) bool {
	return terminal.IsSensitiveKey(key) || strings.EqualFold(key, "COMMAND_CODE_API_KEY") || strings.EqualFold(key, "cookie")
}

// NewRecorder creates a Recorder populated with process-level secret values.
func NewRecorder(workspace string, cleanName func(string) string, isSafeTool func(string) bool) *Recorder {
	r := &Recorder{
		Workspace:  workspace,
		Steps:      map[int]map[string]string{},
		Private:    map[int]bool{},
		CleanName:  cleanName,
		IsSafeTool: isSafeTool,
	}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && SensitiveDetailKey(key) && len(value) >= 4 {
			r.Secrets = append(r.Secrets, value)
		}
	}
	return r
}

func (r *Recorder) sanitize(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for label, item := range v {
			if !strings.EqualFold(label, "key") && !strings.EqualFold(label, "name") {
				continue
			}
			if name, ok := item.(string); ok && SensitiveDetailKey(name) {
				for field := range v {
					if strings.EqualFold(field, "value") {
						v[field] = "[REDACTED]"
					}
				}
			}
		}
		for key, item := range v {
			if SensitiveDetailKey(key) {
				v[key] = "[REDACTED]"
			} else {
				v[key] = r.sanitize(item)
			}
		}
	case []any:
		for i := range v {
			v[i] = r.sanitize(v[i])
		}
	case string:
		var nested any
		if len(v) < 65536 && json.Unmarshal([]byte(v), &nested) == nil {
			switch nested.(type) {
			case map[string]any, []any:
				encoded, _ := json.MarshalIndent(r.sanitize(nested), "", "  ")
				return string(encoded)
			}
		}
		v = privateKeyBlock.ReplaceAllString(v, "[REDACTED PRIVATE KEY]")
		v = agent.MaskSecrets(v, r.Secrets)
		v = credentialLine.ReplaceAllString(v, "[Credential-bearing line redacted]")
		v = taskoutput.OutputANSI.ReplaceAllString(v, "")
		if r.Workspace != "" {
			v = strings.ReplaceAll(v, strings.TrimRight(r.Workspace, "/")+"/", "")
		}
		return strings.Map(func(c rune) rune {
			if unicode.IsControl(c) && c != '\n' && c != '\t' {
				return -1
			}
			return c
		}, v)
	}
	return value
}

// Observe records sanitized input/output/error sections for an allowed tool call.
func (r *Recorder) Observe(index int, tool string, info map[string]json.RawMessage) {
	clean := tool
	if r.CleanName != nil {
		clean = r.CleanName(tool)
	}
	safe := false
	if r.IsSafeTool != nil {
		safe = r.IsSafeTool(tool)
	}
	allowed := safe || (r.AllowedTools != nil && (r.AllowedTools[clean] || r.AllowedTools[tool]))
	if !allowed || clean == "finish" || len(info) == 0 {
		return
	}
	if r.Steps[index] == nil {
		if len(r.Steps) >= 24 {
			return
		}
		r.Steps[index] = map[string]string{}
	}
	for _, section := range []struct {
		label string
		keys  []string
	}{
		{"Input", []string{"parameters", "arguments", "input"}},
		{"Output", []string{"output", "result"}},
		{"Error", []string{"error"}},
	} {
		for _, key := range section.keys {
			raw := info[key]
			if len(raw) == 0 || string(raw) == "null" {
				continue
			}
			if section.label == "Input" && sensitiveFile.Match(raw) {
				r.Private[index] = true
			}
			if len(raw) > 65536 {
				r.Steps[index][section.label] = fmt.Sprintf("[Too large to retain: %d bytes]", len(raw))
				break
			}
			var value any
			if json.Unmarshal(raw, &value) != nil {
				continue
			}
			value = r.sanitize(value)
			text, ok := value.(string)
			if !ok {
				encoded, _ := json.MarshalIndent(value, "", "  ")
				text = string(encoded)
			}
			chars := []rune(strings.TrimSpace(text))
			if len(chars) > 2000 {
				text = string(chars[:2000]) + "\n[Excerpt truncated]"
			}
			r.Steps[index][section.label] = text
			break
		}
	}
}

// Body returns the formatted sanitized sections for step index.
func (r *Recorder) Body(index int) string {
	parts := []string{}
	for _, key := range []string{"Input", "Output", "Error"} {
		if text := r.Steps[index][key]; text != "" {
			if r.Private[index] {
				if key == "Input" {
					text = "[Sensitive file reference withheld]"
				} else {
					text = "[Sensitive file contents not retained]"
				}
			}
			parts = append(parts, key+"\n"+text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// VisibleToolText redacts internal checkpoints and sensitive file references.
func VisibleToolText(kind, text string) string {
	if kind == inboxmcp.TaskCheckpointKind {
		return ""
	}
	if !strings.HasPrefix(kind, "runtime_tool_") {
		return text
	}
	heading, body, ok := strings.Cut(text, "\n\n")
	if ok && sensitiveFile.MatchString(body) {
		return heading + "\n\n[Sensitive file details withheld]"
	}
	return text
}

// VisibleSteps filters and redacts steps for owner projections.
func VisibleSteps(steps []db.InboxStep) []db.InboxStep {
	visible := make([]db.InboxStep, 0, len(steps))
	for _, step := range steps {
		step.Text = VisibleToolText(step.Kind, step.Text)
		if step.Text == "" {
			continue
		}
		visible = append(visible, step)
	}
	return visible
}

// OwnerVisibleRequest returns a copy of request with steps projected safely.
func OwnerVisibleRequest(request db.InboxRequest) db.InboxRequest {
	request.Steps = VisibleSteps(request.Steps)
	return request
}
