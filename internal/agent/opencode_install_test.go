package agent

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The install source used to be the OpenCode 1-only installer, so Cuan shipped
// a CLI a whole major version behind. The version must come from OpenCode's own
// release channel, never from a hardcoded value.
func TestOpenCodeInstallFollowsPublishedChannel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "latest"):
			// Real shape published by the OpenCode release channel.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"channel": "latest", "name": "cli", "distribution": "npm",
				"version": "9.9.9", "active": true,
				"metadata": map[string]any{"package": "@opencode/cli"},
			})
		case strings.Contains(r.URL.Path, "cli-linux-x64"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dist": map[string]any{
					"tarball":   "https://example.invalid/x.tgz",
					"integrity": "sha512-AAAA",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	old := opencodeLatestChannelURL
	opencodeLatestChannelURL = srv.URL + "/latest"
	defer func() { opencodeLatestChannelURL = old }()

	version, err := OpenCodeLatestVersion(context.Background(), srv.Client())
	if err != nil {
		t.Fatalf("channel lookup failed: %v", err)
	}
	if version != "9.9.9" {
		t.Fatalf("_version must come from the release channel, got %q", version)
	}
}

// Only an artifact matching the registry's published sha512 may be installed.
func TestOpenCodeIntegrityRejectsTamperedArchive(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "opencode.tgz")
	content := []byte("fixture archive bytes")
	if err := os.WriteFile(archive, content, 0644); err != nil {
		t.Fatal(err)
	}

	sum := sha512.Sum512(content)
	good := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	if err := verifyOpenCodeIntegrity(archive, good); err != nil {
		t.Fatalf("valid archive rejected: %v", err)
	}

	// A different payload (tampered/truncated download) must be refused.
	if err := os.WriteFile(archive, []byte("tampered archive bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyOpenCodeIntegrity(archive, good); err == nil {
		t.Fatal("tampered OpenCode archive was accepted")
	}
}

func TestOpenCodeChannelRejectsIncompleteMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"channel":"latest"}`))
	}))
	defer srv.Close()

	old := opencodeLatestChannelURL
	opencodeLatestChannelURL = srv.URL
	defer func() { opencodeLatestChannelURL = old }()

	if _, err := OpenCodeLatestVersion(context.Background(), srv.Client()); err == nil {
		t.Fatal("incomplete release channel accepted")
	}
}

// Every supported host must have a published CLI artifact, otherwise install
// would silently fall back to an older binary.
func TestOpenCodeTargetsCoverSupportedHosts(t *testing.T) {
	for _, key := range []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"} {
		if openCodeTargets[key] == "" {
			t.Fatalf("no OpenCode CLI target for %s", key)
		}
	}
}
