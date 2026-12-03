package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A bound task inherits the AI profile as HOME, so $HOME/.ssh points at the
// profile and the machine's GitHub key is invisible. Production evidence: a Daily
// Ship Log task blocked because "no Ed25519 or RSA SSH key is available in the
// SSH agent or ~/.ssh". The fix points the SSH client at the real directory
// instead of copying the private key into a profile.
func TestProfileEnvironmentKeepsProfileHomeButReachesOwnerKeys(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519.pub"), []byte("ssh-ed25519 AAAA fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "/tmp/ssh-agent-fixture.sock")

	profile := t.TempDir()
	env := AntigravityProfileEnvironment(profile)
	joined := strings.Join(env, "\n")

	if !strings.Contains(joined, "HOME="+profile) {
		t.Fatal("the AI profile must stay HOME so brain credentials remain isolated")
	}
	if !strings.Contains(joined, "SSH_AUTH_SOCK=/tmp/ssh-agent-fixture.sock") {
		t.Fatal("the agent socket must reach the task so ssh-add -L works")
	}
	if !strings.Contains(joined, "GIT_SSH_COMMAND=") || !strings.Contains(joined, idKeyPath(sshDir)) {
		t.Fatalf("git must be pointed at the owner's key: %v", joined)
	}
}

// A host without keys keeps the previous behaviour: no dangling pointer.
func TestProfileEnvironmentOmitsKeysWhenAbsent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")

	env := AntigravityProfileEnvironment(t.TempDir())
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "GIT_SSH_COMMAND=") {
		t.Fatal("no key means no GIT_SSH_COMMAND override")
	}
	if strings.Contains(joined, "SSH_AUTH_SOCK=") {
		t.Fatal("no agent means no socket override")
	}
}

func TestOwnerSSHDirectoryFindsRealKeys(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := ownerSSHDirectory(); got != "" {
		t.Fatalf("no keys yet, got %q", got)
	}
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "id_rsa"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ownerSSHDirectory(); got != sshDir {
		t.Fatalf("expected %q, got %q", sshDir, got)
	}
}

func idKeyPath(sshDir string) string {
	return filepath.Join(sshDir, "id_ed25519")
}
