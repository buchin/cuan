package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loginTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/login":
			var req struct {
				Username string `json:"username"`
				Password string `json:"password"`
				Remember bool   `json:"remember"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode login request: %v", err)
			}
			if !req.Remember {
				t.Errorf("login did not request remember=true")
			}
			if req.Username != "owner" || req.Password != "secret" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid email or password"}`))
				return
			}
			_, _ = w.Write([]byte(`{"token":"test-token-1234567890","refresh_token":"test-refresh-1234567890","owner":{"username":"owner","email":"owner@example.com"}}`))
		case "/api/v1/auth/me":
			if r.Header.Get("Authorization") != "Bearer test-token-1234567890" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"owner":{"username":"owner","email":"owner@example.com"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestRunLoginCLISavesVerifiedToken(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	t.Setenv("CUAN_PASSWORD", "secret")
	t.Setenv("CUAN_USERNAME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	api := loginTestServer(t)
	defer api.Close()

	var out, errOut bytes.Buffer
	code := RunLoginCLI([]string{"owner", "--api-url", api.URL}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("login exit=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	if strings.Contains(out.String(), "test-token-1234567890") {
		t.Fatalf("full token leaked to stdout: %q", out.String())
	}
	if !strings.Contains(out.String(), "owner") {
		t.Fatalf("success output missing identity: %q", out.String())
	}

	configPath := filepath.Join(home, ".cuan", "config.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]string
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["auth_token"] != "test-token-1234567890" || cfg["api_url"] != api.URL {
		t.Fatalf("saved config = %+v", cfg)
	}
	if cfg["refresh_token"] != "test-refresh-1234567890" {
		t.Fatalf("saved config missing refresh token: %+v", cfg)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("config mode = %o, want 0600", perm)
	}
}

func TestRunLoginCLIPromptsAndRejectsBadPassword(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	t.Setenv("CUAN_PASSWORD", "")
	t.Setenv("CUAN_USERNAME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	api := loginTestServer(t)
	defer api.Close()

	var out, errOut bytes.Buffer
	code := RunLoginCLI([]string{"--api-url", api.URL}, strings.NewReader("owner\nwrong\n"), &out, &errOut)
	if code != 1 {
		t.Fatalf("bad password exit=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "invalid email or password") {
		t.Fatalf("stderr missing server error: %q", errOut.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".cuan", "config.json")); !os.IsNotExist(err) {
		t.Fatal("failed login must not write config")
	}
}

func TestRunLoginCLIBlockedInTaskSession(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/tmp/capability")
	t.Setenv("CUAN_PASSWORD", "secret")
	var out, errOut bytes.Buffer
	if code := RunLoginCLI([]string{"owner"}, strings.NewReader(""), &out, &errOut); code == 0 {
		t.Fatal("bound task session must not login as owner")
	}
}
