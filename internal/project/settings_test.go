package project

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	cuangit "github.com/buchin/cuan/internal/git"
)

func TestProjectSettingsPreserveTaskWorkspaceAndGuidance(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	root := t.TempDir()
	old := filepath.Join(root, "original")
	os.MkdirAll(old, 0700)
	os.WriteFile(filepath.Join(old, "retained.txt"), []byte("original work"), 0600)
	initial := &Project{ID: "proj_settings", Name: "Original", DefaultBranch: "main", LocalPath: old, Metadata: json.RawMessage(`{"unrelated":{"keep":true},"cuan_settings":{"auto_deploy":false,"environment":"TARGET=original","deploy_branch":"original-release"}}`), SourceMetadata: json.RawMessage(`{"seed":"preserved"}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, initial); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", filepath.Join(root, "workspaces"))
	p, _ := service.Get(ctx, initial.ID)
	before, err := service.SnapshotTaskGuidance("Approved work", p)
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	req := UpdateSettingsRequest{Name: "Renamed", Goal: "Useful outcome", Instructions: "Keep the existing scope", AutoDeploy: &enabled, Environment: "TARGET=latest", DeployBranch: "latest-release", DefaultBranch: "main", ExpectedUpdatedAt: p.UpdatedAt}
	saved, err := service.UpdateSettings(ctx, p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Name != "Renamed" || !strings.Contains(string(saved.Metadata), "\"unrelated\"") {
		t.Fatal("settings lost unrelated metadata")
	}
	after, err := service.SnapshotTaskGuidance("New work", saved)
	if err != nil {
		t.Fatal(err)
	}
	revised := PreserveProjectGuidance(before, "Revised approved work")
	if strings.Contains(revised, "Useful outcome") || !strings.Contains(revised, "workspace_revision") {
		t.Fatal("revision lost original guidance")
	}
	if strings.Contains(before, "Useful outcome") || !strings.Contains(after, "Useful outcome") {
		t.Fatal("task guidance not frozen")
	}
	if _, err = service.UpdateSettings(ctx, p.ID, req); !errors.Is(err, ErrSettingsConflict) {
		t.Fatal("stale save accepted", err)
	}
	req.ExpectedUpdatedAt = saved.UpdatedAt
	req.DefaultBranch = "next"
	switched, err := service.UpdateSettings(ctx, p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if switched.LocalPath == old {
		t.Fatal("reused old workspace")
	}
	previous, err := service.TaskWorkspace(ctx, p.ID, before)
	if err != nil || previous.LocalPath != old {
		t.Fatal("original task binding lost", err)
	}
	latest, err := service.TaskWorkspace(ctx, p.ID, SnapshotProjectGuidance("New task", switched))
	if err != nil || latest.LocalPath != switched.LocalPath {
		t.Fatal("new task did not use new workspace", err)
	}
	originalContext, err := service.TaskContext(ctx, p.ID, before)
	if err != nil {
		t.Fatal(err)
	}
	newContext, err := service.TaskContext(ctx, p.ID, SnapshotProjectGuidance("New task", switched))
	if err != nil {
		t.Fatal(err)
	}
	oldSettings, newSettings := SettingsFromMetadata(originalContext.Metadata), SettingsFromMetadata(newContext.Metadata)
	if originalContext.LocalPath != old || oldSettings.Environment != "TARGET=original" || oldSettings.IsAutoDeployEnabled() || oldSettings.DeployBranch != "original-release" || oldSettings.Goal != "" {
		t.Fatal("old task drifted to current project context")
	}
	if newContext.LocalPath != switched.LocalPath || newSettings.Environment != "TARGET=latest" || !newSettings.IsAutoDeployEnabled() || newSettings.Goal != "Useful outcome" || newSettings.DeployBranch != "latest-release" {
		t.Fatal("new task lost updated settings")
	}
	if !strings.Contains(string(originalContext.Metadata), `"unrelated"`) {
		t.Fatal("task context discarded unrelated metadata")
	}
	restarted := NewService(store, nil, "fixture-secret", filepath.Join(root, "workspaces"))
	recovered, err := restarted.TaskWorkspace(ctx, p.ID, before)
	if err != nil || recovered.LocalPath != old {
		t.Fatal("recovery lost original workspace", err)
	}
	data, _ := os.ReadFile(filepath.Join(old, "retained.txt"))
	if string(data) != "original work" {
		t.Fatal("old workspace touched")
	}
	if !strings.Contains(string(switched.SourceMetadata), "\"seed\"") {
		t.Fatal("connection lost source metadata")
	}
	if err := os.Rename(old, old+"-retained"); err != nil {
		t.Fatal(err)
	}
	if retained, err := service.TaskContext(ctx, p.ID, before); err != nil || retained.LocalPath != old {
		t.Fatal("missing historical workspace fell back to a different branch", err)
	}
	if _, err := service.TaskContext(ctx, p.ID, SnapshotProjectGuidance("New task", switched)); err != nil {
		t.Fatal("missing old workspace broke the current project", err)
	}
	// Historical paths must come from authenticated server-owned bindings.
	tampered, _ := store.GetProject(ctx, p.ID)
	var source map[string]json.RawMessage
	json.Unmarshal(tampered.SourceMetadata, &source)
	source["cuan_workspace_versions"] = json.RawMessage(`{"initial":"untrusted path"}`)
	tampered.SourceMetadata, _ = json.Marshal(source)
	store.UpdateProject(ctx, tampered)
	if _, err = restarted.TaskWorkspace(ctx, p.ID, before); err == nil {
		t.Fatal("unverified historical path accepted")
	}
}

func TestProjectSettingsRepositoryChangesAreVerifiedAndIsolated(t *testing.T) {
	ctx := context.Background()
	actualGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fixture := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(actualGit, args...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(output), err)
		}
	}
	run("init", "--initial-branch=trunk", fixture)
	os.WriteFile(filepath.Join(fixture, "README.md"), []byte("Fixture repository"), 0600)
	run("-C", fixture, "add", "README.md")
	run("-C", fixture, "commit", "-m", "Create disposable repository fixture")
	// Only clone is redirected to the local fixture. All git operations are real.
	tools := t.TempDir()
	wrapper := "#!/usr/bin/env python3\nimport os,sys\na=sys.argv[1:]\nassert not any('shared-fixture' in value for value in a)\nif a[0]=='clone': assert os.environ.get('GIT_CONFIG_KEY_0')=='http.https://github.com/.extraheader'\nif a[0]=='clone': a=['clone','--quiet'," + strconvQuote(fixture) + ",a[-1]]\nos.execv(" + strconvQuote(actualGit) + ",['git']+a)\n"
	os.WriteFile(filepath.Join(tools, "git"), []byte(wrapper), 0700)
	t.Setenv("PATH", tools+":"+os.Getenv("PATH"))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "missing") {
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("Authorization") != "Bearer shared-fixture" {
			t.Error("shared GitHub access missing")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"name":"fixture","full_name":"owner/fixture","default_branch":"trunk","owner":{"login":"owner"}}`))
	}))
	defer api.Close()
	client := cuangit.NewClient()
	client.SetAPIBaseURL(api.URL)
	store := NewMemoryStore()
	p := &Project{ID: "proj_connect", Name: "Original", DefaultBranch: "main", UpdatedAt: time.Now().UTC(), Metadata: json.RawMessage("{}"), SourceMetadata: json.RawMessage("{}")}
	store.CreateProject(ctx, p)
	service := NewService(store, client, "fixture-secret", t.TempDir())
	service.SetSharedRepositoryAccess(func(context.Context) (string, error) { return "shared-fixture", nil })
	original, _ := service.Get(ctx, p.ID)
	req := UpdateSettingsRequest{Name: "Connected", RepoURL: "owner/fixture", ExpectedUpdatedAt: original.UpdatedAt}
	connected, err := service.UpdateSettings(ctx, p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(connected.LocalPath, "README.md")); err != nil || string(data) != "Fixture repository" {
		t.Fatal("repository not prepared")
	}
	if connected.DefaultBranch != "trunk" {
		t.Fatalf("expected GitHub default trunk, got %q", connected.DefaultBranch)
	}
	preserved, err := service.UpdateSettings(ctx, p.ID, UpdateSettingsRequest{Name: "Renamed", RepoURL: "owner/fixture", ExpectedUpdatedAt: connected.UpdatedAt})
	if err != nil || preserved.DefaultBranch != "trunk" || preserved.LocalPath != connected.LocalPath {
		t.Fatal("omitted branch changed existing repository workspace", err)
	}
	connected = preserved
	savedConnection, _ := store.GetProject(ctx, p.ID)
	if savedConnection.EncryptedToken != "" {
		t.Fatal("shared credential copied into project")
	}
	oldPath := connected.LocalPath
	req.Name = "Must not save"
	req.RepoURL = "owner/missing"
	req.ExpectedUpdatedAt = connected.UpdatedAt
	if _, err = service.UpdateSettings(ctx, p.ID, req); err == nil {
		t.Fatal("inaccessible repository accepted")
	}
	retained, _ := service.Get(ctx, p.ID)
	if retained.Name != "Renamed" || retained.LocalPath != oldPath {
		t.Fatal("failed connection changed saved state")
	}
	req.RepoURL = "owner/fixture"
	req.DefaultBranch = "missing-branch"
	if _, err = service.UpdateSettings(ctx, p.ID, req); err == nil {
		t.Fatal("missing branch accepted")
	}
	retained, _ = service.Get(ctx, p.ID)
	if retained.LocalPath != oldPath {
		t.Fatal("failed branch changed workspace")
	}
}

func strconvQuote(value string) string { raw, _ := json.Marshal(value); return string(raw) }

func TestProjectSettingsAutoDeploy(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	initial := &Project{ID: "proj_autodeploy", Name: "AutoDeploy Test", DefaultBranch: "main", Metadata: json.RawMessage(`{}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, initial); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", t.TempDir())
	p, _ := service.Get(ctx, initial.ID)
	settings := SettingsFromMetadata(p.Metadata)
	if !settings.IsAutoDeployEnabled() {
		t.Fatal("expected auto_deploy to default to true")
	}

	falseVal := false
	req := UpdateSettingsRequest{Name: "AutoDeploy Test", AutoDeploy: &falseVal, ExpectedUpdatedAt: p.UpdatedAt}
	saved, err := service.UpdateSettings(ctx, p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	savedSettings := SettingsFromMetadata(saved.Metadata)
	if savedSettings.IsAutoDeployEnabled() {
		t.Fatal("expected auto_deploy to be false after explicit update")
	}

	trueVal := true
	req2 := UpdateSettingsRequest{Name: "AutoDeploy Test", AutoDeploy: &trueVal, ExpectedUpdatedAt: saved.UpdatedAt}
	saved2, err := service.UpdateSettings(ctx, p.ID, req2)
	if err != nil {
		t.Fatal(err)
	}
	savedSettings2 := SettingsFromMetadata(saved2.Metadata)
	if !savedSettings2.IsAutoDeployEnabled() {
		t.Fatal("expected auto_deploy to be true after update")
	}
}

func TestProjectSettingsDeployBranch(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	initial := &Project{ID: "proj_deploy_branch", Name: "DeployBranch Test", DefaultBranch: "dev", Metadata: json.RawMessage(`{}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, initial); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", t.TempDir())
	p, _ := service.Get(ctx, initial.ID)

	// Update with custom deploy_branch
	req := UpdateSettingsRequest{
		Name:              "DeployBranch Test",
		DefaultBranch:     "dev",
		DeployBranch:      "main",
		ExpectedUpdatedAt: p.UpdatedAt,
	}
	saved, err := service.UpdateSettings(ctx, p.ID, req)
	if err != nil {
		t.Fatalf("expected update to succeed, got %v", err)
	}
	settings := SettingsFromMetadata(saved.Metadata)
	if settings.DeployBranch != "main" {
		t.Fatalf("expected deploy_branch 'main', got %q", settings.DeployBranch)
	}

	// Update with invalid deploy branch name
	badReq := UpdateSettingsRequest{
		Name:              "DeployBranch Test",
		DeployBranch:      "-invalid-branch-name",
		ExpectedUpdatedAt: saved.UpdatedAt,
	}
	if _, err := service.UpdateSettings(ctx, p.ID, badReq); err == nil {
		t.Fatal("expected error for invalid branch name, got nil")
	}
}

func TestProjectSettingsDeployScript(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	initial := &Project{ID: "proj_deploy_script", Name: "DeployScript Test", DefaultBranch: "main", Metadata: json.RawMessage(`{}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, initial); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", t.TempDir())
	p, _ := service.Get(ctx, initial.ID)

	// Update with custom deploy_script
	req := UpdateSettingsRequest{
		Name:              "DeployScript Test",
		DefaultBranch:     "main",
		DeployScript:      "bash scripts/release.sh",
		ExpectedUpdatedAt: p.UpdatedAt,
	}
	saved, err := service.UpdateSettings(ctx, p.ID, req)
	if err != nil {
		t.Fatalf("expected update to succeed, got %v", err)
	}
	settings := SettingsFromMetadata(saved.Metadata)
	if settings.DeployScript != "bash scripts/release.sh" {
		t.Fatalf("expected deploy_script 'bash scripts/release.sh', got %q", settings.DeployScript)
	}

	// Update with overly long deploy script (>10,000 chars)
	longScript := strings.Repeat("echo 'a'\n", 1500)
	badReq := UpdateSettingsRequest{
		Name:              "DeployScript Test",
		DefaultBranch:     "main",
		DeployScript:      longScript,
		ExpectedUpdatedAt: saved.UpdatedAt,
	}
	if _, err := service.UpdateSettings(ctx, p.ID, badReq); err == nil {
		t.Fatal("expected error for overly long deploy script, got nil")
	}
}

func TestParseEnvironment(t *testing.T) {
	raw := `
# Production environment configuration
APP_NAME=Dojo
APP_ENV="production"
APP_DEBUG=false
APP_URL='https://dojo.cc'

DOJO_VPS_PUBLIC_IP=43.157.241.102
DOJO_VPS_PASSWORD="falcon-27%-panda"
`
	parsed := ParseEnvironment(raw)
	if parsed["APP_NAME"] != "Dojo" {
		t.Errorf("expected APP_NAME Dojo, got %q", parsed["APP_NAME"])
	}
	if parsed["APP_ENV"] != "production" {
		t.Errorf("expected APP_ENV production, got %q", parsed["APP_ENV"])
	}
	if parsed["APP_DEBUG"] != "false" {
		t.Errorf("expected APP_DEBUG false, got %q", parsed["APP_DEBUG"])
	}
	if parsed["APP_URL"] != "https://dojo.cc" {
		t.Errorf("expected APP_URL https://dojo.cc, got %q", parsed["APP_URL"])
	}
	if parsed["DOJO_VPS_PUBLIC_IP"] != "43.157.241.102" {
		t.Errorf("expected DOJO_VPS_PUBLIC_IP 43.157.241.102, got %q", parsed["DOJO_VPS_PUBLIC_IP"])
	}
	if parsed["DOJO_VPS_PASSWORD"] != "falcon-27%-panda" {
		t.Errorf("expected DOJO_VPS_PASSWORD falcon-27%%-panda, got %q", parsed["DOJO_VPS_PASSWORD"])
	}

	// Escaped \n in single-line serialized string
	escapedRaw := `DOJO_VPS_PUBLIC_IP=127.0.0.1\nCUAN_MANAGED_RELEASE=1\nCUAN_PUBLICATION_DEPLOY_PATH=/opt/cuan`
	escapedParsed := ParseEnvironment(escapedRaw)
	if escapedParsed["CUAN_MANAGED_RELEASE"] != "1" {
		t.Errorf("expected CUAN_MANAGED_RELEASE 1, got %q", escapedParsed["CUAN_MANAGED_RELEASE"])
	}
	if escapedParsed["DOJO_VPS_PUBLIC_IP"] != "127.0.0.1" {
		t.Errorf("expected DOJO_VPS_PUBLIC_IP 127.0.0.1, got %q", escapedParsed["DOJO_VPS_PUBLIC_IP"])
	}
	if escapedParsed["CUAN_PUBLICATION_DEPLOY_PATH"] != "/opt/cuan" {
		t.Errorf("expected CUAN_PUBLICATION_DEPLOY_PATH /opt/cuan, got %q", escapedParsed["CUAN_PUBLICATION_DEPLOY_PATH"])
	}

	// Real production metadata string test
	realMetaRaw := `DOJO_TERMAPI_VPS_PASSWORD=X%xPhqRnnQniz8a4\nDOJO_TERMAPI_VPS_PRIVATE_IP=127.0.0.1\nDOJO_TERMAPI_VPS_PUBLIC_IP=127.0.0.1\nDOJO_TERMAPI_VPS_USERNAME=ubuntu\nCUAN_PUBLICATION_DEPLOY_PATH=/opt/cuan\nCUAN_PUBLICATION_HEALTH_URL=https://app.cuan.work/healthz\nCUAN_PUBLICATION_SSH_HOST_ENV=DOJO_TERMAPI_VPS_PUBLIC_IP\nCUAN_PUBLICATION_SSH_HOST_KEY=ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFRU5ERVCoXXru8+zhd3ui0ImSIWmPpOE2erdeR+Q2K/\nCUAN_PUBLICATION_SSH_PASSWORD_ENV=DOJO_TERMAPI_VPS_PASSWORD\nCUAN_PUBLICATION_SSH_USER_ENV=DOJO_TERMAPI_VPS_USERNAME\nCUAN_PUBLICATION_VERIFIER=ssh-release\nCUAN_MANAGED_RELEASE=1\n\nCUAN_NEW_VPS_PASSWORD=X%xPhqRnnQniz8a4\nCUAN_NEW_VPS_IP=127.0.0.1\nCUAN_NEW_VPS_USERNAME=ubuntu`
	realMetaParsed := ParseEnvironment(realMetaRaw)
	if realMetaParsed["CUAN_MANAGED_RELEASE"] != "1" {
		t.Errorf("expected CUAN_MANAGED_RELEASE 1, got %q", realMetaParsed["CUAN_MANAGED_RELEASE"])
	}
	if realMetaParsed["CUAN_PUBLICATION_DEPLOY_PATH"] != "/opt/cuan" {
		t.Errorf("expected CUAN_PUBLICATION_DEPLOY_PATH /opt/cuan, got %q", realMetaParsed["CUAN_PUBLICATION_DEPLOY_PATH"])
	}
	if realMetaParsed["CUAN_PUBLICATION_HEALTH_URL"] != "https://app.cuan.work/healthz" {
		t.Errorf("expected CUAN_PUBLICATION_HEALTH_URL https://app.cuan.work/healthz, got %q", realMetaParsed["CUAN_PUBLICATION_HEALTH_URL"])
	}
	if realMetaParsed["DOJO_TERMAPI_VPS_PASSWORD"] != "X%xPhqRnnQniz8a4" {
		t.Errorf("expected DOJO_TERMAPI_VPS_PASSWORD X%%xPhqRnnQniz8a4, got %q", realMetaParsed["DOJO_TERMAPI_VPS_PASSWORD"])
	}

	// CRLF support
	crlfRaw := "KEY1=val1\r\nKEY2=val2\r\n"
	crlfParsed := ParseEnvironment(crlfRaw)
	if crlfParsed["KEY1"] != "val1" || crlfParsed["KEY2"] != "val2" {
		t.Errorf("CRLF parsing failed: %+v", crlfParsed)
	}
}

func TestValidateEnvironmentEntry(t *testing.T) {
	for _, tc := range []struct {
		key   string
		value string
		valid bool
	}{
		{"APP_URL", "https://example.test", true},
		{"_TOKEN2", "", true},
		{"9APP", "value", false},
		{"APP-NAME", "value", false},
		{"APP_NAME", "line one\nINJECTED=value", false},
		{"APP_NAME", "value\x00suffix", false},
		{"APP_NAME", " value", false},
		{"APP_NAME", `"quoted"`, false},
	} {
		err := ValidateEnvironmentEntry(tc.key, tc.value)
		if tc.valid && err != nil {
			t.Errorf("expected %q to be valid, got %v", tc.key, err)
		}
		if !tc.valid && err == nil {
			t.Errorf("expected %q=%q to be rejected", tc.key, tc.value)
		}
	}
}

func TestRewriteEnvironmentKey(t *testing.T) {
	raw := "FOO=bar\nCUAN_PUBLICATION_HEALTH_URL=https://cuan.dojo.cc/healthz\nBAZ=qux"
	rewritten := rewriteEnvironmentKey(raw, "CUAN_PUBLICATION_HEALTH_URL", "https://app.cuan.work/healthz")
	expected := "FOO=bar\nCUAN_PUBLICATION_HEALTH_URL=https://app.cuan.work/healthz\nBAZ=qux"
	if rewritten != expected {
		t.Errorf("expected %q, got %q", expected, rewritten)
	}

	// Key not found returns unchanged
	unchanged := rewriteEnvironmentKey(raw, "NON_EXISTENT", "value")
	if unchanged != raw {
		t.Errorf("expected unchanged %q, got %q", raw, unchanged)
	}
}

func TestProjectSettingsEnvironment(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	initial := &Project{ID: "proj_env_test", Name: "Env Test", DefaultBranch: "main", Metadata: json.RawMessage(`{}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, initial); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", t.TempDir())
	p, _ := service.Get(ctx, initial.ID)

	envContent := "DOJO_VPS_PUBLIC_IP=43.157.241.102\nDOJO_VPS_PASSWORD=private-fixture-value"
	req := UpdateSettingsRequest{
		Name:              "Env Test",
		Environment:       envContent,
		ExpectedUpdatedAt: p.UpdatedAt,
	}
	saved, err := service.UpdateSettings(ctx, p.ID, req)
	if err != nil {
		t.Fatalf("expected update to succeed, got %v", err)
	}
	settings := SettingsFromMetadata(saved.Metadata)
	if settings.Environment != envContent {
		t.Fatalf("expected environment %q, got %q", envContent, settings.Environment)
	}

	snapshot := SnapshotProjectGuidance("Do work", saved)
	if strings.Contains(snapshot, "DOJO_VPS_PUBLIC_IP") || strings.Contains(snapshot, "private-fixture-value") || strings.Contains(snapshot, "environment") {
		t.Fatalf("task snapshot must not contain project environment: %s", snapshot)
	}
	protected, err := service.SnapshotTaskGuidance("Do work", saved)
	if err != nil || strings.Contains(protected, "DOJO_VPS_PUBLIC_IP") || strings.Contains(protected, "private-fixture-value") {
		t.Fatal("protected task snapshot exposed environment", err)
	}
	context, err := service.TaskContext(ctx, p.ID, protected)
	if err != nil || SettingsFromMetadata(context.Metadata).Environment != envContent {
		t.Fatal("protected task snapshot did not restore environment", err)
	}
	legacy := "Do work" + snapshotMarker + `{"project_id":"` + p.ID + `","workspace_revision":"initial","environment":"PASSWORD=legacy-fixture-value"}` + "\n```"
	if !HasPlaintextEnvironmentSnapshot(legacy) {
		t.Fatal("legacy fixture was not recognized as unprotected")
	}
	upgraded, err := service.SnapshotTaskGuidance(legacy, saved)
	if err != nil || strings.Contains(upgraded, "legacy-fixture-value") || HasPlaintextEnvironmentSnapshot(upgraded) {
		t.Fatal("legacy task environment was not protected", err)
	}
}

func TestEnvironmentKeyNamesReturnsOnlyProjectCredentialMetadata(t *testing.T) {
	metadata := json.RawMessage(`{"cuan_settings":{"environment":"ZED=fixture-value\nALPHA=another-value"},"cuan_encrypted_environment":{"MID":"ciphertext","INVALID-NAME":"ignored"}}`)
	want := []string{"ALPHA", "MID", "ZED"}
	got := EnvironmentKeyNames(metadata)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvironmentKeyNames() = %#v, want %#v", got, want)
	}
	if strings.Contains(strings.Join(got, ","), "fixture-value") || strings.Contains(strings.Join(got, ","), "ciphertext") {
		t.Fatal("credential names included credential material")
	}
}

func TestSetResourceAccessModePersistsScopedPolicy(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	initial := &Project{ID: "proj_resource_policy", Name: "Resource policy", Metadata: json.RawMessage(`{"cuan_settings":{"environment":"PROJECT_TOKEN=fixture-value"}}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, initial); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", t.TempDir())
	if _, err := service.SetResourceAccessMode(ctx, initial.ID, "context:project-guide", "pull"); err != nil {
		t.Fatal(err)
	}
	saved, err := service.Get(ctx, initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := SettingsFromMetadata(saved.Metadata).ResourceAccessModes["context:project-guide"]; got != "pull" {
		t.Fatalf("saved resource access mode = %q, want pull", got)
	}
	if got := SettingsFromMetadata(saved.Metadata).ResourcePolicyVersion; got != 1 {
		t.Fatalf("policy version = %d, want 1", got)
	}
	if _, err := service.SetResourceAccessMode(ctx, initial.ID, "context:project-guide", "unrestricted"); err == nil {
		t.Fatal("invalid access mode was accepted")
	}
	if _, err := service.SetResourceAccessMode(ctx, initial.ID, "secret:PROJECT_TOKEN", "approval"); err != nil {
		t.Fatalf("valid secret access mode rejected: %v", err)
	}
	if _, err := service.SetResourceAccessMode(ctx, initial.ID, "secret:bad key!", "approval"); err == nil {
		t.Fatal("invalid secret key name was accepted")
	}
	saved, err = service.Get(ctx, initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := SettingsFromMetadata(saved.Metadata).ResourceAccessModes["secret:PROJECT_TOKEN"]; got != "approval" {
		t.Fatalf("saved secret access mode = %q, want approval", got)
	}
	if got := SettingsFromMetadata(saved.Metadata).ResourcePolicyVersion; got != 2 {
		t.Fatalf("policy version = %d, want 2", got)
	}
}

func TestSharedAndBroadScopeSecretsIsolatedFromNewTaskSnapshot(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if err := store.CreateProject(ctx, &Project{ID: ProjectIDOps, Name: "Ops", Metadata: json.RawMessage(`{}`), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	proj := &Project{ID: "proj_isolated", Name: "Isolated", Metadata: json.RawMessage(`{"cuan_settings":{"environment":"CF_API_TOKEN=broad-fixture\nAPP_MODE=staging"}}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", t.TempDir())
	if err := service.UpsertSharedEnvironmentSecrets(ctx, map[string]string{"CF_API_TOKEN": "shared-broad-fixture", "SHARED_GLOBAL_KEY": "shared-fixture"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ImportEnvironmentSecret(ctx, proj.ID, "PROJ_ENCRYPTED_SECRET", "enc-fixture"); err != nil {
		t.Fatal(err)
	}
	latest, err := service.Get(ctx, proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := service.SnapshotTaskGuidance("Build feature", latest)
	if err != nil {
		t.Fatal(err)
	}
	taskView, err := service.TaskContext(ctx, proj.ID, snap)
	if err != nil {
		t.Fatal(err)
	}
	env := ParseEnvironment(SettingsFromMetadata(taskView.Metadata).Environment)
	if env["APP_MODE"] != "staging" {
		t.Fatalf("expected non-secret project env APP_MODE=staging, got %q", env["APP_MODE"])
	}
	for _, forbidden := range []string{"CF_API_TOKEN", "SHARED_GLOBAL_KEY", "PROJ_ENCRYPTED_SECRET"} {
		if _, leaked := env[forbidden]; leaked {
			t.Fatalf("isolated credential %s leaked into new task snapshot", forbidden)
		}
	}
}

func TestResourceGrantRevokeAndImmediateEvaluation(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	proj := &Project{ID: "proj_grants", Name: "Grants", Metadata: json.RawMessage(`{"cuan_settings":{"environment":"PROJECT_TOKEN=fixture"}}`), UpdatedAt: time.Now().UTC()}
	if err := store.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	service := NewService(store, nil, "fixture-secret", t.TempDir())
	now := time.Now().UTC()

	// Set approval mode: denied without grant.
	updated, err := service.SetResourceAccessMode(ctx, proj.ID, "secret:PROJECT_TOKEN", "approval")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, reason, _ := EvaluateResourceAccess(SettingsFromMetadata(updated.Metadata), "secret:PROJECT_TOKEN", "task_1", "approval", now); ok || reason != "approval_required" {
		t.Fatalf("expected deny approval_required, got ok=%v reason=%s", ok, reason)
	}

	// Grant scoped to task_1: allowed for task_1, denied for task_2.
	updated, grant, err := service.GrantResourceAccess(ctx, proj.ID, "secret:PROJECT_TOKEN", "task", "task_1", "owner", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if grant.Status != "approved" || grant.Scope != "task" || grant.TaskID != "task_1" {
		t.Fatalf("unexpected grant: %+v", grant)
	}
	if ok, _, _, _ := EvaluateResourceAccess(SettingsFromMetadata(updated.Metadata), "secret:PROJECT_TOKEN", "task_1", "approval", now); !ok {
		t.Fatal("expected task_1 grant to be authorized")
	}
	if ok, _, reason, _ := EvaluateResourceAccess(SettingsFromMetadata(updated.Metadata), "secret:PROJECT_TOKEN", "task_2", "approval", now); ok || reason != "task_scope_mismatch" {
		t.Fatalf("expected task_2 mismatch denial, got ok=%v reason=%s", ok, reason)
	}
	if ok, _, reason, _ := EvaluateResourceAccess(SettingsFromMetadata(updated.Metadata), "secret:PROJECT_TOKEN", "task_1", "approval", now.Add(20*time.Minute)); ok || reason != "expired" {
		t.Fatalf("expected expired denial, got ok=%v reason=%s", ok, reason)
	}

	// Revoke immediately blocks task_1 on the very next check.
	updated, err = service.RevokeResourceAccess(ctx, proj.ID, "secret:PROJECT_TOKEN", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, reason, _ := EvaluateResourceAccess(SettingsFromMetadata(updated.Metadata), "secret:PROJECT_TOKEN", "task_1", "approval", now); ok || reason != "revoked" {
		t.Fatalf("expected immediate revoked denial, got ok=%v reason=%s", ok, reason)
	}

	// Safe migration dry-run vs apply never broadens existing policies.
	preview, err := service.MigrateResourceAccessDefaults(ctx, proj.ID, []string{"secret:PROJECT_TOKEN", "tool:dns_list", "context:brand-taste"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Applied || len(preview.Changes) != 2 {
		t.Fatalf("expected dry-run with 2 unconfigured changes, got %+v", preview)
	}
	applied, err := service.MigrateResourceAccessDefaults(ctx, proj.ID, []string{"secret:PROJECT_TOKEN", "tool:dns_list", "context:brand-taste"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Applied || len(applied.Changes) != 2 {
		t.Fatalf("expected applied migration with 2 changes, got %+v", applied)
	}
	after, err := service.Get(ctx, proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	modes := SettingsFromMetadata(after.Metadata).ResourceAccessModes
	if modes["secret:PROJECT_TOKEN"] != "approval" || modes["tool:dns_list"] != "pull" || modes["context:brand-taste"] != "pull" {
		t.Fatalf("unexpected migrated modes: %+v", modes)
	}
}

// A project that never configured auto_deploy must not have the default frozen
// into its task snapshot as an explicit decision. Doing so made every task look
// like a deliberate deploy request, so the repo-less Default project demanded
// deployment evidence it could never produce and its tasks could never finish.
func TestSnapshotProjectGuidanceDoesNotFreezeDefaultAutoDeploy(t *testing.T) {
	p := &ProjectResponse{ID: "default", Metadata: json.RawMessage(`{}`)}
	snapshot := SnapshotProjectGuidance("Do the work", p)

	var found map[string]any
	body := snapshot[strings.Index(snapshot, "```cuan-project-context")+len("```cuan-project-context"):]
	body = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(body), "```"))
	if err := json.Unmarshal([]byte(body), &found); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v\n%s", err, body)
	}
	if _, present := found["auto_deploy"]; present {
		t.Fatalf("an unset setting must not be frozen as explicit: %s", body)
	}
}

// An explicit owner decision must still be frozen, so later project edits cannot
// change what an in-flight task was approved to do.
func TestSnapshotProjectGuidanceFreezesExplicitAutoDeploy(t *testing.T) {
	p := &ProjectResponse{ID: "proj", Metadata: json.RawMessage(`{"cuan_settings":{"auto_deploy":true}}`)}
	snapshot := SnapshotProjectGuidance("Do the work", p)
	if !strings.Contains(snapshot, `"auto_deploy":true`) {
		t.Fatalf("explicit auto_deploy must be frozen:\n%s", snapshot)
	}
}

func TestAutoDeployAppliesRequiresLiveDeployChannel(t *testing.T) {
	emptyMeta := json.RawMessage(`{"cuan_settings":{"auto_deploy":true}}`)
	repoOnly := "https://github.com/imdojo/termapi"

	if HasLiveDeployChannel(emptyMeta, t.TempDir()) {
		t.Fatal("bare repo without deploy script or verifier must not count as a live deploy channel")
	}
	if AutoDeployApplies(emptyMeta, false, false, true, repoOnly, t.TempDir()) {
		t.Fatal("project auto_deploy without a live deploy channel must not require live deploy proof")
	}
	if AutoDeployApplies(emptyMeta, true, false, true, repoOnly, t.TempDir()) {
		t.Fatal("declared publish stage on a repo without any live deploy channel must not create an impossible receipt loop")
	}
	if !HasPublicationChannel(emptyMeta, repoOnly, t.TempDir()) {
		t.Fatal("bare repoURL should still count as a source publication channel")
	}

	scriptMeta := json.RawMessage(`{"cuan_settings":{"auto_deploy":true,"deploy_script":"./deploy.sh"}}`)
	if !AutoDeployApplies(scriptMeta, true, false, true, repoOnly, t.TempDir()) {
		t.Fatal("configured deploy_script must enable live auto-deploy gate")
	}
	if AutoDeployApplies(scriptMeta, true, true, true, repoOnly, t.TempDir()) {
		t.Fatal("deployDenied must suppress auto-deploy gate even with deploy_script")
	}
	if AutoDeployApplies(scriptMeta, true, false, false, repoOnly, t.TempDir()) {
		t.Fatal("disabled autoDeploy must suppress auto-deploy gate even with deploy_script")
	}

	managedMeta := json.RawMessage(`{"cuan_settings":{"auto_deploy":true,"environment":"CUAN_MANAGED_RELEASE=1"}}`)
	if !HasLiveDeployChannel(managedMeta, t.TempDir()) {
		t.Fatal("CUAN_MANAGED_RELEASE=1 must count as a live deploy channel")
	}

	repoDir := t.TempDir()
	scriptDir := filepath.Join(repoDir, "scripts")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptDir, "deploy.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !AutoDeployApplies(emptyMeta, false, false, true, repoOnly, repoDir) {
		t.Fatal("repository scripts/deploy.sh must enable live auto-deploy gate")
	}
}
