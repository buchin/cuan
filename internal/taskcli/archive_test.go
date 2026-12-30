package taskcli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveCommandStreamsResponseToWorkspaceFile(t *testing.T) {
	const archive = "archive bytes from task endpoint"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-capability" {
			t.Error("missing task capability")
		}
		switch r.URL.Path {
		case "/api/v1/task-agent/task-1/github/archive/buchin/cuanaff":
			if r.URL.Query().Get("ref") != "78c91cb" {
				t.Errorf("unexpected archive ref: %s", r.URL.String())
			}
			_, _ = w.Write([]byte(archive))
		case "/api/v1/task-agent/task-1/github/repository/buchin/cuanaff/metadata":
			_, _ = w.Write([]byte(`{"full_name":"buchin/cuanaff","created_at":"2018-03-04T05:06:07Z"}`))
		default:
			t.Errorf("unexpected task endpoint request: %s", r.URL.String())
		}
	}))
	defer api.Close()
	workspace := t.TempDir()
	oldAPI, hadAPI := os.LookupEnv("CUAN_TASK_CAPABILITY_JSON")
	defer func() {
		if hadAPI {
			_ = os.Setenv("CUAN_TASK_CAPABILITY_JSON", oldAPI)
		} else {
			_ = os.Unsetenv("CUAN_TASK_CAPABILITY_JSON")
		}
	}()
	_ = os.Setenv("CUAN_TASK_CAPABILITY_JSON", `{"api":"`+api.URL+`/api/v1/task-agent/task-1","token":"fixture-capability","task_id":"task-1"}`)
	oldDir, hadDir := os.LookupEnv("WORKSPACE_DIR")
	defer func() {
		if hadDir {
			_ = os.Setenv("WORKSPACE_DIR", oldDir)
		} else {
			_ = os.Unsetenv("WORKSPACE_DIR")
		}
	}()
	_ = os.Setenv("WORKSPACE_DIR", workspace)
	oldArtifacts, hadArtifacts := os.LookupEnv("CUAN_TASK_ARTIFACTS_DIR")
	defer func() {
		if hadArtifacts {
			_ = os.Setenv("CUAN_TASK_ARTIFACTS_DIR", oldArtifacts)
		} else {
			_ = os.Unsetenv("CUAN_TASK_ARTIFACTS_DIR")
		}
	}()
	_ = os.Setenv("CUAN_TASK_ARTIFACTS_DIR", workspace)

	var out, errOut bytes.Buffer
	output := filepath.Join(workspace, "repo.tar.gz")
	code := Run([]string{"archive", "--owner", "buchin", "--repo", "cuanaff", "--ref", "78c91cb", "--output", output}, &out, &errOut)
	if code != 0 {
		t.Fatalf("archive returned %d: %s", code, errOut.String())
	}
	got, err := os.ReadFile(filepath.Join(workspace, "repo.tar.gz"))
	if err != nil || string(got) != archive {
		t.Fatalf("archive output mismatch: %q err=%v", got, err)
	}
	out.Reset()
	errOut.Reset()
	code = Run([]string{"inspect-repo", "--owner", "buchin", "--name", "cuanaff"}, &out, &errOut)
	if code != 0 || !bytes.Contains(out.Bytes(), []byte(`"created_at":"2018-03-04T05:06:07Z"`)) {
		t.Fatalf("metadata command returned %d: out=%s err=%s", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = Run([]string{"get", "--output", "out.tar.gz"}, &out, &errOut)
	if code != 2 || !bytes.Contains(errOut.Bytes(), []byte("attachment or archive")) {
		t.Fatalf("expected updated --output error message, got code=%d err=%s", code, errOut.String())
	}
}

func TestArchiveCommandValidatesDestinationBeforeRequest(t *testing.T) {
	requested := false
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = true
		w.WriteHeader(http.StatusOK)
	}))
	defer api.Close()
	workspace := t.TempDir()
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", `{"api":"`+api.URL+`/api/v1/task-agent/task-1","token":"fixture-capability","task_id":"task-1"}`)
	t.Setenv("WORKSPACE_DIR", workspace)
	t.Setenv("CUAN_TASK_ARTIFACTS_DIR", workspace)

	var out, errOut bytes.Buffer
	code := Run([]string{"archive", "--owner", "buchin", "--repo", "cuanaff", "--output", "../escape.tar.gz"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit 2 for invalid archive path, got %d: %s", code, errOut.String())
	}
	if requested {
		t.Fatal("archive request was sent before validating destination path")
	}
}

func TestResolveAttachmentDestinationSessionPrefix(t *testing.T) {
	artifacts := t.TempDir()
	root, rel, ok := resolveAttachmentDestination("session:nested/cuanaff.tar.gz", artifacts)
	if !ok || root != artifacts || rel != filepath.Join("nested", "cuanaff.tar.gz") {
		t.Fatalf("unexpected session resolution: ok=%v root=%q rel=%q wantRoot=%q", ok, root, rel, artifacts)
	}
	for _, invalid := range []string{"session:", "session:.", "session:../escape.tar.gz", "session:/abs/file.tar.gz"} {
		if _, _, ok := resolveAttachmentDestination(invalid, artifacts); ok {
			t.Fatalf("expected %q to be rejected", invalid)
		}
	}
	if _, _, ok := resolveAttachmentDestination("session:cuanaff.tar.gz", ""); ok {
		t.Fatal("expected session: prefix without CUAN_TASK_ARTIFACTS_DIR to be rejected")
	}
}
