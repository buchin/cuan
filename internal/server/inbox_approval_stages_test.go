package server

import (
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// The approval payload must support what the prompt asks for.
func TestApprovalParserAcceptsDeclaredStages(t *testing.T) {
	content := "Plan ready.\n\n```cuan-approval\n" +
		`{"title":"Fix landing hero","description":"Adjust the hero copy.","project_id":"p1","required_stages":["implement","verify"]}` +
		"\n```"
	plan := parseInboxApprovalPlan(content)
	if plan == nil {
		t.Fatal("declared stages were rejected")
	}
	if len(plan.RequiredStages) != 2 || plan.RequiredStages[0] != "implement" || plan.RequiredStages[1] != "verify" {
		t.Fatalf("stages not preserved: %v", plan.RequiredStages)
	}
}

// An explicit empty declaration must survive parsing as "declared, nothing
// implied" rather than collapsing into "not declared".
func TestApprovalParserKeepsEmptyDeclaration(t *testing.T) {
	content := "Audit only.\n\n```cuan-approval\n" +
		`{"title":"Audit","description":"Read-only audit.","project_id":"p1","required_stages":[]}` +
		"\n```"
	plan := parseInboxApprovalPlan(content)
	if plan == nil {
		t.Fatal("empty stage declaration was rejected")
	}
	if plan.RequiredStages == nil {
		t.Fatal("empty declaration collapsed into undeclared")
	}
	if len(plan.RequiredStages) != 0 {
		t.Fatalf("unexpected stages: %v", plan.RequiredStages)
	}
}

// A typo must be rejected, not silently dropped, or the owner would believe
// they approved publication that never happens.
func TestApprovalParserRejectsUnknownStage(t *testing.T) {
	content := "Plan.\n\n```cuan-approval\n" +
		`{"title":"Deploy","description":"Publish it.","project_id":"p1","required_stages":["deploy"]}` +
		"\n```"
	if plan := parseInboxApprovalPlan(content); plan != nil {
		t.Fatalf("unknown stage accepted: %v", plan.RequiredStages)
	}
}

func TestApprovalParserAcceptsExecutionCategoryAndDerivesFromStages(t *testing.T) {
	content := "Plan.\n\n```cuan-approval\n" +
		`{"title":"Audit infrastructure","description":"Audit only","project_id":"p1","execution_category":"readonly","required_stages":[]}` +
		"\n```"
	plan := parseInboxApprovalPlan(content)
	if plan == nil || plan.ExecutionCategory != "readonly" {
		t.Fatalf("expected readonly execution category, got %+v", plan)
	}

	// Implicit code derivation when implement stage is declared without explicit category
	content2 := "Plan.\n\n```cuan-approval\n" +
		`{"title":"Perbaikan antarmuka","description":"Perbaiki tombol","project_id":"p1","required_stages":["implement"]}` +
		"\n```"
	plan2 := parseInboxApprovalPlan(content2)
	if plan2 == nil || plan2.ExecutionCategory != "code" {
		t.Fatalf("expected code execution category derived from implement stage, got %+v", plan2)
	}

	content3 := "Plan.\n\n```cuan-approval\n" +
		`{"title":"Daily Ship Log approval","description":"Prepare an Inbox approval proposal to post the Daily Ship Log to dev-null.sh; do not post until the Owner approves.","project_id":"p1","execution_category":"ops","required_stages":["verify","publish"]}` +
		"\n```"
	plan3 := parseInboxApprovalPlan(content3)
	if plan3 == nil || plan3.ExecutionCategory != task.ExecutionCategoryOps {
		t.Fatalf("expected explicit ops execution category to be preserved, got %+v", plan3)
	}
}
