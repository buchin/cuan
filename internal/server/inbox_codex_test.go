package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
)

func TestInboxCodexUsesRoutedModelAndReadOnlyExec(t *testing.T) {
	bin, home, workspace := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("CODEX_HOME", "/other-account")
	t.Setenv("OPENAI_API_KEY", "ambient-key")
	cli := `#!/bin/sh
[ "$1" = exec ] && [ -d "$CODEX_HOME" ] &&
[ "$CODEX_HOME" = "$HOME/.codex" ] && [ -z "$OPENAI_API_KEY" ] || exit 1
printf '%s\n' "$@" > args.txt
/bin/cat > prompt.txt
printf '%s\n' 'Saved evidence reviewed.'
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}

	s := &Server{cfg: &config.Config{Environment: "staging"}}
	ctx := context.WithValue(context.Background(), inboxModelKey{}, "selected-model")
	out, failure := s.executeInboxCLI(ctx, "Cuan", "openai", "Verify the saved evidence.", home, workspace, nil)
	if out != "Saved evidence reviewed." || failure != "" {
		t.Fatalf("unexpected Codex reply %q, failure %q", out, failure)
	}
	args, err := os.ReadFile(filepath.Join(workspace, "args.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--sandbox\nread-only", "--ephemeral", "--model\nselected-model", "\n-\n"} {
		if !strings.Contains(string(args), flag) {
			t.Errorf("missing %q from CLI arguments: %s", flag, args)
		}
	}
	prompt, err := os.ReadFile(filepath.Join(workspace, "prompt.txt"))
	if err != nil || !strings.Contains(string(prompt), "Verify the saved evidence.") {
		t.Fatalf("the saved request must reach stdin: %v", err)
	}
}
