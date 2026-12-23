package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const openCodeTaskSessionPluginMarker = "// Managed by Cuan: task-scoped OpenCode session binding v1."

const openCodeTaskSessionPluginSource = openCodeTaskSessionPluginMarker + `
import { Plugin } from "@opencode/plugin"
import { open, rename, unlink } from "node:fs/promises"
import { randomUUID } from "node:crypto"
import { resolve } from "node:path"

export default Plugin.define({
  id: "cuan.task-session",
  setup(ctx) {
    const sessionFile = process.env.CUAN_OPENCODE_SESSION_FILE?.trim()
    const workspace = process.env.CUAN_OPENCODE_WORKSPACE?.trim()
    const accountID = process.env.CUAN_OPENCODE_ACCOUNT_ID?.trim()
    if (!sessionFile || !workspace || !accountID) return

    const expectedDirectory = resolve(workspace)
    const controller = new AbortController()
    void (async () => {
      try {
        for await (const event of ctx.event.subscribe({ types: ["session.created"], signal: controller.signal })) {
          const data = event.data
          if (data.parentID || typeof data.location?.directory !== "string") continue
          if (resolve(data.location.directory) !== expectedDirectory) continue
          const sessionID = data.sessionID
          if (typeof sessionID !== "string" || !/^ses_[A-Za-z0-9_-]{1,250}$/.test(sessionID)) continue

          const record = JSON.stringify({ account_id: accountID, directory: expectedDirectory, session_id: sessionID })
          const temporaryFile = sessionFile + "." + randomUUID() + ".tmp"
          try {
            const file = await open(temporaryFile, "wx", 0o600)
            try {
              await file.writeFile(record + "\n")
              await file.sync()
            } finally {
              await file.close()
            }
            await rename(temporaryFile, sessionFile)
          } catch (error) {
            try {
              await unlink(temporaryFile)
            } catch (cleanupError) {
              console.error("Cuan could not remove its temporary OpenCode session checkpoint", cleanupError)
            }
            throw error
          }
        }
      } catch (error) {
        if (!controller.signal.aborted) console.error("Cuan could not save the OpenCode task session checkpoint", error)
      }
    })()

    return () => controller.abort()
  },
})
`

// EnsureOpenCodeTaskSessionPlugin installs Cuan's small session-ID recorder in
// this private provider profile. It is inert outside Cuan task runs because the
// runner-only environment variables are absent from ordinary OpenCode sessions.
func EnsureOpenCodeTaskSessionPlugin(homeDir string) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return errors.New("OpenCode profile home is required")
	}

	pluginDir := filepath.Join(homeDir, ".config", "opencode", "plugins", "cuan-task-session")
	if err := os.MkdirAll(pluginDir, 0700); err != nil {
		return fmt.Errorf("create Cuan OpenCode session plugin directory: %w", err)
	}
	info, err := os.Lstat(pluginDir)
	if err != nil {
		return fmt.Errorf("inspect Cuan OpenCode session plugin directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Cuan OpenCode session plugin path is not a private directory")
	}
	if err := os.Chmod(pluginDir, 0700); err != nil {
		return fmt.Errorf("protect Cuan OpenCode session plugin directory: %w", err)
	}

	pluginPath := filepath.Join(pluginDir, "index.ts")
	pluginInfo, pluginErr := os.Lstat(pluginPath)
	if pluginErr == nil {
		if !pluginInfo.Mode().IsRegular() || pluginInfo.Mode()&os.ModeSymlink != 0 {
			return errors.New("Cuan OpenCode session plugin file is not a regular file")
		}
		if pluginInfo.Size() > int64(len(openCodeTaskSessionPluginSource)) {
			return errors.New("Cuan OpenCode session plugin file exceeds the managed size")
		}
		existing, err := os.ReadFile(pluginPath)
		if err != nil {
			return fmt.Errorf("read Cuan OpenCode session plugin: %w", err)
		}
		if string(existing) == openCodeTaskSessionPluginSource {
			return nil
		}
		if !strings.HasPrefix(string(existing), openCodeTaskSessionPluginMarker) {
			return errors.New("Cuan OpenCode session plugin path contains unowned data")
		}
	} else if !errors.Is(pluginErr, os.ErrNotExist) {
		return fmt.Errorf("inspect Cuan OpenCode session plugin: %w", pluginErr)
	}

	temporary, err := os.CreateTemp(pluginDir, ".cuan-task-session-*.tmp")
	if err != nil {
		return fmt.Errorf("stage Cuan OpenCode session plugin: %w", err)
	}
	temporaryPath := temporary.Name()
	if err := temporary.Chmod(0600); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("protect staged Cuan OpenCode session plugin: %w", err)
	}
	if _, err := temporary.Write([]byte(openCodeTaskSessionPluginSource)); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("write Cuan OpenCode session plugin: %w", err)
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("close staged Cuan OpenCode session plugin: %w", err)
	}
	if err := os.Rename(temporaryPath, pluginPath); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("install Cuan OpenCode session plugin: %w", err)
	}
	return nil
}
