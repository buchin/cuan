package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStaleChatWorkerOnlyRetiresOnAProvenDifferentRelease(t *testing.T) {
	cases := []struct {
		this, active string
		want         bool
	}{
		{"abc", "abc", false},
		{"abc", "def", true},
		{"", "def", false},
		{"abc", "", false},
		{"  abc  ", "\tabc\n", false},
	}
	for _, c := range cases {
		if got := StaleChatWorker(c.this, c.active); got != c.want {
			t.Fatalf("StaleChatWorker(%q,%q)=%v want %v", c.this, c.active, got, c.want)
		}
	}
}

func TestActiveReleaseSHAReadsTheSymlinkedManifest(t *testing.T) {
	root := t.TempDir()
	release := filepath.Join(root, "releases", "abcdef")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(release, "release.json"), []byte(`{"sha":"abcdef"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(root, "current")
	if err := os.Symlink(release, current); err != nil {
		t.Fatal(err)
	}
	if got := ActiveReleaseSHA(current); got != "abcdef" {
		t.Fatalf("ActiveReleaseSHA=%q want abcdef", got)
	}
	if got := ActiveReleaseSHA(filepath.Join(root, "missing")); got != "" {
		t.Fatalf("missing current must resolve to empty, got %q", got)
	}
}

func TestWatchChatWorkerRetirementFiresWhenReleaseChanges(t *testing.T) {
	root := t.TempDir()
	makeRelease := func(sha string) string {
		dir := filepath.Join(root, "releases", sha)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "release.json"), []byte(`{"sha":"`+sha+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	oldDir := makeRelease("aaaaaa")
	newDir := makeRelease("bbbbbb")
	current := filepath.Join(root, "current")
	if err := os.Symlink(oldDir, current); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	retired := WatchChatWorkerRetirement(ctx, "aaaaaa", current, 10*time.Millisecond)

	select {
	case <-retired:
		t.Fatal("worker retired while it is still the active release")
	case <-time.After(60 * time.Millisecond):
	}

	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(newDir, current); err != nil {
		t.Fatal(err)
	}

	select {
	case <-retired:
	case <-time.After(2 * time.Second):
		t.Fatal("superseded worker did not retire after the active release changed")
	}
}
