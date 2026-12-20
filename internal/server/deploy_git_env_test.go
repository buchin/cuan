package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/project"
	"github.com/go-chi/chi/v5"
)

func newDeployGitEnvTestServer(t *testing.T, withToken bool) (*Server, string) {
	t.Helper()
	cfg := &config.Config{
		ProjectsDir: t.TempDir(),
		AuthSecret:  "test-secret-key-deployments-32byte",
	}
	projSvc := project.NewService(project.NewMemoryStore(), nil, cfg.AuthSecret, t.TempDir())
	s := &Server{cfg: cfg, projectSvc: projSvc}
	projID := "proj-deploy-git-env"
	var encryptedToken string
	if withToken {
		var err error
		encryptedToken, err = crypto.Encrypt("ghp_deploy_env_token_123", cfg.AuthSecret)
		if err != nil {
			t.Fatalf("encrypt project token: %v", err)
		}
	}
	if err := projSvc.Store().CreateProject(context.Background(), &project.Project{
		ID:             projID,
		Name:           "Deploy Git Env",
		RepoURL:        "https://github.com/example/repo",
		DefaultBranch:  "main",
		EncryptedToken: encryptedToken,
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	return s, projID
}

func TestProjectDeployGitEnv_AppliesAskpassEnv(t *testing.T) {
	s, projID := newDeployGitEnvTestServer(t, true)
	ctx := context.Background()

	env := s.projectDeployGitEnv(ctx, projID)
	if env == nil {
		t.Fatalf("expected askpass env for project with token, got nil")
	}
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"GIT_ASKPASS=",
		"GIT_TERMINAL_PROMPT=0",
		"CUAN_GIT_ASKPASS_URL=",
		"CUAN_GIT_ASKPASS_TOKEN=",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in deploy git env, got %v", want, env)
		}
	}
	var askpassPath, askpassURL, askpassToken string
	for _, entry := range env {
		switch {
		case strings.HasPrefix(entry, "GIT_ASKPASS="):
			askpassPath = strings.TrimPrefix(entry, "GIT_ASKPASS=")
		case strings.HasPrefix(entry, "CUAN_GIT_ASKPASS_URL="):
			askpassURL = strings.TrimPrefix(entry, "CUAN_GIT_ASKPASS_URL=")
		case strings.HasPrefix(entry, "CUAN_GIT_ASKPASS_TOKEN="):
			askpassToken = strings.TrimPrefix(entry, "CUAN_GIT_ASKPASS_TOKEN=")
		}
	}
	if askpassPath == "" || askpassURL == "" || askpassToken == "" {
		t.Fatalf("incomplete askpass env: %v", env)
	}
	if !strings.Contains(askpassURL, "/api/v1/projects/"+projID+"/terminal/git-credentials") {
		t.Fatalf("unexpected askpass URL %s", askpassURL)
	}
	if strings.Contains(joined, "ghp_deploy_env_token_123") {
		t.Fatal("raw repository token must not appear in deploy git environment")
	}
	info, err := os.Stat(askpassPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		t.Fatalf("askpass script missing or not executable: %s %v", askpassPath, err)
	}

	// The terminal-scoped askpass token must be accepted by the git-credentials
	// endpoint and must reveal the project's stored token.
	r := chi.NewRouter()
	r.Get("/api/v1/projects/{id}/terminal/git-credentials", s.handleProjectTerminalGitCredentials)
	req := httptest.NewRequest("GET", "/api/v1/projects/"+projID+"/terminal/git-credentials", nil)
	req.Header.Set("Authorization", "Bearer "+askpassToken)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from git-credentials endpoint, got %d: %s", rec.Code, rec.Body.String())
	}
	var creds struct {
		Token string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &creds); err != nil || creds.Token != "ghp_deploy_env_token_123" {
		t.Fatalf("unexpected credential response: %s (%v)", rec.Body.String(), err)
	}
}

func TestProjectDeployGitEnv_NoTokenStaysAnonymous(t *testing.T) {
	s, projID := newDeployGitEnvTestServer(t, false)
	ctx := context.Background()
	env := s.projectDeployGitEnv(ctx, projID)
	if env != nil {
		t.Fatalf("expected nil git env without token, got %v", env)
	}
}

func TestPrepareIsolatedDeploymentCheckoutLogsMissingTokenForAuthenticationFailure(t *testing.T) {
	binDir := t.TempDir()
	gitShim := filepath.Join(binDir, "git")
	script := `#!/bin/sh
case "$1" in
check-ref-format) exit 0;;
fetch) echo "fatal: could not read Username for 'https://github.com/example/repo.git': terminal prompts disabled" >&2; exit 128;;
rev-parse) exit 1;;
*) exit 0;;
esac
`
	if err := os.WriteFile(gitShim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_ASKPASS", "")

	var checkoutLog strings.Builder
	_, _, err := prepareIsolatedDeploymentCheckout(context.Background(), t.TempDir(), "project", "main", "0123456789abcdef0123456789abcdef01234567", &checkoutLog, nil)
	if err == nil {
		t.Fatal("expected missing local release commit to fail")
	}
	if !strings.Contains(checkoutLog.String(), "private repo and no project token") {
		t.Fatalf("expected actionable missing-token message, got: %s", checkoutLog.String())
	}
}

func TestPrepareIsolatedDeploymentCheckoutDoesNotMislabelNonAuthFailure(t *testing.T) {
	binDir := t.TempDir()
	gitShim := filepath.Join(binDir, "git")
	script := `#!/bin/sh
case "$1" in
check-ref-format) exit 0;;
fetch) echo "fatal: unable to access remote: connection refused" >&2; exit 128;;
rev-parse) exit 1;;
*) exit 0;;
esac
`
	if err := os.WriteFile(gitShim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_ASKPASS", "")

	var checkoutLog strings.Builder
	_, _, err := prepareIsolatedDeploymentCheckout(context.Background(), t.TempDir(), "project", "main", "0123456789abcdef0123456789abcdef01234567", &checkoutLog, nil)
	if err == nil {
		t.Fatal("expected missing local release commit to fail")
	}
	if strings.Contains(checkoutLog.String(), "private repo and no project token") {
		t.Fatalf("non-authentication failure was mislabeled: %s", checkoutLog.String())
	}
}

func TestPrepareIsolatedDeploymentCheckoutAppliesGitEnvToGitCommands(t *testing.T) {
	shimDir := t.TempDir()
	envDump := filepath.Join(shimDir, "git-env.txt")
	shim := filepath.Join(shimDir, "git")
	script := `#!/bin/sh
if [ "$1" = "fetch" ]; then
  printf '%s\n' "GIT_ASKPASS=$GIT_ASKPASS" "CUAN_GIT_ASKPASS_URL=$CUAN_GIT_ASKPASS_URL" "CUAN_GIT_ASKPASS_TOKEN=$CUAN_GIT_ASKPASS_TOKEN" "GIT_TERMINAL_PROMPT=$GIT_TERMINAL_PROMPT" >> "` + envDump + `"
fi
last=""
for arg in "$@"; do last="$arg"; done
case "$1" in
check-ref-format) exit 0;;
fetch) exit 0;;
clean) exit 0;;
clone) mkdir -p "$last";;
remote) [ "$2" = "get-url" ] && echo "https://example.com/repo.git"; exit 0;;
rev-parse)
  if [ "$2" = "--verify" ]; then echo "0123456789abcdef0123456789abcdef01234567"; exit 0; fi
  if [ "$2" = "--absolute-git-dir" ]; then echo "$(pwd)/.git"; fi
  exit 0;;
*) exit 0;;
esac
`
	if err := os.WriteFile(shim, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_SHIM_ENV_FILE", envDump)

	source := t.TempDir()
	gitEnv := []string{
		"GIT_ASKPASS=/tmp/cuan-fake-askpass.sh",
		"CUAN_GIT_ASKPASS_URL=http://127.0.0.1:8080/api/v1/projects/p/terminal/git-credentials",
		"CUAN_GIT_ASKPASS_TOKEN=askpass-token",
	}
	head := "0123456789abcdef0123456789abcdef01234567"
	if _, _, err := prepareIsolatedDeploymentCheckout(context.Background(), source, "project", "main", head, io.Discard, gitEnv); err != nil {
		t.Fatalf("prepareIsolatedDeploymentCheckout: %v", err)
	}
	raw, err := os.ReadFile(envDump)
	if err != nil {
		t.Fatalf("no git invocation recorded: %v", err)
	}
	joined := string(raw)
	for _, want := range []string{"GIT_ASKPASS=/tmp/cuan-fake-askpass.sh", "CUAN_GIT_ASKPASS_TOKEN=askpass-token", "GIT_TERMINAL_PROMPT=0"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected git command env to contain %q; got:\n%s", want, joined)
		}
	}
}
