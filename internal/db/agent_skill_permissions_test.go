package db

import (
	"context"
	"errors"
	"testing"
)

func TestAgentSkillPermissionMigrationLoaded(t *testing.T) {
	migs, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	var found *Migration
	for i := range migs {
		if migs[i].Version == "000051" && migs[i].Name == "agent_skill_permissions" {
			found = &migs[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected migration 000051_agent_skill_permissions to be loaded")
	}
	if found.UpSQL == "" || found.DownSQL == "" {
		t.Fatalf("expected non-empty up/down SQL for 000051_agent_skill_permissions")
	}
}

func TestMemoryAgentSkillPermissionRepository_CRUD(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryAgentSkillPermissionRepository()

	if err := repo.SetAgentSkillPermission(ctx, "", "skill_tebar", true); !errors.Is(err, ErrAgentSkillPermissionInvalidInput) {
		t.Fatalf("expected ErrAgentSkillPermissionInvalidInput, got %v", err)
	}

	if err := repo.SetAgentSkillPermission(ctx, "agent_cuan", "skill_tebar", false); err != nil {
		t.Fatalf("SetAgentSkillPermission failed: %v", err)
	}
	if err := repo.BulkSetAgentSkillPermissions(ctx, []AgentSkillPermission{
		{AgentID: "agent_dev", SkillID: "skill_tebar", Enabled: true},
		{AgentID: "agent_cc", SkillID: "skill_tebar", Enabled: false},
	}); err != nil {
		t.Fatalf("BulkSetAgentSkillPermissions failed: %v", err)
	}

	list, err := repo.ListAgentSkillPermissions(ctx)
	if err != nil {
		t.Fatalf("ListAgentSkillPermissions failed: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 permissions, got %d", len(list))
	}

	if err := repo.DeleteSkillPermissions(ctx, "skill_tebar"); err != nil {
		t.Fatalf("DeleteSkillPermissions failed: %v", err)
	}
	listAfter, err := repo.ListAgentSkillPermissions(ctx)
	if err != nil {
		t.Fatalf("ListAgentSkillPermissions after delete failed: %v", err)
	}
	if len(listAfter) != 0 {
		t.Fatalf("expected 0 permissions after delete, got %d", len(listAfter))
	}
}
