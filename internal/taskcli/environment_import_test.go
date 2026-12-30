package taskcli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironmentImportSendsSecretBodyAndPrintsOnlyMetadata(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	const secret = "cli-fixture-secret-never-print"
	var receivedBody, receivedKey, receivedAuth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = readBody(r)
		receivedKey = r.Header.Get("X-Cuan-Environment-Key")
		receivedAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"key":"NEW_VPS_SSH_PRIVATE_KEY","status":"stored","stored_at":"2026-12-30T12:00:00Z","redacted_preview":"••••","debug":"` + secret + `"}`))
	}))
	defer api.Close()
	capPath := filepath.Join(t.TempDir(), "cap.json")
	if err := os.WriteFile(capPath, []byte(`{"api":"`+api.URL+`/api/v1/task-agent/task-1","token":"cap-token","task_id":"task-1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capPath)
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := RunWithInput([]string{"env-import", "--key", "NEW_VPS_SSH_PRIVATE_KEY", "--file", file}, strings.NewReader("ignored"), &out, &errOut)
	if code != 0 || receivedBody != secret || receivedKey != "NEW_VPS_SSH_PRIVATE_KEY" || receivedAuth != "Bearer cap-token" {
		t.Fatalf("env import request failed: code=%d stderr=%q", code, errOut.String())
	}
	if strings.Contains(out.String()+errOut.String(), secret) || strings.Contains(out.String()+errOut.String(), "debug") || !strings.Contains(out.String(), "redacted_preview") {
		t.Fatalf("secret or unapproved response fields leaked: stdout=%q stderr=%q", out.String(), errOut.String())
	}
}

func TestEnvironmentImportDoesNotPrintServerErrorBody(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	const secret = "error-fixture-secret-never-print"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"` + secret + `"}`))
	}))
	defer api.Close()
	capPath := filepath.Join(t.TempDir(), "cap.json")
	if err := os.WriteFile(capPath, []byte(`{"api":"`+api.URL+`/api/v1/task-agent/task-1","token":"cap-token","task_id":"task-1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capPath)
	var out, errOut bytes.Buffer
	code := RunWithInput([]string{"env-import", "--key", "KEY"}, strings.NewReader(secret), &out, &errOut)
	if code == 0 || strings.Contains(out.String()+errOut.String(), secret) || !strings.Contains(errOut.String(), "409") {
		t.Fatalf("error response was not safely redacted: code=%d stderr=%q", code, errOut.String())
	}
}

func TestEnvironmentImportReadsStdin(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := readBody(r)
		if body != "stdin-secret\n" || r.Header.Get("X-Cuan-Environment-Key") != "STDIN_SECRET" {
			t.Error("stdin secret was not sent as the opaque request body")
		}
		_, _ = w.Write([]byte(`{"key":"STDIN_SECRET","status":"stored","stored_at":"2026-12-30T12:00:00Z","redacted_preview":"••••"}`))
	}))
	defer api.Close()
	capPath := filepath.Join(t.TempDir(), "cap.json")
	if err := os.WriteFile(capPath, []byte(`{"api":"`+api.URL+`/api/v1/task-agent/task-1","token":"cap-token","task_id":"task-1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capPath)
	var out, errOut bytes.Buffer
	if code := RunWithInput([]string{"env-import", "--key", "STDIN_SECRET"}, strings.NewReader("stdin-secret\n"), &out, &errOut); code != 0 {
		t.Fatalf("stdin import failed: %s", errOut.String())
	}
}

func readBody(r *http.Request) (string, error) {
	b, err := io.ReadAll(r.Body)
	return string(b), err
}
