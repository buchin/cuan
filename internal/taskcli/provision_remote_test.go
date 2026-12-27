package taskcli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProvisionRemoteSendsStdinPayloadAndRedactsSecrets(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	const secretKey = "sk-live-super-secret-value-never-print"
	const headerVal = "hdr-secret-value-never-print"

	var gotMethod, gotPath, gotAuth string
	var gotBody map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.WriteHeader(http.StatusOK)
		// Intentionally echo secrets from a simulated buggy server to verify client-side redaction.
		_, _ = w.Write([]byte(`{"status":"connected","app_id":"custom-mcp-1","project_id":"proj_a","name":"Docs MCP","base_url":"https://mcp.example.com/v1","transport":"http","tool_count":2,"tools":["search","fetch"],"api_key_stored":true,"debug":"` + secretKey + ` ` + headerVal + `"}`))
	}))
	defer api.Close()

	capPath := filepath.Join(t.TempDir(), "cap.json")
	capRaw, _ := json.Marshal(Capability{
		API:    api.URL + "/api/v1/task-agent/task_rw_1",
		Token:  "task-cap-secret-token",
		TaskID: "task_rw_1",
	})
	if err := os.WriteFile(capPath, capRaw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capPath)

	payload := `{"name":"Docs MCP","base_url":"https://mcp.example.com/v1","transport":"http","api_key":"` + secretKey + `","headers":{"X-Custom-Auth":"` + headerVal + `"}}`
	var out, errOut bytes.Buffer
	code := RunWithInput([]string{"provision-remote"}, strings.NewReader(payload), &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d: stderr=%s", code, errOut.String())
	}
	if gotMethod != http.MethodPost || gotPath != "/api/v1/task-agent/task_rw_1/apps/provision-remote" {
		t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer task-cap-secret-token" {
		t.Fatalf("missing or wrong bearer authorization")
	}
	if gotBody["base_url"] != "https://mcp.example.com/v1" || gotBody["api_key"] != secretKey {
		t.Fatalf("payload was not forwarded intact: %+v", gotBody)
	}
	combined := out.String() + errOut.String()
	for _, secret := range []string{secretKey, headerVal, "task-cap-secret-token"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("secret leaked in CLI output: %q", combined)
		}
	}
	if !strings.Contains(out.String(), `"api_key_stored":true`) {
		t.Fatalf("expected non-secret metadata in stdout, got %q", out.String())
	}
}

func TestProvisionRemoteRejectsInvalidPayloadsLocally(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	called := false
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer api.Close()

	capPath := filepath.Join(t.TempDir(), "cap.json")
	capRaw, _ := json.Marshal(Capability{
		API:    api.URL + "/api/v1/task-agent/task_rw_1",
		Token:  "cap-token",
		TaskID: "task_rw_1",
	})
	if err := os.WriteFile(capPath, capRaw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capPath)

	cases := []struct {
		name    string
		args    []string
		payload string
		wantErr string
	}{
		{
			name:    "non-https base_url",
			args:    []string{"provision-remote"},
			payload: `{"name":"Plain","base_url":"http://mcp.example.com/v1","api_key":"secret-1"}`,
			wantErr: "https://",
		},
		{
			name:    "stdio transport",
			args:    []string{"provision-remote"},
			payload: `{"name":"Stdio","base_url":"https://mcp.example.com/v1","transport":"stdio"}`,
			wantErr: "http or sse",
		},
		{
			name:    "unknown field allow_private_network",
			args:    []string{"provision-remote"},
			payload: `{"name":"Priv","base_url":"https://mcp.example.com/v1","allow_private_network":true}`,
			wantErr: "invalid provision-remote JSON payload",
		},
		{
			name:    "missing name",
			args:    []string{"provision-remote"},
			payload: `{"base_url":"https://mcp.example.com/v1"}`,
			wantErr: "name is required",
		},
		{
			name:    "empty stdin",
			args:    []string{"provision-remote"},
			payload: `   `,
			wantErr: "non-empty JSON",
		},
		{
			name:    "cli flag rejected",
			args:    []string{"provision-remote", "--name", "Bad"},
			payload: `{"name":"Bad","base_url":"https://mcp.example.com/v1"}`,
			wantErr: "unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := RunWithInput(tc.args, strings.NewReader(tc.payload), &out, &errOut)
			if code == 0 {
				t.Fatalf("expected non-zero exit for %s, stdout=%q", tc.name, out.String())
			}
			if strings.Contains(out.String()+errOut.String(), "secret-1") {
				t.Fatalf("secret leaked for %s", tc.name)
			}
			if tc.wantErr != "unknown" && !strings.Contains(errOut.String(), tc.wantErr) {
				t.Fatalf("expected %q in stderr, got %q", tc.wantErr, errOut.String())
			}
		})
	}
	if called {
		t.Fatal("invalid local payload must not hit the server")
	}
}

func TestProvisionRemoteRedactsSecretsOnServerError(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	const secretKey = "err-secret-never-echo"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"cannot modify a connector outside the task project: ` + secretKey + `"}`))
	}))
	defer api.Close()

	capPath := filepath.Join(t.TempDir(), "cap.json")
	capRaw, _ := json.Marshal(Capability{
		API:    api.URL + "/api/v1/task-agent/task_rw_1",
		Token:  "cap-secret-tok",
		TaskID: "task_rw_1",
	})
	if err := os.WriteFile(capPath, capRaw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capPath)

	var out, errOut bytes.Buffer
	code := RunWithInput([]string{"provision-remote"}, strings.NewReader(`{"id":"other-project-mcp","name":"Other","base_url":"https://mcp.example.com/v1","api_key":"`+secretKey+`"}`), &out, &errOut)
	if code == 0 {
		t.Fatal("expected failure for 403")
	}
	if strings.Contains(out.String()+errOut.String(), secretKey) || strings.Contains(out.String()+errOut.String(), "cap-secret-tok") {
		t.Fatalf("secret leaked on 403 error: %s", errOut.String())
	}
	if !strings.Contains(errOut.String(), "Task API 403") {
		t.Fatalf("expected HTTP 403 error message, got %q", errOut.String())
	}
}
