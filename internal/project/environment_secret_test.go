package project

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/crypto"
)

func TestImportEnvironmentSecretEncryptsAndDoesNotOverwrite(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if err := store.CreateProject(ctx, &Project{ID: "proj_secret", Name: "Secret", DefaultBranch: "main", Metadata: json.RawMessage(`{"keep":true,"cuan_settings":{"environment":"EXISTING=plain"}}`), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "test-encryption-key", t.TempDir())
	const secret = "-----BEGIN OPENSSH PRIVATE KEY-----\nprivate-key-fixture-never-print\n-----END OPENSSH PRIVATE KEY-----"
	savedAt, err := service.ImportEnvironmentSecret(ctx, "proj_secret", "NEW_VPS_SSH_PRIVATE_KEY", secret)
	if err != nil || savedAt.IsZero() {
		t.Fatalf("import failed: %v", err)
	}
	saved, err := store.GetProject(ctx, "proj_secret")
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(saved.Metadata, &metadata); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved.Metadata), secret) || !strings.Contains(string(saved.Metadata), `"keep":true`) {
		t.Fatal("secret plaintext persisted or unrelated metadata was lost")
	}
	var encrypted map[string]string
	if err := json.Unmarshal(metadata["cuan_encrypted_environment"], &encrypted); err != nil || encrypted["NEW_VPS_SSH_PRIVATE_KEY"] == "" {
		t.Fatal("encrypted project environment key was not persisted")
	}
	plain, err := crypto.Decrypt(encrypted["NEW_VPS_SSH_PRIVATE_KEY"], "test-encryption-key")
	if err != nil || plain != secret {
		t.Fatal("ciphertext did not decrypt to the imported fixture")
	}
	if _, err := service.ImportEnvironmentSecret(ctx, "proj_secret", "NEW_VPS_SSH_PRIVATE_KEY", "replacement-fixture"); !errors.Is(err, ErrEnvironmentSecretConflict) {
		t.Fatalf("existing key overwrite was not rejected: %v", err)
	}
}

func TestEncryptedEnvironmentImportStaysOutOfNewTaskContextByDefault(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if err := store.CreateProject(ctx, &Project{ID: "proj_snapshot_secret", Name: "Snapshot", DefaultBranch: "main", Metadata: json.RawMessage(`{"cuan_settings":{"environment":"KEEP=existing"}}`), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "snapshot-encryption-key", t.TempDir())
	const secret = "future-task-secret-never-instructions"
	if _, err := service.ImportEnvironmentSecret(ctx, "proj_snapshot_secret", "IMPORTED_SECRET", secret); err != nil {
		t.Fatal(err)
	}
	project, err := service.Get(ctx, "proj_snapshot_secret")
	if err != nil {
		t.Fatal(err)
	}
	instructions, err := service.SnapshotTaskGuidance("Use the approved project environment.", project)
	if err != nil || strings.Contains(instructions, secret) {
		t.Fatal("plaintext secret entered task guidance")
	}
	contextProject, err := service.TaskContext(ctx, project.ID, instructions)
	if err != nil {
		t.Fatal(err)
	}
	environment := SettingsFromMetadata(contextProject.Metadata).Environment
	parsed := ParseEnvironment(environment)
	if _, included := parsed["IMPORTED_SECRET"]; included || parsed["KEEP"] != "existing" {
		t.Fatal("approval-gated encrypted credential entered a new task context")
	}
}
