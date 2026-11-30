package agent

import "strings"

// ModelDisplayName returns the owner-facing name of a model id.
//
// A reply attribution must read as a product name ("Gemini 3.8 Flash"), not as
// a routing id and never as a harness name. The provider's own catalog label is
// the most accurate source; when the catalog has not been probed or the endpoint
// has no catalog, the id is humanized so attribution is still readable instead
// of exposing routing internals to the owner.
func ModelDisplayName(provider, modelID string) string {
	id := strings.TrimSpace(modelID)
	// A profile-qualified id is "provider#model"; the part after the hash is the
	// model that actually runs.
	if i := strings.Index(id, "#"); i != -1 {
		id = strings.TrimSpace(id[i+1:])
	}
	id = strings.TrimPrefix(id, "models/")
	if id == "" {
		return ""
	}
	if models, ok := DefaultCatalogCache().Get(provider); ok {
		// Prefer an exact id/name match before alias normalization: aliases fold
		// several tiers together, and an exact hit names the tier that ran.
		for _, m := range models {
			if m.ID != id && m.Name != id && strings.TrimPrefix(m.Name, "models/") != id {
				continue
			}
			if name := strings.TrimSpace(m.DisplayName); name != "" {
				return name
			}
			if name := strings.TrimSpace(m.Name); name != "" {
				return HumanizeModelID(strings.TrimPrefix(name, "models/"))
			}
		}
		for _, m := range models {
			if NormalizeModelAlias(m.ID) != NormalizeModelAlias(id) {
				continue
			}
			if name := strings.TrimSpace(m.DisplayName); name != "" {
				return name
			}
		}
	}
	return HumanizeModelID(id)
}

// HarnessDisplayName is the owner-facing name of the runtime that serves a brain.
// It is the fallback attribution when the route names no model (Auto), so the
// owner learns which brain answered without being told what a harness is.
func HarnessDisplayName(provider string) string {
	switch NormalizeProviderKey(provider) {
	case "agy", "google":
		return "Antigravity"
	case "claude", "anthropic":
		return "Claude"
	case "opencode":
		return "OpenCode"
	case "codex", "openai":
		return "Codex"
	case "commandcode":
		return "CommandCode"
	default:
		return strings.TrimSpace(provider)
	}
}

// HumanizeModelID turns a provider model id into a label a nondeveloper can read:
// "gemini-3.8-flash-medium" -> "Gemini 3.8 Flash Medium". It keeps the version
// numbers intact and only fixes brand acronyms; it never invents a name the id
// does not contain.
func HumanizeModelID(id string) string {
	id = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), "models/"))
	if id == "" {
		return ""
	}
	parts := strings.FieldsFunc(id, func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == ':'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		switch strings.ToLower(part) {
		case "gpt":
			out = append(out, "GPT")
		case "oss":
			out = append(out, "OSS")
		case "glm":
			out = append(out, "GLM")
		case "ai":
			out = append(out, "AI")
		case "deepseek":
			out = append(out, "DeepSeek")
		case "openai":
			out = append(out, "OpenAI")
		case "llama":
			out = append(out, "Llama")
		case "qwen":
			out = append(out, "Qwen")
		default:
			out = append(out, strings.ToUpper(part[:1])+part[1:])
		}
	}
	return strings.Join(out, " ")
}
