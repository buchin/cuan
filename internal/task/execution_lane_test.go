package task

import (
	"strings"
	"testing"
)

func TestReadOnlyLaunchRevisionRecognizesObservationStages(t *testing.T) {
	for _, tc := range []struct {
		name     string
		revision string
		want     bool
	}{
		{name: "verification intent", revision: readOnlyIntentScope + VerificationIntentMarker + `{"source_commit":"abc"}`, want: true},
		{name: "quoted marker in execution prose", revision: "Continue the implementation.\n" + VerificationIntentMarker + `{"source_commit":"abc"}`, want: false},
		{name: "quoted marker after basis prose", revision: "Owner continuation basis:\n" + readOnlyIntentScope + VerificationIntentMarker + `{"source_commit":"abc"}`, want: false},
		{name: "live inspection", revision: LiveInspectionMarker + `{"purpose":"current_outcome"}`, want: true},
		{name: "writable implementation", revision: "Implement the approved feature", want: false},
		{name: "empty revision", revision: "", want: false},
		{name: "unrelated mention", revision: "Discuss verification later", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReadOnlyLaunchRevision(tc.revision); got != tc.want {
				t.Fatalf("ReadOnlyLaunchRevision(%q) = %v, want %v", tc.revision, got, tc.want)
			}
		})
	}
}

func TestReadOnlyLaunchMatchSQLUsesExplicitFlag(t *testing.T) {
	sql := ReadOnlyLaunchMatchSQL("l")
	if sql != "(l.read_only = TRUE)" {
		t.Fatalf("lane SQL must use explicit read_only flag, got: %s", sql)
	}
	if !strings.Contains(ReadOnlyAttemptSQL("a"), "task_launches") {
		t.Fatal("attempt classifier must read saved launches")
	}
	if !strings.Contains(HoldsCodeLaneSQL("t"), "execution_category") {
		t.Fatal("code lane rule must still depend on the task category")
	}
}

func TestLaunchPublicationPolicyHonorsReadOnlyFlag(t *testing.T) {
	empty := ""
	item := &Task{ID: "t1", Instructions: "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false"}
	roLaunch := &TaskLaunch{TaskID: "t1", Revision: "plain text", PublicationAuthority: &empty, ReadOnly: true}
	p := launchPublicationPolicy(item, roLaunch, false)
	if !p.ReadOnlyRepository || !p.DenyPush || !p.DenyDeploy {
		t.Fatalf("expected ReadOnly launch flag to restrict repo/push/deploy even without prose banner, got: %+v", p)
	}
	rwLaunch := &TaskLaunch{TaskID: "t1", Revision: "plain text", PublicationAuthority: &empty, ReadOnly: false}
	p2 := launchPublicationPolicy(item, rwLaunch, false)
	if p2.ReadOnlyRepository || p2.DenyPush || p2.DenyDeploy {
		t.Fatalf("expected writable launch to preserve approved scope, got: %+v", p2)
	}
}

func TestObservationSlotKeepsExecutionLaneSeparate(t *testing.T) {
	if !ObservationSlot(true, false) || !ObservationSlot(false, true) {
		t.Fatal("verification and live inspection must use the shared observation slot")
	}
	if ObservationSlot(false, false) {
		t.Fatal("an implementation must keep the exclusive code slot")
	}
}
