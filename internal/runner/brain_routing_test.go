package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func TestRunnerBrainQuotaIsNotUserCancellation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'Individual quota reached. Resets in 2h0m0s.'\nsleep 2\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	adapter, err := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(&config.Config{RunnerID: "test", RunnerServerURL: server.URL}, adapter, server.Client())
	claim := ClaimTaskResponse{Task: &task.Task{ID: "brain-quota-task"}, Attempt: &task.TaskAttempt{ID: "brain-quota-attempt"}}
	var count int64
	result, err := r.executeWithPTY(context.Background(), claim, claim.Task, claim.Attempt, "test", t.TempDir(), map[string]string{}, 3*time.Second, &count)
	if err != nil || result.Status != "QUOTA_LIMITED" || result.ExitCode != 75 {
		t.Fatalf("quota misclassified: %+v %v", result, err)
	}
	if atomic.LoadInt64(&count) == 0 {
		t.Fatal("missing quota evidence")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err = r.executeWithBrains(ctx, ClaimTaskResponse{OwnerID: "owner"}, claim.Task, claim.Attempt, "test", home, nil, time.Second, &count)
	if err == nil && result != nil && result.Status == "SUCCESS" {
		t.Fatal("cancelled execution continued")
	}
}

func TestRunnerBrainFailoverPreservesTaskAndWork(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for i := 0; i < 2; i++ {
		p, err := agent.CreateProviderAccount("owner", "brain")
		if err != nil {
			t.Fatal(err)
		}
		home, _ := agent.ProviderAccountHome("owner", p.ID)
		_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
		_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte("fixture-credentials-only"), 0600)
		metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
		raw, _ := os.ReadFile(metaPath)
		var meta map[string]any
		_ = json.Unmarshal(raw, &meta)
		meta["state"] = "unknown"
		meta["allow_failover"] = true
		raw, _ = json.Marshal(meta)
		_ = os.WriteFile(metaPath, raw, 0600)
	}
	bin := t.TempDir()
	script := `#!/bin/sh
if [ ! -f "$WORKSPACE_DIR/progress" ]; then
  echo kept > "$WORKSPACE_DIR/progress"
  echo 'Individual quota reached. Resets in 2h0m0s.'
  sleep 2
else
  case "$*" in *'Continue the SAME approved task'*) echo resumed >> "$WORKSPACE_DIR/progress";; *) exit 9;; esac
  sleep 0.1
  exit 0
fi
`
	_ = os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	adapter, _ := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	r := NewRunner(&config.Config{RunnerID: "test", RunnerServerURL: server.URL}, adapter, server.Client())
	work := t.TempDir()
	claim := ClaimTaskResponse{OwnerID: "owner", Task: &task.Task{ID: "brain-failover-task"}, Attempt: &task.TaskAttempt{ID: "brain-failover-attempt"}}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 5*time.Second, &count)
	if err != nil || result.Status != "SUCCESS" {
		t.Fatalf("failover failed: %+v %v", result, err)
	}
	raw, _ := os.ReadFile(filepath.Join(work, "progress"))
	if string(raw) != "kept\nresumed\n" {
		t.Fatal("existing work lost or scope replayed", string(raw))
	}
	profiles, _ := agent.ListProviderAccounts("owner")
	limited := 0
	for _, p := range profiles {
		if p.State == "quota_limited" {
			t.Fatal("one route's quota disabled every model on its account")
		}
		if time.Now().Before(p.ModelCooldowns[""]) {
			limited++
			if time.Until(p.ModelCooldowns[""]) < 119*time.Minute {
				t.Fatal("provider reset deadline was not preserved")
			}
		}
	}
	if limited != 1 {
		t.Fatal("failed brain was not cooled down")
	}
}

func TestRunnerQuotaFallsBackToGeminiOnSameAccount(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := agent.CreateProviderAccount("owner", "Single brain")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := agent.ProviderAccountHome("owner", p.ID)
	if err := os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte("fixture-only-credentials"), 0600); err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
	raw, _ := os.ReadFile(metaPath)
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	meta["state"], meta["model_id"] = "unknown", "claude-sonnet-test"
	raw, _ = json.Marshal(meta)
	if err := os.WriteFile(metaPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountFallbackModel("owner", p.ID, "gemini-test"); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := `#!/bin/sh
if [ "$1" = models ]; then printf 'claude-sonnet-test\ngemini-test\n'; exit 0; fi
printf '%s\n' "$CUAN_BRAIN_MODEL" >> "$WORKSPACE_DIR/models-used"
if [ "$CUAN_BRAIN_MODEL" = claude-sonnet-test ]; then
 echo kept > "$WORKSPACE_DIR/progress"
 echo 'Individual quota reached. Resets in 2h0m0s.'
 sleep 2
elif [ "$CUAN_BRAIN_MODEL" = gemini-test ]; then
 [ "$(cat "$WORKSPACE_DIR/progress")" = kept ] || exit 22
 case "$*" in *'Continue the SAME approved task'*) echo resumed >> "$WORKSPACE_DIR/progress";; *) exit 23;; esac
 sleep 0.1
 exit 0
else exit 24
fi
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer api.Close()
	adapter, err := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(&config.Config{RunnerID: "fallback-fixture", RunnerServerURL: api.URL}, adapter, api.Client())
	work := t.TempDir()
	claim := ClaimTaskResponse{OwnerID: "owner", Task: &task.Task{ID: "same-account-fallback-task"}, Attempt: &task.TaskAttempt{ID: "same-account-fallback-attempt"}}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "Original approved scope", work, map[string]string{}, 8*time.Second, &count)
	if err != nil || result == nil || result.Status != "SUCCESS" {
		t.Fatal("same-account model fallback failed", result, err)
	}
	used, _ := os.ReadFile(filepath.Join(work, "models-used"))
	progress, _ := os.ReadFile(filepath.Join(work, "progress"))
	if string(used) != "claude-sonnet-test\ngemini-test\n" || string(progress) != "kept\nresumed\n" {
		t.Fatal("model order or retained work changed", string(used), string(progress))
	}
	saved, err := agent.GetProviderAccount("owner", p.ID)
	if err != nil || saved.ModelID != "claude-sonnet-test" || !time.Now().Before(saved.ModelCooldowns["claude-sonnet-test"]) || time.Now().Before(saved.ModelCooldowns["gemini-test"]) {
		t.Fatal("quota or primary preference crossed models", saved, err)
	}
}

func TestRunnerCodexProfileSetupErrorCoolsDownAndFailsOver(t *testing.T) {
	if setup, accountWide := classifyRouteLaunchSetupError(errors.New("open task Codex profile: Codex runtime profile is not private")); !setup || !accountWide {
		t.Fatalf("expected Codex privacy failure to classify as account-wide setup error: setup=%v accountWide=%v", setup, accountWide)
	}

	t.Setenv("HOME", t.TempDir())
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"account-broken","refresh_token":"fixture-refresh"}}`
	codexAcct, err := agent.SaveCodexSubscription("owner", []byte(auth))
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt the sealed Codex subscription cache so OpenCodexRunHome fails
	// deterministically with "open task Codex profile: Could not open saved Codex sign-in".
	codexHome, _ := agent.ProviderAccountHome("owner", codexAcct.ID)
	if err := os.WriteFile(filepath.Join(filepath.Dir(codexHome), "codex-subscription.enc"), []byte("corrupt-cipher"), 0600); err != nil {
		t.Fatal(err)
	}

	agyAcct, err := agent.CreateProviderAccount("owner", "Backup AGY")
	if err != nil {
		t.Fatal(err)
	}
	agyHome, _ := agent.ProviderAccountHome("owner", agyAcct.ID)
	_ = os.MkdirAll(agent.AntigravityConfigDirPath(agyHome), 0700)
	_ = os.WriteFile(agent.AntigravityCredentialsFilePath(agyHome), []byte("fixture-credentials-only"), 0600)
	metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", agyAcct.ID, "account.json")
	raw, _ := os.ReadFile(metaPath)
	var meta map[string]any
	_ = json.Unmarshal(raw, &meta)
	meta["state"] = "unknown"
	meta["allow_failover"] = true
	raw, _ = json.Marshal(meta)
	_ = os.WriteFile(metaPath, raw, 0600)

	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 99\n"), 0700)
	_ = os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho recovered > \"$WORKSPACE_DIR/progress\"\nexit 0\n"), 0700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	adapter, _ := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	r := NewRunner(&config.Config{RunnerID: "test", RunnerServerURL: server.URL}, adapter, server.Client())
	work := t.TempDir()
	claim := ClaimTaskResponse{
		OwnerID:           "owner",
		AssignedAccountID: codexAcct.ID,
		Task:              &task.Task{ID: "codex-profile-failover-task"},
		Attempt:           &task.TaskAttempt{ID: "codex-profile-failover-attempt"},
	}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 5*time.Second, &count)
	if err != nil || result == nil || result.Status != "SUCCESS" {
		t.Fatalf("expected immediate failover to healthy agy brain, got result=%+v err=%v", result, err)
	}
	progress, _ := os.ReadFile(filepath.Join(work, "progress"))
	if string(progress) != "recovered\n" {
		t.Fatalf("backup brain did not run: %q", string(progress))
	}
	updatedCodex, err := agent.GetProviderAccount("owner", codexAcct.ID)
	if err != nil || len(updatedCodex.ModelCooldowns) == 0 {
		t.Fatalf("expected broken Codex route to record a cooldown, got %+v err=%v", updatedCodex, err)
	}
}

func TestCodexTaskApprovedMCPToolsIncludesReadOnlyInspectAndGatesPush(t *testing.T) {
	contains := func(list []string, target string) bool {
		for _, item := range list {
			if item == target {
				return true
			}
		}
		return false
	}
	ro := codexTaskApprovedMCPTools(executionpolicy.PublicationPolicy{ReadOnlyRepository: true})
	for _, name := range []string{"resource_search", "resource_read", "resource_invoke"} {
		if !slices.Contains(ro, name) {
			t.Fatalf("read-only task did not pre-approve stable broker primitive %q", name)
		}
	}
	for _, want := range []string{"get_current_task", "inspect_current_project_repository", "report_current_task", "inspect_deployment_status", "browser_fetch", "verify_project_ui", "list_contacts", "get_contact"} {
		if !contains(ro, want) {
			t.Fatalf("read-only tool list missing %q", want)
		}
	}
	if contains(ro, "push_current_task") || contains(ro, "create_current_project_repository") || contains(ro, "provision_current_project_remote_mcp") {
		t.Fatal("read-only policy must not pre-approve push, repo creation, or remote MCP provisioning tools")
	}
	rw := codexTaskApprovedMCPTools(executionpolicy.PublicationPolicy{})
	if !contains(rw, "push_current_task") || !contains(rw, "create_current_project_repository") || !contains(rw, "provision_current_project_remote_mcp") {
		t.Fatal("writable policy should pre-approve push_current_task, create_current_project_repository, and provision_current_project_remote_mcp")
	}
}

func TestCodexTaskSandboxArgsUnlockGitForWritableTasksAndKeepReadOnlyProtected(t *testing.T) {
	base := []string{"--no-alt-screen", "--sandbox", "workspace-write", "--ask-for-approval", "never"}
	rw := strings.Join(codexTaskSandboxArgs(base, false), " ")
	if !strings.Contains(rw, "--sandbox danger-full-access") {
		t.Fatalf("writable developer task must not lock .git read-only under workspace-write, got %q", rw)
	}
	if strings.Contains(rw, "workspace-write") {
		t.Fatalf("writable developer task still kept workspace-write: %q", rw)
	}
	ro := strings.Join(codexTaskSandboxArgs(base, true), " ")
	if !strings.Contains(ro, "--sandbox workspace-write") || !strings.Contains(ro, "sandbox_workspace_write.network_access=true") {
		t.Fatalf("read-only verification task must retain workspace-write + loopback network, got %q", ro)
	}
}
