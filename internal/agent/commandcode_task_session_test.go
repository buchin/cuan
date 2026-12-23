package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureCommandCodeTaskSessionHookPreservesSettingsAndIsIdempotent(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, ".commandcode", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0700); err != nil {
		t.Fatal(err)
	}
	initial := map[string]any{
		"defaultModel": "fixture-model",
		"permissions":  map[string]any{"allow": []any{"Read"}},
		"hooks": map[string]any{"SessionStart": []any{
			map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "existing-hook"}}},
		}},
	}
	data, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, data, 0600); err != nil {
		t.Fatal(err)
	}

	if err := EnsureHarnessMCPConfig(HarnessCommandCode, home, "cuan", []string{"mcp"}, map[string]string{"CUAN_AGENT_ID": "agent_fixture"}); err != nil {
		t.Fatalf("CommandCode MCP config failed: %v", err)
	}
	if err := EnsureCommandCodeTaskSessionHook(home); err != nil {
		t.Fatalf("CommandCode task session hook failed: %v", err)
	}
	if err := EnsureCommandCodeTaskSessionHook(home); err != nil {
		t.Fatalf("idempotent CommandCode task session hook failed: %v", err)
	}

	settings, err := readCommandCodeSettings(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if settings["defaultModel"] != "fixture-model" {
		t.Fatalf("CommandCode settings were lost: %+v", settings)
	}
	permissions, _ := settings["permissions"].(map[string]any)
	allow, _ := permissions["allow"].([]any)
	if len(allow) != 2 || allow[0] != "Read" || allow[1] != "mcp__cuan-inspect__*" {
		t.Fatalf("existing permission settings were not preserved while adding Cuan MCP access: %+v", permissions)
	}
	hooks, _ := settings["hooks"].(map[string]any)
	starts, _ := hooks["SessionStart"].([]any)
	if len(starts) != 2 || !commandCodeSessionHookRegistered(starts, commandCodeHookCommand(filepath.Join(home, ".commandcode", "hooks", "cuan-task-session.js"))) {
		t.Fatalf("CommandCode SessionStart hook was not installed exactly once: %+v", starts)
	}

	settingsInfo, err := os.Stat(settingsPath)
	if err != nil || settingsInfo.Mode().Perm() != 0600 {
		t.Fatalf("CommandCode settings permissions = %v, error = %v", settingsInfo, err)
	}
	hookPath := filepath.Join(home, ".commandcode", "hooks", "cuan-task-session.js")
	hookInfo, err := os.Stat(hookPath)
	if err != nil || hookInfo.Mode().Perm() != 0700 {
		t.Fatalf("CommandCode hook permissions = %v, error = %v", hookInfo, err)
	}
}

func TestCommandCodeTaskSessionHookWritesOnlyForMatchingTaskWorkspace(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("CommandCode's Node runtime is not installed in this test environment")
	}
	home := t.TempDir()
	if err := EnsureCommandCodeTaskSessionHook(home); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(t.TempDir(), "workspaces", "task-commandcode")
	if err := os.MkdirAll(filepath.Join(workspace, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	checkpointPath := filepath.Join(workspace, ".git", "cuan-commandcode-task-session.json")
	const sessionID = "9f4e1c0a-1234-4abc-9def-0123456789ab"
	payload := `{"session_id":"` + sessionID + `","cwd":"` + filepath.ToSlash(workspace) + `","transcript_path":"/private/commandcode/session.jsonl"}`
	hookPath := filepath.Join(home, ".commandcode", "hooks", "cuan-task-session.js")
	runHook := func(event, eventSessionID, projectDir, input string) error {
		command := exec.Command(node, hookPath)
		command.Env = append(os.Environ(),
			"COMMANDCODE_HOOK_EVENT="+event,
			"COMMANDCODE_SESSION_ID="+eventSessionID,
			"COMMANDCODE_PROJECT_DIR="+projectDir,
			"CUAN_COMMANDCODE_ACCOUNT_ID=acct_commandcode_fixture",
			"CUAN_COMMANDCODE_WORKSPACE="+workspace,
			"CUAN_COMMANDCODE_SESSION_FILE="+checkpointPath,
		)
		command.Stdin = strings.NewReader(input)
		if output, err := command.CombinedOutput(); err != nil {
			return fmt.Errorf("run CommandCode session hook: %w: %s", err, output)
		}
		return nil
	}
	if err := runHook("SessionStart", sessionID, workspace, payload); err != nil {
		t.Fatal(err)
	}
	checkpointRaw, err := os.ReadFile(checkpointPath)
	if err != nil {
		t.Fatalf("hook did not save its session checkpoint: %v", err)
	}
	var checkpoint struct {
		AccountID string `json:"account_id"`
		Directory string `json:"directory"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(checkpointRaw, &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint.AccountID != "acct_commandcode_fixture" || checkpoint.Directory != workspace || checkpoint.SessionID != sessionID {
		t.Fatalf("hook wrote an incorrect checkpoint: %+v", checkpoint)
	}
	checkpointInfo, err := os.Stat(checkpointPath)
	if err != nil || checkpointInfo.Mode().Perm() != 0600 {
		t.Fatalf("checkpoint permissions = %v, error = %v", checkpointInfo, err)
	}

	if err := runHook("SessionStart", "another-session", filepath.Join(workspace, "subdirectory"), payload); err != nil {
		t.Fatal(err)
	}
	checkpointRaw, err = os.ReadFile(checkpointPath)
	if err != nil || !strings.Contains(string(checkpointRaw), sessionID) {
		t.Fatalf("mismatched project context replaced the saved task session: data=%s err=%v", checkpointRaw, err)
	}
}

func TestEnsureCommandCodeTaskSessionHookRefusesUnownedAndMalformedSettings(t *testing.T) {
	t.Run("unowned hook", func(t *testing.T) {
		home := t.TempDir()
		hookDir := filepath.Join(home, ".commandcode", "hooks")
		if err := os.MkdirAll(hookDir, 0700); err != nil {
			t.Fatal(err)
		}
		hookPath := filepath.Join(hookDir, "cuan-task-session.js")
		if err := os.WriteFile(hookPath, []byte("unowned hook"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := EnsureCommandCodeTaskSessionHook(home); err == nil {
			t.Fatal("unowned CommandCode hook was overwritten")
		}
	})

	t.Run("malformed settings", func(t *testing.T) {
		home := t.TempDir()
		settingsPath := filepath.Join(home, ".commandcode", "settings.json")
		if err := os.MkdirAll(filepath.Dir(settingsPath), 0700); err != nil {
			t.Fatal(err)
		}
		const malformed = "{this is not JSON}"
		if err := os.WriteFile(settingsPath, []byte(malformed), 0600); err != nil {
			t.Fatal(err)
		}
		if err := EnsureCommandCodeTaskSessionHook(home); err == nil {
			t.Fatal("malformed CommandCode settings were silently replaced")
		}
		data, err := os.ReadFile(settingsPath)
		if err != nil || string(data) != malformed {
			t.Fatalf("malformed settings were modified: data=%q err=%v", data, err)
		}
	})
}
