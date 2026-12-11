package task

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A plain native-release inspection that dies on a provider quota must gain
// the same single-use capacity continuation as a current-outcome inspection
// (production Menu Media, 2026-12-12: exit-75 native inspection parked
// blocked because every recovery validator refused its shape).
func TestNativeInspectionCapacityRecovery(t *testing.T) {
	for _, scenario := range []string{"valid same target", "valid moved target", "second capacity", "non-quota parent", "stacked reporting", "foreign parent"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			store, item, source, intent, launch := nativeReleaseFixture(t)
			svc := NewService(store, nil)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			saved, err := svc.SaveLaunch(ctx, launch)
			must(err)
			_, err = svc.ClaimLaunch(ctx, time.Now(), "dispatcher", saved.ID)
			must(err)
			att, err := svc.CreateAttempt(ctx, item.ID, "owner", CreateAttemptRequest{RunnerID: "native", AgentName: launch.AgentID, RequestID: launch.RequestID, ExpectedPredecessorID: intent.SourceReviewAttemptID})
			must(err)
			time.Sleep(time.Millisecond)
			now := time.Now().UTC()
			started := att.CreatedAt
			tick := now.Sub(started) / 10
			finished := started.Add(8 * tick)
			zero := 0
			att.RunnerID = "native"
			att.Status = AttemptStatusSucceeded
			att.StartedAt = &started
			att.FinishedAt = &finished
			att.ExitCode = &zero
			must(store.UpdateAttempt(ctx, att))
			target := strings.Repeat("c", 40)
			prep := NativeReleasePreparation{Version: 1, TaskID: item.ID, AttemptID: att.ID, SourceCommit: intent.SourceCommit, TargetCommit: target, InstructionsHash: intent.InstructionsHash, Repository: intent.Repository, TargetBranch: intent.TargetBranch, ManifestHash: intent.ManifestHash}
			delivery := NativeReleaseDelivery{Version: 1, TaskID: item.ID, AttemptID: att.ID, SourceAttemptID: source.ID, SourceCommit: intent.SourceCommit, TargetCommit: target, InstructionsHash: intent.InstructionsHash, Repository: intent.Repository, TargetBranch: intent.TargetBranch, ManifestHash: intent.ManifestHash, ProcessStartedAt: started.Add(3 * tick), ProcessFinishedAt: started.Add(4 * tick)}
			rawPrep, _ := json.Marshal(prep)
			must(store.CreateActivity(ctx, &TaskActivity{ID: "native-release-preparation:" + att.ID, TaskID: item.ID, AttemptID: &att.ID, Author: "cuan-native-release", ActivityType: ActivityNativeReleasePreparation, Message: string(rawPrep), CreatedAt: started.Add(2 * tick)}))
			live := DeploymentReceipt{Version: 1, TaskID: item.ID, AttemptID: att.ID, CommitSHA: target, ReleaseSHA: target, Environment: "production", Health: "healthy"}
			rawLive, _ := json.Marshal(live)
			must(store.CreateActivity(ctx, &TaskActivity{ID: DeploymentReceiptID(item.ID, att.ID, target), TaskID: item.ID, AttemptID: &att.ID, Author: "cuan-deploy", ActivityType: "deployment_verified", Message: string(rawLive), CreatedAt: started.Add(6 * tick)}))
			rawDelivery, _ := json.Marshal(delivery)
			must(store.CreateActivity(ctx, &TaskActivity{ID: "native-release-delivery:" + att.ID, TaskID: item.ID, AttemptID: &att.ID, Author: att.RunnerID, ActivityType: "native_release_delivery", Message: string(rawDelivery), CreatedAt: finished}))

			inspObserved := finished.Add(2 * time.Second)
			plain := LiveInspectionIntent{Purpose: NativeReleaseInspection, SourceAttemptID: att.ID, SourceCommit: intent.SourceCommit, TargetCommit: target, Repository: intent.Repository, OwnerID: intent.OwnerID, RoomID: intent.RoomID, SourceRequestID: intent.SourceRequestID, InstructionsHash: intent.InstructionsHash, ObservedAt: inspObserved}
			if scenario == "second capacity" {
				plain.CapacityRecoveryAttemptID = att.ID
			}
			if scenario == "stacked reporting" {
				plain.ReportingRecoveryAttemptID = att.ID
			}
			rawPlain, _ := json.Marshal(plain)
			inspLaunch := TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, AgentID: item.AssignedAgent, RequestID: plain.RequestID(item.ID), OwnerID: plain.OwnerID, RoomID: plain.RoomID, SourceRequestID: plain.SourceRequestID, InstructionsHash: plain.InstructionsHash, Revision: LiveInspectionMarker + string(rawPlain), CreatedAt: inspObserved.Add(time.Second), AvailableAt: inspObserved.Add(time.Second), ExpiresAt: inspObserved.Add(time.Hour)}
			savedInsp, err := store.SaveLaunch(ctx, inspLaunch)
			must(err)
			if _, err := store.ClaimLaunch(ctx, inspObserved.Add(2*time.Second), "dispatcher", savedInsp.ID); err != nil {
				t.Fatal(err)
			}
			exit75 := 75
			istart := inspObserved.Add(time.Second)
			ifinish := istart.Add(time.Minute)
			inspAtt := &TaskAttempt{ID: attemptRequestID(item.ID, plain.RequestID(item.ID)), TaskID: item.ID, RunnerID: "native", AgentName: item.AssignedAgent, Status: AttemptStatusFailed, ExitCode: &exit75, CreatedAt: istart, StartedAt: &istart, FinishedAt: &ifinish, ErrorMessage: "The AI provider reported a usage limit. The run was stopped; saved work will be continued when capacity is available."}
			if scenario == "non-quota parent" {
				one := 1
				inspAtt.ExitCode = &one
				inspAtt.ErrorMessage = "boom"
			}
			must(store.CreateAttempt(ctx, inspAtt))

			valid := strings.HasPrefix(scenario, "valid")
			if valid {
				if err := ValidateLiveInspectionSource(ctx, store, item, &plain); err != nil {
					t.Fatalf("plain native inspection invalid: %v", err)
				}
			}
			proof := plain
			proof.ReportingRecoveryAttemptID = ""
			proof.CapacityRecoveryAttemptID = inspAtt.ID
			if scenario == "foreign parent" {
				proof.CapacityRecoveryAttemptID = "foreign-attempt"
			}
			if scenario == "second capacity" {
				// The saved parent intent already carries a capacity allowance;
				// keep it in the launch-bound parent by restoring it on proof
				// after the DeepEqual reset path runs through the parent check.
				proof.CapacityRecoveryAttemptID = inspAtt.ID
			}
			proof.ObservedAt = ifinish.Add(time.Second)
			if scenario == "valid moved target" {
				proof.TargetCommit = strings.Repeat("e", 40)
			}
			err = ValidateLiveInspectionSource(ctx, store, item, &proof)
			if valid && err != nil {
				t.Fatalf("native capacity recovery rejected: %v", err)
			}
			if !valid && err == nil {
				t.Fatalf("native capacity recovery accepted invalid scenario %q", scenario)
			}
			rawProof, _ := json.Marshal(proof)
			launch2 := &TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, OwnerID: proof.OwnerID, RoomID: proof.RoomID, SourceRequestID: proof.SourceRequestID, RequestID: proof.RequestID(item.ID), InstructionsHash: proof.InstructionsHash, CreatedAt: proof.ObservedAt, Revision: LiveInspectionMarker + string(rawProof)}
			parsed, parseErr := LiveInspectionForLaunch(item, launch2)
			if parseErr != nil {
				t.Fatalf("capacity intent shape rejected: %v", parseErr)
			}
			if valid && parsed == nil {
				t.Fatal("capacity intent did not parse")
			}
			if valid && proof.PredecessorAttemptID() != inspAtt.ID {
				t.Fatal("capacity proof lost predecessor binding")
			}
		})
	}
}
