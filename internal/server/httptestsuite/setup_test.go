package httptestsuite

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/config"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server"
)

func isolateTestHome(t *testing.T) string {
	t.Helper()
	home := os.Getenv("HOME")
	if home == "" || strings.HasPrefix(home, "/tmp") || !strings.HasPrefix(filepath.Clean(home), os.TempDir()) {
		home = t.TempDir()
		t.Setenv("HOME", home)
	}
	return home
}

func setupTestChatServer(t *testing.T) (*server.Server, string) {
	srv, token, _ := setupTestChatServerWithAuth(t)
	return srv, token
}

func setupTestChatServerWithAuth(t *testing.T) (*server.Server, string, *auth.Service) {
	isolateTestHome(t)
	cfg := &config.Config{
		Environment: "testing",
		ServerPort:  "8080",
		AuthSecret:  "test-secret-key-32-chars-long!",
	}

	authStore := auth.NewMemoryStore()
	authSvc := auth.NewService(authStore)
	if err := authSvc.AutoSeedDefaultAdmin(context.Background()); err != nil {
		t.Fatalf("failed to auto seed admin: %v", err)
	}

	studioRepo := cuanDB.NewMemoryProjectStudioRepository()

	srv := server.NewServer(cfg, nil, authSvc)
	t.Cleanup(func() {
		srv.PrepareGracefulShutdown(0)
	})
	srv.StartBackgroundServices()
	srv.SetProjectStudioRepository(studioRepo)

	loginBody := []byte(`{"username":"admin","password":"whosyourdaddy"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return srv, resp.Token, authSvc
}
