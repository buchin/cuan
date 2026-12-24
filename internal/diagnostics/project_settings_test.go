package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectSettingsGetAndUpdate(t *testing.T) {
	p := map[string]any{
		"id":             "proj-test-1",
		"name":           "TestApp",
		"repo_url":       "https://github.com/example/testapp",
		"default_branch": "main",
		"updated_at":     "2026-11-14T00:00:00Z",
		"metadata": map[string]any{
			"cuan_settings": map[string]any{
				"goal":          "Build great app",
				"instructions":  "Follow DoD",
				"environment":   "API_KEY=fixture-secret",
				"deploy_branch": "production",
				"deploy_script": "bash scripts/deploy.sh",
				"auto_deploy":   true,
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal("missing authorization")
		}
		if r.Method == http.MethodPatch {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal("invalid json body", err)
			}
			if body["expected_updated_at"] != p["updated_at"] {
				t.Fatal("missing or incorrect expected_updated_at")
			}
			settings := p["metadata"].(map[string]any)["cuan_settings"].(map[string]any)
			if ds, ok := body["deploy_script"].(string); ok {
				settings["deploy_script"] = ds
			}
			if ad, ok := body["auto_deploy"].(bool); ok {
				settings["auto_deploy"] = ad
			}
			if db, ok := body["deploy_branch"].(string); ok {
				settings["deploy_branch"] = db
			}
			p["updated_at"] = "2026-11-14T00:00:01Z"
		}
		json.NewEncoder(w).Encode(p)
	}))
	defer server.Close()

	client := &CuanClient{BaseURL: server.URL, AuthToken: "test-token", HTTPClient: server.Client()}

	// Test Get
	settings, err := client.GetProjectSettings(context.Background(), "proj-test-1")
	if err != nil {
		t.Fatal("GetProjectSettings failed:", err)
	}
	if settings.DeployScript != "bash scripts/deploy.sh" || !settings.AutoDeploy || settings.DeployBranch != "production" {
		t.Fatalf("unexpected settings: %+v", settings)
	}

	// Ensure secret environment is not leaked
	raw, _ := json.Marshal(settings)
	if strings.Contains(string(raw), "fixture-secret") {
		t.Fatal("environment secret leaked in settings output")
	}

	// Test Update
	newScript := "echo updated deploy"
	newAutoDeploy := false
	updated, err := client.UpdateProjectSettings(context.Background(), "proj-test-1", &newScript, nil, &newAutoDeploy)
	if err != nil {
		t.Fatal("UpdateProjectSettings failed:", err)
	}
	if updated.DeployScript != newScript || updated.AutoDeploy != false {
		t.Fatalf("updated settings mismatch: %+v", updated)
	}
}

func TestProjectSettingsCLIRun(t *testing.T) {
	p := map[string]any{
		"id":             "proj-test-cli",
		"name":           "TestApp",
		"repo_url":       "https://github.com/example/testapp",
		"default_branch": "main",
		"updated_at":     "2026-11-14T00:00:00Z",
		"metadata": map[string]any{
			"cuan_settings": map[string]any{
				"deploy_script": "old script",
				"auto_deploy":   true,
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			settings := p["metadata"].(map[string]any)["cuan_settings"].(map[string]any)
			if ds, ok := body["deploy_script"].(string); ok {
				settings["deploy_script"] = ds
			}
			if ad, ok := body["auto_deploy"].(bool); ok {
				settings["auto_deploy"] = ad
			}
			p["updated_at"] = "2026-11-14T00:00:02Z"
		}
		json.NewEncoder(w).Encode(p)
	}))
	defer server.Close()

	origClient := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "test-token", HTTPClient: server.Client()}
	defer func() { globalCuanClient = origClient }()

	var out, errOut bytes.Buffer
	code := runProjectSettingsCLI([]string{"show", "proj-test-cli"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("cli show failed code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "old script") {
		t.Fatalf("expected old script in output: %s", out.String())
	}

	out.Reset()
	errOut.Reset()
	code = runProjectSettingsCLI([]string{"set", "proj-test-cli", "--deploy-script", "new script", "--auto-deploy", "false"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("cli set failed code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "new script") || !strings.Contains(out.String(), `"auto_deploy":false`) {
		t.Fatalf("expected new script and auto_deploy false in output: %s", out.String())
	}
}

func TestProjectListAndGetCLI(t *testing.T) {
	projects := []map[string]any{
		{
			"id":             "proj_alpha",
			"name":           "Alpha Project",
			"repo_url":       "https://github.com/example/alpha",
			"default_branch": "main",
			"webhook_secret": "synthetic-webhook-secret",
			"metadata": map[string]any{
				"deploy_webhook_secret": "synthetic-deploy-secret",
				"cuan_settings": map[string]any{
					"goal":        "Keep this visible",
					"environment": "API_TOKEN=synthetic-environment-secret",
				},
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/projects" {
			_ = json.NewEncoder(w).Encode(map[string]any{"projects": projects, "total": len(projects)})
			return
		}
		if r.URL.Path == "/api/v1/projects/proj_alpha" {
			_ = json.NewEncoder(w).Encode(projects[0])
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	origClient := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "test-token", HTTPClient: server.Client()}
	defer func() { globalCuanClient = origClient }()

	var out, errOut bytes.Buffer
	code := RunProjectCLI([]string{"list"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("cli list failed code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "proj_alpha") {
		t.Fatalf("expected proj_alpha in list output: %s", out.String())
	}

	out.Reset()
	errOut.Reset()
	code = RunProjectCLI([]string{"get", "proj_alpha"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("cli get failed code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Alpha Project") {
		t.Fatalf("expected Alpha Project in get output: %s", out.String())
	}
	for _, secret := range []string{"synthetic-webhook-secret", "synthetic-deploy-secret", "synthetic-environment-secret"} {
		if strings.Contains(out.String(), secret) {
			t.Fatalf("project get leaked a project credential: %s", secret)
		}
	}
	if !strings.Contains(out.String(), "[REDACTED: use get_project_environment]") || !strings.Contains(out.String(), "Keep this visible") {
		t.Fatalf("project get should redact credentials and retain unrelated settings: %s", out.String())
	}
}

func TestRunProjectDeploymentsCLI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/projects/proj_alpha/deployments":
			_, _ = w.Write([]byte(`{"project_id":"proj_alpha","deployments":[{"id":"dep_1","status":"failed","short_sha":"451d24b"}],"total":1}`))
		case r.Method == "GET" && r.URL.Path == "/api/v1/projects/proj_alpha/deployments/dep_1":
			_, _ = w.Write([]byte(`{"id":"dep_1","status":"failed","error_message":"build timeout"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	origClient := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: srv.URL, AuthToken: "test-tok", HTTPClient: srv.Client()}
	defer func() { globalCuanClient = origClient }()

	var out, errOut bytes.Buffer
	if code := RunProjectCLI([]string{"deployments", "proj_alpha", "--limit", "5"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("deployments CLI failed code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "dep_1") {
		t.Fatalf("expected dep_1 in deployments output: %s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := RunProjectCLI([]string{"deployment", "proj_alpha", "dep_1"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("deployment CLI failed code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "build timeout") {
		t.Fatalf("expected build timeout in deployment detail output: %s", out.String())
	}
}
