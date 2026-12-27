package task

import (
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"regexp"
	"strings"
)

// Initial metadata is local and deterministic; callers pass explicit priority
// and execution_category instead of relying on language-specific wordlists.
func inferPrompt(prompt string) (string, string) {
	text := strings.TrimSpace(prompt)
	line := strings.SplitN(text, "\n", 2)[0]
	line = strings.TrimSpace(strings.TrimLeft(line, "#* -\t"))
	if line == "" {
		line = text
	}
	runes := []rune(line)
	if len(runes) > 110 {
		line = string(runes[:107]) + "…"
	}
	return line, PriorityNormal
}

// NormalizeExecutionCategory cleans and validates an execution category, returning "code", "ops", or "readonly".
// Returns empty string if the input is not a recognized category.
func NormalizeExecutionCategory(val string) string {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case ExecutionCategoryCode:
		return ExecutionCategoryCode
	case ExecutionCategoryOps:
		return ExecutionCategoryOps
	case ExecutionCategoryReadOnly, "read_only", "read-only":
		return ExecutionCategoryReadOnly
	default:
		return ""
	}
}

// Data/account actions do not become source work merely because their project
// has a repository. An explicit implementation/schema change still wins.
var accountOperation = regexp.MustCompile(`(?i)\b(grant (access|permission|entitlement)|revoke (access|permission)|activate (access|subscription)|assign membership|aktifkan akses|aktivasi (akses|hak akses)|berikan (akses|hak akses)|pemberian (akses|hak akses)|cabut (akses|hak akses)|nonaktifkan akses)\b`)
var operationProhibition = regexp.MustCompile(`(?i)\b(?:jangan|dilarang|tanpa|tidak|do not|don't|must not|never|no)\b[^\n.!?]{0,400}`)
var sourceChangeForOperation = regexp.MustCompile(`(?i)\b(implement|build|create|change|modify|add|update|fix|refactor|implementasi|implementasikan|buat|ubah|tambahkan|perbaiki)\b[^\n.]{0,60}\b(code|source|kode|schema|migration|controller|endpoint|api|frontend|backend|middleware|component|komponen|feature|fitur)\b`)

// scopeConstrainedCategory applies only explicit structured scope boundaries
// (such as a standalone artifact workspace), never prose wordlists.
func scopeConstrainedCategory(title, instructions, category string) string {
	_ = title
	if executionpolicy.StandaloneArtifactWork(instructions) {
		return ExecutionCategoryOps
	}
	return category
}

// InferExecutionCategoryWithStages determines the execution lane from explicit
// structured signals only (required stages and structured policy contracts).
// It never guesses from prose wordlists so behavior stays identical across all
// languages for OSS users.
func InferExecutionCategoryWithStages(title, instructions string, requiredStages []string) string {
	for _, stage := range requiredStages {
		if strings.EqualFold(strings.TrimSpace(stage), "implement") {
			return ExecutionCategoryCode
		}
	}
	return InferExecutionCategory(title, instructions)
}

// stripInferenceNonScope removes embedded conversation history and the managed
// delegation boilerplate footer before lane inspection.
func stripInferenceNonScope(instructions string) string {
	activePhase := ""
	if idx := strings.Index(instructions, "\n\nActive Phase:"); idx >= 0 {
		activePhase = instructions[idx:]
		instructions = instructions[:idx]
	}
	for _, marker := range []string{
		"\n## Authoritative Conversation History",
		"\nReport actual progress and verification evidence.",
	} {
		if idx := strings.Index(instructions, marker); idx >= 0 {
			instructions = instructions[:idx]
		}
	}
	return instructions + activePhase
}

// InferExecutionCategory returns the default execution lane using only explicit
// structured policy contracts (never language-specific keyword/wordlist guessing).
// Callers must pass an explicit execution_category for ops or readonly work.
func InferExecutionCategory(title, instructions string) string {
	_ = title
	instructions = stripInferenceNonScope(project.TaskScopeInstructions(instructions))
	if executionpolicy.StandaloneArtifactWork(instructions) {
		return ExecutionCategoryOps
	}
	if executionpolicy.ExplicitReadOnlyContract(instructions) {
		return ExecutionCategoryReadOnly
	}
	return ExecutionCategoryCode
}

// IsSchemaMigrationPrompt is kept for caller compatibility; schema migration
// serialization is driven by explicit project/task structure rather than
// language-specific wordlists.
func IsSchemaMigrationPrompt(title, instructions string) bool {
	_, _ = title, instructions
	return false
}

// IsTaskSchemaMigration checks if a task is a schema migration task.
// Only tasks in the code lane (or uncategorized) can be schema migrations; ops and readonly tasks never alter DDL schema.
func IsTaskSchemaMigration(t *Task) bool {
	if t == nil {
		return false
	}
	cat := NormalizeExecutionCategory(t.ExecutionCategory)
	if cat != "" && cat != ExecutionCategoryCode {
		return false
	}
	return IsSchemaMigrationPrompt(t.Title, t.Instructions)
}

// Scope, not a historical lane default, identifies existing account-data work.
// This is a restriction on repository work, never permission for a new effect.
func IsAccountOperation(title, instructions string) bool {
	scope := project.TaskScopeInstructions(instructions)
	return InferExecutionCategory(title, scope) == ExecutionCategoryOps && accountOperation.MatchString(operationProhibition.ReplaceAllString(strings.ToLower(title+"\n"+scope), " "))
}

var accountSupportIdentity = regexp.MustCompile(`(?i)\b(akun|account|customer|member|pelanggan|pengguna)\b`)
var accountSupportAuthentication = regexp.MustCompile(`(?i)\b(login|log in|sign in|authentication|autentikasi)\b`)
var repoChangeForOperation = regexp.MustCompile(`(?i)\b(?:buat|create|init|inisialisasi|push|connect|konek|sambung|hubungkan)\b[^\n.]{0,40}\b(?:repo|repositori|repository|github|branch|origin)\b|\b(?:gh\s+repo|git\s+push|git\s+init|repo_url)\b`)

// Operational login diagnosis shares account-outcome verification, never the
// source-publication pipeline. Require the saved ops lane so historical code
// sessions retain their original authority and evidence requirements.
func IsAccountOutcome(t *Task) bool {
	if t == nil {
		return false
	}
	// An explicit machine-readable writable/push contract (allow_push=true,
	// read_only_repository=false) is authoritative: wording like "Aktifkan
	// Akses Langsung Pasca-DP" in a code task title must never downgrade it
	// into a read-only account-operation lock (production: msg_815da998).
	if executionpolicy.HasExplicitPushGrant(t.Instructions) {
		return false
	}
	if IsAccountOperation(t.Title, t.Instructions) {
		return true
	}
	if t.ExecutionCategory != ExecutionCategoryOps && t.ExecutionCategory != ExecutionCategoryReadOnly {
		return false
	}
	return SupportsAccountOutcomeInspection(t)
}

// Inspection eligibility does not change a saved execution lane or its write
// permissions. Legacy account-support work may observe the actual outcome
// without accepting or publishing incidental retained source.
func SupportsAccountOutcomeInspection(t *Task) bool {
	if t == nil {
		return false
	}
	if executionpolicy.HasExplicitPushGrant(t.Instructions) {
		return false
	}
	if IsAccountOperation(t.Title, t.Instructions) {
		return true
	}
	scope := operationProhibition.ReplaceAllString(t.Title+"\n"+project.TaskScopeInstructions(t.Instructions), " ")
	return accountSupportIdentity.MatchString(scope) && accountSupportAuthentication.MatchString(scope) && !sourceChangeForOperation.MatchString(scope) && !repoChangeForOperation.MatchString(scope) && !IsSchemaMigrationPrompt(t.Title, scope)
}
