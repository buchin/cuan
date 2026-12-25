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

func TestResendCLIExplicitSecretImportAndRedaction(t *testing.T) {
	t.Setenv("RESEND_FIXTURE", "re_private_fixture")
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "Bearer owner_fixture" {
			t.Error("missing owner auth")
		}
		if r.Method == "POST" {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["api_key"] != "re_private_fixture" || payload["from_email"] != "noreply@example.com" || payload["enabled"] != nil {
				t.Error("incorrect secret or policy changed")
			}
		}
		w.Write([]byte(`{"settings":{"has_api_key":true,"from_email":"noreply@example.com","api_key":"re_private_fixture","masked_api_key":"re_private_fixture","enabled":false}}`))
	}))
	defer server.Close()
	prev := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "owner_fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = prev })
	var out, errs bytes.Buffer
	if code := RunIntegrationCLI([]string{"resend", "set", "--key-from-env", "RESEND_FIXTURE", "--from-email", "noreply@example.com"}, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if strings.Contains(out.String()+errs.String(), "re_private_fixture") || !json.Valid(out.Bytes()) {
		t.Fatal("secret leaked")
	}
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "bound-fixture")
	out.Reset()
	errs.Reset()
	if code := RunIntegrationCLI([]string{"resend", "set", "--from-name", "Cuan"}, &out, &errs); code != 1 || requests != 1 {
		t.Fatal("bound task could mutate owner settings")
	}
}
func TestResendCLIRejectsUnsafeInputAndFailureBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte(`re_private_fixture`))
	}))
	defer server.Close()
	prev := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = prev })
	for _, args := range [][]string{{"resend", "show"}, {"resend", "set", "--api-key", "re_private_fixture"}, {"resend", "set", "--key-from-env", "MISSING_FIXTURE"}} {
		var out, errs bytes.Buffer
		if code := RunIntegrationCLI(args, &out, &errs); code == 0 {
			t.Fatal("unexpected success")
		}
		if strings.Contains(out.String()+errs.String(), "re_private_fixture") {
			t.Fatal("secret leaked in failure")
		}
	}
}

func TestResendCLIChangesEnabledOnlyExplicitly(t *testing.T) {
	for _, state := range []string{"true", "false"} {
		t.Run(state, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if len(payload) != 1 || payload["enabled"] != (state == "true") {
					t.Fatal("unexpected settings change", payload)
				}
				w.Write([]byte(`{"settings":{"has_api_key":true}}`))
			}))
			defer server.Close()
			previous := globalCuanClient
			globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
			defer func() { globalCuanClient = previous }()
			var out, errs bytes.Buffer
			if code := RunIntegrationCLI([]string{"resend", "set", "--enabled=" + state}, &out, &errs); code != 0 {
				t.Fatal(code, errs.String())
			}
		})
	}
}

func TestResendSendCLIProjectTerminalOnly(t *testing.T) {
	hits := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/projects/project-a/terminal/send-email" || r.Header.Get("Authorization") != "Bearer fixture" {
			http.NotFound(w, r)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		hits <- payload
		w.Write([]byte(`{"status":"sent","resend_email_id":"re_msg_7","recipients":["user@example.com"]}`))
	}))
	defer server.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	bodyFile := filepath.Join(t.TempDir(), "body.txt")
	if err := os.WriteFile(bodyFile, []byte("Isi pesan dari terminal"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "project-a")
	t.Setenv("CUAN_AUTH_TOKEN", "fixture")
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	sendArgs := []string{"resend", "send", "--to", "user@example.com", "--subject", "Halo", "--text-file", bodyFile}

	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "0")
	var out, errs bytes.Buffer
	if code := RunIntegrationCLI(sendArgs, &out, &errs); code == 0 {
		t.Fatal("send succeeded outside an authenticated project terminal")
	}
	select {
	case <-hits:
		t.Fatal("send reached the server outside a project terminal")
	default:
	}

	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "1")
	out.Reset()
	errs.Reset()
	if code := RunIntegrationCLI(sendArgs, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	payload := <-hits
	to, _ := payload["to"].([]any)
	if len(to) != 1 || to[0] != "user@example.com" || payload["subject"] != "Halo" || payload["text"] != "Isi pesan dari terminal" {
		t.Fatalf("unexpected send payload: %v", payload)
	}
	if !strings.Contains(out.String(), "re_msg_7") {
		t.Fatalf("send result missing provider id: %s", out.String())
	}

	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/fixture/task")
	out.Reset()
	errs.Reset()
	if code := RunIntegrationCLI(sendArgs, &out, &errs); code == 0 {
		t.Fatal("bound task obtained Owner email send")
	}
}

func TestInstaboxShowCLI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/settings/instabox" || r.Header.Get("Authorization") != "Bearer fixture" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"status":"success","settings":{"has_api_key":true,"masked_api_key":"re_****fixture","endpoint_url":"https://instabox.example.com","enabled":true,"validation_status":"valid"}}`))
	}))
	defer server.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = previous })
	var out, errs bytes.Buffer
	if code := RunIntegrationCLI([]string{"instabox", "show"}, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if !strings.Contains(out.String(), `"endpoint_url":"https://instabox.example.com"`) || !json.Valid(out.Bytes()) {
		t.Fatalf("unexpected instabox show output: %s", out.String())
	}
}

func TestInstaboxExecCLI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/settings/instabox/runner/exec" || r.Header.Get("Authorization") != "Bearer fixture" {
			http.NotFound(w, r)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["cmd"] != "cuan-runner --version" {
			http.Error(w, "bad cmd", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"stdout":"0.1.0\n","exitCode":0}`))
	}))
	defer server.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = previous })
	var out, errs bytes.Buffer
	if code := RunIntegrationCLI([]string{"instabox", "exec", "--cmd", "cuan-runner --version"}, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if !strings.Contains(out.String(), `"stdout":"0.1.0\n"`) {
		t.Fatalf("unexpected instabox exec output: %s", out.String())
	}
}
