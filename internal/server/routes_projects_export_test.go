package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/project"
)

func TestHandleExportProject(t *testing.T) {
	s, token := setupTestChatServer(t)
	ctx := context.Background()

	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# demo\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".env"), []byte("APP_SECRET=do-not-export\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &project.Project{
		ID:             "proj_export_test",
		Name:           "Export Demo",
		DefaultBranch:  "main",
		LocalPath:      work,
		EncryptedToken: "encrypted-gh-token",
		Metadata:       json.RawMessage(`{"env":{"KEY":"secret-env-val"},"description":"kept"}`),
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
	if err := s.projectSvc.Store().CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request rejected.
	unauth := httptest.NewRecorder()
	s.Router().ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj_export_test/export", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauth.Code)
	}

	// Missing project returns 404.
	missingReq := httptest.NewRequest(http.MethodGet, "/api/v1/projects/missing-proj/export", nil)
	missingReq.Header.Set("Authorization", "Bearer "+token)
	missing := httptest.NewRecorder()
	s.Router().ServeHTTP(missing, missingReq)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 missing project, got %d", missing.Code)
	}

	// Valid export streams sanitized zip.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj_export_test/export", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 exporting project, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "Export-Demo-export.zip") {
		t.Fatalf("unexpected content-disposition: %q", rec.Header().Get("Content-Disposition"))
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("invalid export zip: %v", err)
	}
	var gotReadme, gotManifest, gotDeploy bool
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		memberRaw, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(memberRaw, []byte("do-not-export")) || bytes.Contains(memberRaw, []byte("secret-env-val")) || bytes.Contains(memberRaw, []byte("encrypted-gh-token")) {
			t.Fatalf("archive member %s leaked secret: %s", f.Name, string(memberRaw))
		}
		switch f.Name {
		case "files/README.md":
			gotReadme = true
		case "manifest.json":
			gotManifest = true
			if !bytes.Contains(memberRaw, []byte("kept")) {
				t.Fatalf("expected non-sensitive metadata kept in manifest: %s", string(memberRaw))
			}
		case "DEPLOY.md":
			gotDeploy = true
		case "files/.env":
			t.Fatal("secret .env file must not be exported")
		}
	}
	if !gotReadme || !gotManifest || !gotDeploy {
		t.Fatalf("missing expected archive members: readme=%v manifest=%v deploy=%v", gotReadme, gotManifest, gotDeploy)
	}
}
