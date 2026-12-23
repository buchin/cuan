package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const commandCodeTaskSessionHookMarker = "// Managed by Cuan: task-scoped CommandCode session binding v1."

const commandCodeTaskSessionHookSource = commandCodeTaskSessionHookMarker + `
const fs = require("node:fs/promises")
const crypto = require("node:crypto")
const path = require("node:path")

async function main() {
  if (process.env.COMMANDCODE_HOOK_EVENT !== "SessionStart") return

  const accountID = process.env.CUAN_COMMANDCODE_ACCOUNT_ID?.trim()
  const workspaceValue = process.env.CUAN_COMMANDCODE_WORKSPACE?.trim()
  const checkpointValue = process.env.CUAN_COMMANDCODE_SESSION_FILE?.trim()
  if (!accountID || !workspaceValue || !checkpointValue) return

  const workspace = path.resolve(workspaceValue)
  const checkpointPath = path.join(workspace, ".git", "cuan-commandcode-task-session.json")
  if (path.resolve(checkpointValue) !== checkpointPath) return

  const input = await new Promise((resolve, reject) => {
    const chunks = []
    let size = 0
    process.stdin.on("data", chunk => {
      size += chunk.length
      if (size > 16384) {
        reject(new Error("CommandCode hook payload exceeds the managed limit"))
        process.stdin.destroy()
        return
      }
      chunks.push(chunk)
    })
    process.stdin.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")))
    process.stdin.on("error", reject)
  })
  const payload = JSON.parse(input)
  const sessionID = payload.session_id
  const payloadDirectory = payload.cwd || process.env.COMMANDCODE_PROJECT_DIR
  if (typeof sessionID !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(sessionID)) return
  if (typeof payloadDirectory !== "string" || path.resolve(payloadDirectory) !== workspace) return
  if (process.env.COMMANDCODE_PROJECT_DIR && path.resolve(process.env.COMMANDCODE_PROJECT_DIR) !== workspace) return
  if (process.env.COMMANDCODE_SESSION_ID && process.env.COMMANDCODE_SESSION_ID !== sessionID) return

  const gitDirectory = path.dirname(checkpointPath)
  const gitInfo = await fs.lstat(gitDirectory)
  if (!gitInfo.isDirectory() || gitInfo.isSymbolicLink()) return
  try {
    const existing = await fs.lstat(checkpointPath)
    if (!existing.isFile() || existing.isSymbolicLink()) return
  } catch (error) {
    if (error.code !== "ENOENT") throw error
  }

  const checkpoint = JSON.stringify({ account_id: accountID, directory: workspace, session_id: sessionID }) + "\n"
  const temporaryPath = checkpointPath + "." + crypto.randomUUID() + ".tmp"
  try {
    const file = await fs.open(temporaryPath, "wx", 0o600)
    try {
      await file.writeFile(checkpoint)
      await file.sync()
    } finally {
      await file.close()
    }
    await fs.rename(temporaryPath, checkpointPath)
  } catch (error) {
    try {
      await fs.unlink(temporaryPath)
    } catch (cleanupError) {
      if (cleanupError.code !== "ENOENT") throw cleanupError
    }
    throw error
  }
}

main().catch(error => {
  process.stderr.write("Cuan could not save the CommandCode task session checkpoint: " + error.message + "\n")
})
`

// EnsureCommandCodeTaskSessionHook adds an inert-by-default SessionStart hook
// to this private provider profile. It records a session only when the runner
// supplies an exact task workspace and account binding for a claimed code task.
func EnsureCommandCodeTaskSessionHook(homeDir string) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return errors.New("CommandCode profile home is required")
	}
	commandCodeSettingsMu.Lock()
	defer commandCodeSettingsMu.Unlock()

	configDir := filepath.Join(homeDir, ".commandcode")
	if err := ensureCommandCodePrivateDirectory(configDir); err != nil {
		return err
	}
	hooksDir := filepath.Join(configDir, "hooks")
	if err := ensureCommandCodePrivateDirectory(hooksDir); err != nil {
		return err
	}
	hookPath := filepath.Join(hooksDir, "cuan-task-session.js")
	if err := installCommandCodeTaskSessionHookFile(hookPath); err != nil {
		return err
	}

	settingsPath := filepath.Join(configDir, "settings.json")
	settings, err := readCommandCodeSettings(settingsPath)
	if err != nil {
		return err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		if _, exists := settings["hooks"]; exists {
			return errors.New("CommandCode settings hooks must be an object")
		}
		hooks = map[string]any{}
	}
	var starts []any
	if raw, exists := hooks["SessionStart"]; exists {
		var ok bool
		starts, ok = raw.([]any)
		if !ok {
			return errors.New("CommandCode settings hooks.SessionStart must be an array")
		}
	}
	command := commandCodeHookCommand(hookPath)
	if commandCodeSessionHookRegistered(starts, command) {
		return nil
	}
	starts = append(starts, map[string]any{
		"hooks": []any{map[string]any{
			"type":    "command",
			"command": command,
			"timeout": 5,
		}},
	})
	hooks["SessionStart"] = starts
	settings["hooks"] = hooks
	return writeCommandCodeSettings(settingsPath, settings)
}

func ensureCommandCodePrivateDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create private CommandCode directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspect private CommandCode directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("CommandCode task session hook path is not a private directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return fmt.Errorf("protect private CommandCode directory: %w", err)
	}
	return nil
}

func installCommandCodeTaskSessionHookFile(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("CommandCode task session hook is not a regular file")
		}
		if info.Size() > int64(len(commandCodeTaskSessionHookSource)) {
			return errors.New("CommandCode task session hook exceeds the managed size")
		}
		contents, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read CommandCode task session hook: %w", readErr)
		}
		if string(contents) == commandCodeTaskSessionHookSource {
			return os.Chmod(path, 0700)
		}
		if !strings.HasPrefix(string(contents), commandCodeTaskSessionHookMarker) {
			return errors.New("CommandCode task session hook path contains unowned data")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect CommandCode task session hook: %w", err)
	}

	temporary, err := os.CreateTemp(filepath.Dir(path), ".cuan-task-session-*.tmp")
	if err != nil {
		return fmt.Errorf("stage CommandCode task session hook: %w", err)
	}
	temporaryPath := temporary.Name()
	if err := temporary.Chmod(0700); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("protect staged CommandCode task session hook: %w", err)
	}
	if _, err := temporary.Write([]byte(commandCodeTaskSessionHookSource)); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("write staged CommandCode task session hook: %w", err)
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("close staged CommandCode task session hook: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("install CommandCode task session hook: %w", err)
	}
	return nil
}

func commandCodeSessionHookRegistered(groups []any, command string) bool {
	for _, rawGroup := range groups {
		group, ok := rawGroup.(map[string]any)
		if !ok {
			continue
		}
		entries, _ := group["hooks"].([]any)
		for _, rawEntry := range entries {
			entry, ok := rawEntry.(map[string]any)
			if ok && entry["type"] == "command" && entry["command"] == command {
				return true
			}
		}
	}
	return false
}

func commandCodeHookCommand(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

func readCommandCodeSettings(path string) (map[string]any, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect CommandCode settings: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("CommandCode settings path is not a regular file")
	}
	if info.Size() > 1<<20 {
		return nil, errors.New("CommandCode settings exceed the managed size")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read CommandCode settings: %w", err)
	}
	settings := map[string]any{}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return settings, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&settings); err != nil {
		return nil, fmt.Errorf("parse CommandCode settings: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("parse CommandCode settings: multiple JSON values")
		}
		return nil, fmt.Errorf("parse CommandCode settings: %w", err)
	}
	if settings == nil {
		return nil, errors.New("CommandCode settings must be a JSON object")
	}
	return settings, nil
}

func writeCommandCodeSettings(path string, settings map[string]any) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode CommandCode settings: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".cuan-settings-*.tmp")
	if err != nil {
		return fmt.Errorf("stage CommandCode settings: %w", err)
	}
	temporaryPath := temporary.Name()
	if err := temporary.Chmod(0600); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("protect staged CommandCode settings: %w", err)
	}
	if _, err := temporary.Write(append(data, '\n')); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("write staged CommandCode settings: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("sync staged CommandCode settings: %w", err)
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("close staged CommandCode settings: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("install CommandCode settings: %w", err)
	}
	return nil
}
