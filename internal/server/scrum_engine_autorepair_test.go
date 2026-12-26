package server

import (
	"errors"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestShouldAutoRepairDeployDependencyFailure(t *testing.T) {
	base := func() *task.TaskDetailResponse {
		return &task.TaskDetailResponse{
			Task: task.Task{
				ID:           "t1",
				ProjectID:    "p1",
				SourceRoomID: "room1",
				Status:       task.TaskStatusReview,
			},
		}
	}

	if !shouldAutoRepairDeployDependencyFailure(base(), errors.New("deploy script failed: vendor/bin/dep: No such file or directory")) {
		t.Fatal("expected auto-repair for missing vendor/bin/dep")
	}
	if !shouldAutoRepairDeployDependencyFailure(base(), errors.New("sh: 1: tsc: not found")) {
		t.Fatal("expected auto-repair for missing tsc")
	}

	alreadyNote := base()
	alreadyNote.CompleteNote = "prior failure " + autoRepairDeployMarker
	if shouldAutoRepairDeployDependencyFailure(alreadyNote, errors.New("sh: 1: tsc: not found")) {
		t.Fatal("expected anti-loop guard to skip when marker already in CompleteNote")
	}

	alreadyInstr := base()
	alreadyInstr.Instructions = "fix deploy " + autoRepairDeployMarker
	if shouldAutoRepairDeployDependencyFailure(alreadyInstr, errors.New("sh: 1: tsc: not found")) {
		t.Fatal("expected anti-loop guard to skip when marker already in Instructions")
	}

	if shouldAutoRepairDeployDependencyFailure(base(), errors.New("HTTP 401 authentication failed")) {
		t.Fatal("expected auth failures to stay blocked")
	}

	noRoom := base()
	noRoom.SourceRoomID = ""
	if shouldAutoRepairDeployDependencyFailure(noRoom, errors.New("sh: 1: tsc: not found")) {
		t.Fatal("expected tasks without SourceRoomID to skip auto-repair")
	}

	done := base()
	done.Status = task.TaskStatusDone
	if shouldAutoRepairDeployDependencyFailure(done, errors.New("sh: 1: tsc: not found")) {
		t.Fatal("expected done tasks to skip auto-repair")
	}
}
