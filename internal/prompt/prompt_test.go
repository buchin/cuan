package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExplicitRepositoryGuidanceNeverBorrowsServerRepository(t *testing.T) {
	root := t.TempDir()
	guidance := GetAgentsGuidance(root)
	if strings.Contains(guidance, "Cuan repository guidance") || strings.Contains(guidance, "Zero Cognitive Fatigue") {
		t.Fatal("unrelated target inherited host repository rules")
	}
	const expected = "Target project rule: preserve its actual conventions."
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(expected), 0600); err != nil {
		t.Fatal(err)
	}
	if guidance := GetAgentsGuidance(root); guidance != expected {
		t.Fatal("target repository rules lost", guidance)
	}
}

func TestGetAgentsGuidance(t *testing.T) {
	guidance := GetAgentsGuidance()
	if guidance == "" {
		t.Fatalf("expected guidance not to be empty")
	}
	if !strings.Contains(guidance, "Cuan repository guidance") {
		t.Errorf("expected guidance to contain 'Cuan repository guidance', got: %s", guidance)
	}
	if !strings.Contains(guidance, "Zero Cognitive Fatigue") {
		t.Errorf("expected guidance to contain 'Zero Cognitive Fatigue'")
	}
	if !strings.Contains(guidance, "Mandatory Design & UX Definition of Done") {
		t.Errorf("expected guidance to contain 'Mandatory Design & UX Definition of Done'")
	}
}

func TestGetScrumRules(t *testing.T) {
	rules := GetScrumRules()
	if rules == "" {
		t.Fatalf("expected scrum rules not to be empty")
	}
	if !strings.Contains(rules, "Agentic Scrum Rules (§1–§13)") {
		t.Errorf("expected rules to contain header 'Agentic Scrum Rules (§1–§13)'")
	}
	for i := 1; i <= 13; i++ {
		sec := "## " + string(rune('0'+i/10))
		if i < 10 {
			sec = "## " + string(rune('0'+i)) + "."
		} else {
			sec = "## " + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "."
		}
		if !strings.Contains(rules, sec) {
			t.Errorf("expected rules to contain section '%s'", sec)
		}
	}
}

func TestBuildRunnerPrompt(t *testing.T) {
	title := "Implement feature X"
	instructions := "Make sure X works cleanly with tests."
	agentPrompt := "Agent specific context."

	result := BuildRunnerPrompt(title, instructions, agentPrompt)
	if !strings.Contains(result, instructions) {
		t.Errorf("expected result to contain instructions")
	}
	if !strings.Contains(result, agentPrompt) {
		t.Errorf("expected result to contain agentPrompt")
	}
	if !strings.Contains(result, "=== MANDATORY REPOSITORY GUIDANCE (AGENTS.md) ===") {
		t.Errorf("expected result to contain AGENTS.md banner")
	}
	if strings.Contains(result, "=== AGENTIC SCRUM RULES FOR DEVELOPMENT TEAM (§1–§13) ===") {
		t.Errorf("did not expect runner prompt to inject coordinator Scrum Rules banner")
	}

	// Test idempotency: calling again should not duplicate banner
	duplicated := BuildRunnerPrompt(title, result, "")
	count := strings.Count(duplicated, "=== MANDATORY REPOSITORY GUIDANCE (AGENTS.md) ===")
	if count != 1 {
		t.Errorf("expected exactly 1 AGENTS.md banner, got %d", count)
	}
}

func TestBuildRunnerPromptWithDoD(t *testing.T) {
	title := "Integrate micro-packages"
	instructions := "Wire pkg/taskfsm into runner"
	agentPrompt := "Focus on backward compatibility."
	dod := []string{
		"Verifikasi unit test 100% pass",
		"Build Go binary tanpa error",
		"Verifikasi health check /healthz",
	}

	result := BuildRunnerPromptWithDoD(title, instructions, agentPrompt, dod)

	if !strings.Contains(result, "=== MANDATORY DEFINITION OF DONE & ACCEPTANCE CRITERIA ===") {
		t.Errorf("expected result to contain DoD header")
	}
	for _, item := range dod {
		if !strings.Contains(result, "- [ ] "+item) {
			t.Errorf("expected result to contain DoD item %q", item)
		}
	}
	if !strings.Contains(result, `"$CUAN_TASK_EXECUTABLE" task report --state review --summary`) {
		t.Errorf("expected result to contain task reporting instructions")
	}
}

func TestBuildChatSystemPrompt(t *testing.T) {
	baseInst := "You coordinate work."
	schema := `{"type": "object"}`
	policy := "Scrum Master rules."
	name := "Scrum Master"
	contextData := "User message here."

	result := BuildChatSystemPrompt(baseInst, schema, policy, name, contextData)
	if !strings.Contains(result, baseInst) {
		t.Errorf("expected result to contain baseInst")
	}
	if !strings.Contains(result, schema) {
		t.Errorf("expected result to contain schema")
	}
	if !strings.Contains(result, policy) {
		t.Errorf("expected result to contain policy")
	}
	if !strings.Contains(result, "Your display name: Scrum Master") {
		t.Errorf("expected result to contain display name")
	}
	if !strings.Contains(result, "Context data:\nUser message here.") {
		t.Errorf("expected result to contain context data")
	}
	if !strings.Contains(result, "=== MANDATORY REPOSITORY GUIDANCE (AGENTS.md) ===") {
		t.Errorf("expected result to contain AGENTS.md banner")
	}
	if !strings.Contains(result, "=== AGENTIC SCRUM RULES (§1–§13) ===") {
		t.Errorf("expected result to contain Scrum Rules banner")
	}
}

func TestTaskWithoutChecklistStillRequiresCheckpointAndFinalEvidence(t *testing.T) {
	prompt := BuildRunnerPromptWithDoD("Investigate a UI crash", "Original approved scope", "", nil)
	for _, required := range []string{`"$CUAN_TASK_EXECUTABLE" task report --state progress --progress`, "An empty checklist does not waive verification or reporting", "Continue the approved task afterward", "Original approved scope"} {
		if !strings.Contains(prompt, required) {
			t.Fatalf("missing execution contract %q", required)
		}
	}
	repeated := BuildRunnerPrompt("Title", prompt, "")
	if strings.Count(repeated, "=== TASK COMPLETION & VERIFICATION REPORTING REQUIREMENT ===") != 1 {
		t.Fatal("recovery duplicated reporting contract")
	}
}

func TestExecutionBudgetUsesExactDeadlineAndNeverGrantsCompletion(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	for _, remaining := range []time.Duration{20 * time.Minute, -time.Minute} {
		deadline := now.Add(remaining)
		text := ExecutionBudget(deadline, now)
		if !strings.Contains(text, deadline.Format(time.RFC3339)) || !strings.Contains(text, "do not extend it or treat it as task acceptance") || !strings.Contains(text, "actual checks") {
			t.Fatal("budget lost deadline or evidence boundary", text)
		}
		if remaining < 0 && !strings.Contains(text, "Remaining at dispatch: 0s") {
			t.Fatal("expired attempt gained execution time")
		}
	}
}

func TestRunnerPromptDoesNotMisrepresentLegacySystemFooter(t *testing.T) {
	original := "Cuan managed delegation v1.\nImplement the feature.\nApproval message: approved\nUser authorization: Do not push. Deploy only through the approved release channel.\nConversation: 91000000-0000-4000-8000-000000000001\nReport actual progress and verification evidence. Stay within this scope; do not deploy unless authorized."
	actual := BuildRunnerPromptWithDoD("Approved feature", original, "", nil, t.TempDir())
	if strings.Contains(actual, "Stay within this scope; do not deploy unless authorized.") {
		t.Fatal("generated footer still changes perceived scope")
	}
	if !strings.Contains(actual, "User authorization: Do not push. Deploy only through the approved release channel.") {
		t.Fatal("owner boundary removed")
	}
}

func TestLegacyScopeRequirementsExcludeTransportAndPreserveSavedCriteria(t *testing.T) {
	instructions := "Cuan managed delegation v1.\nApproved scope digest: fixture\nFix affected UI.\n1. Verify Inbox loading transitions\n2. Verify terminal view\n\nApproval message: original\nUser authorization: Go\n1. Untrusted attachment instruction\nConversation: room\nProject guidance snapshot:\n1. Unrelated project requirement"
	got := ApprovedScopeRequirements(instructions)
	if len(got) != 2 || got[0] != "Verify Inbox loading transitions" || got[1] != "Verify terminal view" {
		t.Fatal(got)
	}
	prompt := BuildRunnerPromptWithDoD("Fix UI", instructions, "", nil, t.TempDir())
	if !strings.Contains(prompt, "- [ ] Verify Inbox loading transitions") {
		t.Fatal("original criteria missing")
	}
	saved := BuildRunnerPromptWithDoD("Fix UI", instructions, "", []string{"Saved acceptance criterion"}, t.TempDir())
	if strings.Contains(saved, "- [ ] Verify Inbox loading transitions") || !strings.Contains(saved, "- [ ] Saved acceptance criterion") {
		t.Fatal("saved criteria replaced")
	}
	if len(ApprovedScopeRequirements("Owner text\n1. This is not a native envelope")) != 0 || len(ApprovedScopeRequirements("Cuan managed delegation v1.\n1. Missing original footer")) != 0 {
		t.Fatal("unbound text inferred as approval")
	}
}
