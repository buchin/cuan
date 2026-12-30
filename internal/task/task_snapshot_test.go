package task

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/buchin/cuan/internal/project"
)

type plainProjectFinder struct {
	p *project.ProjectResponse
}

func (f plainProjectFinder) Get(context.Context, string) (*project.ProjectResponse, error) {
	return f.p, nil
}

type stubGuidanceSnapshotter struct {
	called bool
	gotID  string
}

func (s *stubGuidanceSnapshotter) SnapshotTaskGuidance(instructions string, p *project.ProjectResponse) (string, error) {
	s.called = true
	if p != nil {
		s.gotID = p.ID
	}
	return instructions + "\n<!-- snapshot-protected -->", nil
}

func TestCreateTaskUsesConfiguredGuidanceSnapshotter(t *testing.T) {
	finder := plainProjectFinder{
		p: &project.ProjectResponse{
			ID:       "proj_1",
			Name:     "Cuan",
			Metadata: json.RawMessage(`{"cuan_encrypted_environment":{"NEW_VPS_SSH_PRIVATE_KEY":"ciphertext"}}`),
		},
	}
	snapshotter := &stubGuidanceSnapshotter{}
	svc := NewService(NewMemoryStore(), finder)
	svc.SetProjectGuidanceSnapshotter(snapshotter)

	created, err := svc.CreateTask(context.Background(), "owner", CreateTaskRequest{
		Title:        "Test encrypted env snapshot",
		Instructions: "Check SSH connection.",
		ProjectID:    "proj_1",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if !snapshotter.called || snapshotter.gotID != "proj_1" {
		t.Fatalf("expected configured ProjectGuidanceSnapshotter to run for proj_1, called=%v gotID=%q", snapshotter.called, snapshotter.gotID)
	}
	if created.Instructions == "Check SSH connection." {
		t.Fatalf("expected snapshotter output to be preserved in task instructions, got %q", created.Instructions)
	}
}
