package agent

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CodexProjectPatch is a retained apply_patch input from this project's local
// sessions. The caller must review and verify it before applying it.
type CodexProjectPatch struct {
	Session   string `json:"session"`
	Timestamp string `json:"timestamp"`
	Patch     string `json:"patch"`
}

func RecoverCodexProjectPatches(owner, workspace string, since time.Time) []CodexProjectPatch {
	accounts, err := ListProviderAccounts(owner)
	if err != nil {
		return nil
	}
	var candidates []string
	for _, account := range accounts {
		if account.Provider != HarnessCodex {
			continue
		}
		profile, err := ProviderAccountHome(owner, account.ID)
		if err != nil {
			continue
		}
		runtimeDir := codexRuntimeHome(profile)
		for _, home := range []string{runtimeDir, CodexHome(profile)} {
			for _, root := range []string{"sessions", "archived_sessions"} {
				filepath.WalkDir(filepath.Join(home, root), func(path string, entry fs.DirEntry, err error) error {
					if err != nil || entry.IsDir() || filepath.Ext(path) != ".jsonl" || !entry.Type().IsRegular() {
						return nil
					}
					if info, err := entry.Info(); err == nil && info.ModTime().After(since) {
						candidates = append(candidates, path)
					}
					return nil
				})
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return filepath.Base(candidates[i]) > filepath.Base(candidates[j])
	})
	var results []CodexProjectPatch
	for i, path := range candidates {
		if i >= 15 || len(results) >= 32 {
			break
		}
		results = append(results, codexRetainedPatches(path, workspace, since, 32-len(results))...)
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Timestamp < results[j].Timestamp })
	return results
}

func codexRuntimeHome(profile string) string {
	hash := sha256.Sum256([]byte(filepath.Clean(profile)))
	return filepath.Join(codexRuntimeBase(), fmt.Sprintf("cuan-codex-%d-%x", os.Getuid(), hash[:16]))
}

func codexRetainedPatches(path, workspace string, since time.Time, limit int) []CodexProjectPatch {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 32<<10), 3<<20)
	var results []CodexProjectPatch
	var session string
	for scanner.Scan() {
		var entry struct {
			Type, Timestamp string
			Payload         struct {
				ID, CWD, Type, Name, Input, Arguments string
			}
		}
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		if entry.Type == "session_meta" {
			if entry.Payload.CWD == "" || filepath.Clean(entry.Payload.CWD) != filepath.Clean(workspace) {
				return nil
			}
			session = entry.Payload.ID
		}
		if session == "" || entry.Type != "response_item" || entry.Payload.Name != "apply_patch" {
			continue
		}
		when, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
		if err != nil || when.Before(since) {
			continue
		}
		patch := entry.Payload.Input
		if patch == "" && entry.Payload.Arguments != "" {
			var args struct{ Patch string }
			if json.Unmarshal([]byte(entry.Payload.Arguments), &args) == nil {
				patch = args.Patch
			}
		}
		if len(patch) <= 48<<10 && strings.HasPrefix(patch, "*** Begin Patch") {
			results = append(results, CodexProjectPatch{Session: session, Timestamp: entry.Timestamp, Patch: patch})
			if len(results) == limit {
				break
			}
		}
	}
	return results
}
