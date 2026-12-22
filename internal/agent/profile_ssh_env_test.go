package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileEnvironmentDoesNotInheritHostSSHCredentials(t *testing.T) {
	hostHome := t.TempDir()
	sshDir := filepath.Join(hostHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	privateKey := filepath.Join(sshDir, "id_ed25519")
	if err := os.WriteFile(privateKey, []byte("fixture private key"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", hostHome)
	t.Setenv("SSH_AUTH_SOCK", "/tmp/host-agent.sock")
	t.Setenv("SSH_AGENT_PID", "12345")

	profile := t.TempDir()
	env := AntigravityProfileEnvironment(profile)
	joined := strings.Join(env, "\n")

	if !strings.Contains(joined, "HOME="+profile) {
		t.Fatal("the AI account profile must remain HOME")
	}
	for _, forbidden := range []string{
		"SSH_AUTH_SOCK=",
		"SSH_AGENT_PID=",
		"GIT_SSH_COMMAND=",
		privateKey,
		hostHome,
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("profile environment inherited host SSH access (%q): %v", forbidden, env)
		}
	}
}
