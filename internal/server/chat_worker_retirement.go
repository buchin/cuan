package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ActiveReleaseSHA reports the SHA that the given installation root resolves to,
// read from that symlink's release manifest. An empty result means the caller
// cannot prove which release is active, so retirement must not be guessed.
func ActiveReleaseSHA(root string) string {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(resolved, "release.json"))
	if err != nil {
		return ""
	}
	var payload struct {
		SHA string `json:"sha"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.SHA)
}

// StaleChatWorker reports whether a chat worker built from thisRelease must
// retire because the host has since activated a different release. It returns
// false whenever either side is unknown, so a worker never stops on a guess.
func StaleChatWorker(thisRelease, activeRelease string) bool {
	thisRelease = strings.TrimSpace(thisRelease)
	activeRelease = strings.TrimSpace(activeRelease)
	if thisRelease == "" || activeRelease == "" {
		return false
	}
	return thisRelease != activeRelease
}

// WatchChatWorkerRetirement closes the returned channel once the worker's
// release is no longer the active one. Deploys roll a new chat worker in before
// the old generation drains; without this, every live generation keeps running
// its own delivery scan and the host saturates. The check reads one symlink and
// manifest periodically, so it is cheap.
func WatchChatWorkerRetirement(ctx context.Context, thisRelease, root string, interval time.Duration) <-chan struct{} {
	retired := make(chan struct{})
	go func() {
		if interval <= 0 {
			interval = 15 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if active := ActiveReleaseSHA(root); StaleChatWorker(thisRelease, active) {
					log.Printf("Chat worker for release %s is superseded by active release %s; retiring", thisRelease, active)
					close(retired)
					return
				}
			}
		}
	}()
	return retired
}
