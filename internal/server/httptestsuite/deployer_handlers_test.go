package httptestsuite

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/deployer"
	"github.com/buchin/cuan/internal/server"
)

func setupTestServerWithDeployer(t *testing.T) (*server.Server, *deployer.LocalDriver, string) {
	srv, driver, tempDir, _ := setupTestServerWithDeployerAuth(t)
	return srv, driver, tempDir
}

func setupTestServerWithDeployerAuth(t *testing.T) (*server.Server, *deployer.LocalDriver, string, string) {
	ownerToken, _ := "", ""
	srv, driver, tempDir, ownerToken, _ := setupTestServerWithDeployerTokens(t)
	_ = ownerToken
	return srv, driver, tempDir, ownerToken
}

func setupTestServerWithDeployerTokens(t *testing.T) (*server.Server, *deployer.LocalDriver, string, string, string) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "cuan-deployer-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	cfg := &config.Config{
		Environment: "test",
		BaseDomain:  "cuan.localhost",
		AuthSecret:  "test-secret",
	}

	storage, err := deployer.NewStorageEngine(filepath.Join(tempDir, "deployments"))
	if err != nil {
		t.Fatalf("failed to create storage engine: %v", err)
	}
	store := deployer.NewMemoryStore()
	pool := deployer.NewPortPool()

	caddyCfg := deployer.CaddyConfig{
		AdminURL:   "http://127.0.0.1:9999", // mock / disabled
		BaseDomain: "cuan.localhost",
	}
	router := deployer.NewCaddyRouter(caddyCfg)
	driver := deployer.NewLocalDriverWithRouter(storage, store, pool, router)

	authStore := auth.NewMemoryStore()
	authSvc := auth.NewService(authStore)
	ctx := context.Background()
	ownerSetup, err := authSvc.Setup(ctx, "owner@deployer.test", "ownerPassword123")
	if err != nil {
		t.Fatalf("failed to setup owner: %v", err)
	}
	invite, err := authSvc.CreateInvite(ctx, ownerSetup.Owner.ID, "member@deployer.test", auth.RoleMember)
	if err != nil {
		t.Fatalf("failed to create member invite: %v", err)
	}
	memberResp, err := authSvc.AcceptInvite(ctx, invite.Token, "Member", "memberPassword123")
	if err != nil {
		t.Fatalf("failed to accept member invite: %v", err)
	}

	srv := server.NewServer(cfg, nil, authSvc)
	srv.SetDeployerDriver(driver)

	return srv, driver, tempDir, ownerSetup.Token, memberResp.Token
}

func withBearer(req *http.Request, token string) *http.Request {
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

func createZipArchive(files map[string]string) ([]byte, error) {
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)

	for name, content := range files {
		f, err := zw.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := f.Write([]byte(content)); err != nil {
			return nil, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func TestDeployerHandlers_ListEmpty(t *testing.T) {
	srv, _, tempDir, token := setupTestServerWithDeployerAuth(t)
	defer os.RemoveAll(tempDir)

	req := withBearer(httptest.NewRequest("GET", "/api/deployments", nil), token)
	rec := httptest.NewRecorder()

	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var res struct {
		Deployments []deployer.Deployment `json:"deployments"`
		Count       int                   `json:"count"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
		t.Fatalf("failed to decode json response: %v", err)
	}

	if len(res.Deployments) != 0 || res.Count != 0 {
		t.Errorf("expected 0 deployments, got %d", res.Count)
	}
}

func TestDeployerHandlers_UploadZip_StaticSuccess(t *testing.T) {
	srv, _, tempDir, token := setupTestServerWithDeployerAuth(t)
	defer os.RemoveAll(tempDir)

	zipData, err := createZipArchive(map[string]string{
		"index.html": "<!DOCTYPE html><html><body><h1>Hello Cuan</h1></body></html>",
	})
	if err != nil {
		t.Fatalf("create zip archive: %v", err)
	}

	body := new(bytes.Buffer)
	mw := multipart.NewWriter(body)

	part, err := mw.CreateFormFile("file", "my-portfolio.zip")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(zipData); err != nil {
		t.Fatalf("write zip part: %v", err)
	}

	_ = mw.WriteField("project_name", "My Static Portfolio")
	_ = mw.WriteField("slug", "my-portfolio")
	_ = mw.WriteField("env_vars", `{"APP_ENV":"production"}`)
	_ = mw.Close()

	req := withBearer(httptest.NewRequest("POST", "/api/deployments/upload", body), token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()

	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}

	var res deployer.DeploymentResult
	if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if res.Deployment == nil {
		t.Fatal("expected non-nil deployment in result")
	}

	if res.Deployment.ProjectName != "My Static Portfolio" {
		t.Errorf("expected project name 'My Static Portfolio', got '%s'", res.Deployment.ProjectName)
	}

	if res.Deployment.Slug != "my-portfolio" {
		t.Errorf("expected slug 'my-portfolio', got '%s'", res.Deployment.Slug)
	}

	if res.DetectedRuntime != deployer.RuntimeStatic {
		t.Errorf("expected detected runtime 'static', got '%s'", res.DetectedRuntime)
	}
}

func TestDeployerHandlers_UploadZip_ZipSlipRejected(t *testing.T) {
	srv, _, tempDir, token := setupTestServerWithDeployerAuth(t)
	defer os.RemoveAll(tempDir)

	// Create malicious zip with path traversal
	zipData, err := createZipArchive(map[string]string{
		"../../evil.txt": "compromised",
	})
	if err != nil {
		t.Fatalf("create evil zip archive: %v", err)
	}

	body := new(bytes.Buffer)
	mw := multipart.NewWriter(body)

	part, err := mw.CreateFormFile("file", "malicious.zip")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(zipData); err != nil {
		t.Fatalf("write evil zip: %v", err)
	}
	_ = mw.WriteField("project_name", "Evil App")
	_ = mw.Close()

	req := withBearer(httptest.NewRequest("POST", "/api/deployments/upload", body), token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()

	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for ZipSlip, got %d: %s", rec.Code, rec.Body.String())
	}

	if !bytes.Contains(rec.Body.Bytes(), []byte("security violation")) {
		t.Errorf("expected security violation error message, got: %s", rec.Body.String())
	}
}

func TestDeployerHandlers_CreateGitDeployment(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping git deployment test in short mode")
	}
	srv, _, tempDir, token := setupTestServerWithDeployerAuth(t)
	defer os.RemoveAll(tempDir)

	sourceRepo := filepath.Join(tempDir, "source-repo")
	_ = os.MkdirAll(sourceRepo, 0755)
	_ = exec.Command("git", "init", sourceRepo).Run()
	_ = exec.Command("git", "-C", sourceRepo, "config", "user.name", "Test").Run()
	_ = exec.Command("git", "-C", sourceRepo, "config", "user.email", "test@test.local").Run()
	_ = os.WriteFile(filepath.Join(sourceRepo, "package.json"), []byte(`{"name":"test"}`), 0644)
	_ = exec.Command("git", "-C", sourceRepo, "add", ".").Run()
	_ = exec.Command("git", "-C", sourceRepo, "commit", "-m", "initial").Run()
	_ = exec.Command("git", "-C", sourceRepo, "branch", "-M", "main").Run()

	payload := map[string]interface{}{
		"project_name": "Test Git App",
		"repo_url":     sourceRepo,
		"branch":       "main",
		"runtime":      "nodejs",
		"env_vars": map[string]string{
			"NODE_ENV": "production",
		},
	}
	jsonBytes, _ := json.Marshal(payload)

	req := withBearer(httptest.NewRequest("POST", "/api/deployments/git", bytes.NewReader(jsonBytes)), token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}

	var res deployer.DeploymentResult
	if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if res.Deployment == nil || res.Deployment.ProjectName != "Test Git App" {
		t.Errorf("unexpected deployment result: %+v", res.Deployment)
	}

	if res.Deployment.SourceType != deployer.SourceTypeGit {
		t.Errorf("expected source_type 'git', got '%s'", res.Deployment.SourceType)
	}
}

func TestDeployerHandlers_Lifecycle(t *testing.T) {
	srv, _, tempDir, token := setupTestServerWithDeployerAuth(t)
	defer os.RemoveAll(tempDir)

	// 1. Upload a static project
	zipData, err := createZipArchive(map[string]string{
		"index.html": "<!DOCTYPE html><html><body><h1>Lifecycle Test</h1></body></html>",
	})
	if err != nil {
		t.Fatalf("create zip archive: %v", err)
	}

	body := new(bytes.Buffer)
	mw := multipart.NewWriter(body)
	part, _ := mw.CreateFormFile("file", "lifecycle.zip")
	_, _ = part.Write(zipData)
	_ = mw.WriteField("project_name", "Lifecycle Project")
	_ = mw.WriteField("slug", "lifecycle-test")
	_ = mw.Close()

	reqUpload := withBearer(httptest.NewRequest("POST", "/api/deployments/upload", body), token)
	reqUpload.Header.Set("Content-Type", mw.FormDataContentType())
	recUpload := httptest.NewRecorder()
	srv.Router().ServeHTTP(recUpload, reqUpload)

	if recUpload.Code != http.StatusCreated {
		t.Fatalf("upload failed: %d %s", recUpload.Code, recUpload.Body.String())
	}

	var uploadRes deployer.DeploymentResult
	_ = json.NewDecoder(recUpload.Body).Decode(&uploadRes)
	depID := uploadRes.Deployment.ID

	// 2. Get deployment details & health
	reqGet := withBearer(httptest.NewRequest("GET", "/api/deployments/"+depID, nil), token)
	recGet := httptest.NewRecorder()
	srv.Router().ServeHTTP(recGet, reqGet)

	if recGet.Code != http.StatusOK {
		t.Fatalf("get deployment failed: %d %s", recGet.Code, recGet.Body.String())
	}

	// 3. Start deployment
	reqStart := withBearer(httptest.NewRequest("POST", "/api/deployments/"+depID+"/start", nil), token)
	recStart := httptest.NewRecorder()
	srv.Router().ServeHTTP(recStart, reqStart)

	if recStart.Code != http.StatusOK {
		t.Fatalf("start deployment failed: %d %s", recStart.Code, recStart.Body.String())
	}

	var startRes struct {
		Status     string              `json:"status"`
		Deployment deployer.Deployment `json:"deployment"`
	}
	_ = json.NewDecoder(recStart.Body).Decode(&startRes)

	if startRes.Status != "running" || startRes.Deployment.Status != deployer.StatusRunning {
		t.Errorf("expected running status, got: %+v", startRes)
	}

	time.Sleep(100 * time.Millisecond)

	// 4. Check Health
	reqHealth := withBearer(httptest.NewRequest("GET", "/api/deployments/"+depID+"/health", nil), token)
	recHealth := httptest.NewRecorder()
	srv.Router().ServeHTTP(recHealth, reqHealth)

	if recHealth.Code != http.StatusOK {
		t.Fatalf("health check failed: %d %s", recHealth.Code, recHealth.Body.String())
	}

	// 5. Get Logs
	reqLogs := withBearer(httptest.NewRequest("GET", "/api/deployments/"+depID+"/logs?limit=50", nil), token)
	recLogs := httptest.NewRecorder()
	srv.Router().ServeHTTP(recLogs, reqLogs)

	if recLogs.Code != http.StatusOK {
		t.Fatalf("get logs failed: %d %s", recLogs.Code, recLogs.Body.String())
	}

	var logsRes struct {
		Logs  []deployer.LogEntry `json:"logs"`
		Count int                 `json:"count"`
	}
	_ = json.NewDecoder(recLogs.Body).Decode(&logsRes)
	if logsRes.Count == 0 {
		t.Logf("Note: logs count is %d (system logs expected)", logsRes.Count)
	}

	// 6. Restart deployment
	reqRestart := withBearer(httptest.NewRequest("POST", "/api/deployments/"+depID+"/restart", nil), token)
	recRestart := httptest.NewRecorder()
	srv.Router().ServeHTTP(recRestart, reqRestart)

	if recRestart.Code != http.StatusOK {
		t.Fatalf("restart deployment failed: %d %s", recRestart.Code, recRestart.Body.String())
	}

	// 7. Stop deployment
	reqStop := withBearer(httptest.NewRequest("POST", "/api/deployments/"+depID+"/stop", nil), token)
	recStop := httptest.NewRecorder()
	srv.Router().ServeHTTP(recStop, reqStop)

	if recStop.Code != http.StatusOK {
		t.Fatalf("stop deployment failed: %d %s", recStop.Code, recStop.Body.String())
	}

	var stopRes struct {
		Status     string              `json:"status"`
		Deployment deployer.Deployment `json:"deployment"`
	}
	_ = json.NewDecoder(recStop.Body).Decode(&stopRes)
	if stopRes.Status != "stopped" || stopRes.Deployment.Status != deployer.StatusStopped {
		t.Errorf("expected stopped status, got: %+v", stopRes)
	}

	// 8. Delete deployment
	reqDelete := withBearer(httptest.NewRequest("DELETE", "/api/deployments/"+depID, nil), token)
	recDelete := httptest.NewRecorder()
	srv.Router().ServeHTTP(recDelete, reqDelete)

	if recDelete.Code != http.StatusOK {
		t.Fatalf("delete deployment failed: %d %s", recDelete.Code, recDelete.Body.String())
	}

	// 9. Verify 404 after delete
	reqGetAfter := withBearer(httptest.NewRequest("GET", "/api/deployments/"+depID, nil), token)
	recGetAfter := httptest.NewRecorder()
	srv.Router().ServeHTTP(recGetAfter, reqGetAfter)

	if recGetAfter.Code != http.StatusNotFound {
		t.Errorf("expected 404 after delete, got %d", recGetAfter.Code)
	}
}

type mockDeployDriverWithRequestTracking struct {
	deployer.DeployDriver
	lastReq *deployer.DeploymentRequest
}

func (m *mockDeployDriverWithRequestTracking) Deploy(ctx context.Context, req deployer.DeploymentRequest) (*deployer.DeploymentResult, error) {
	m.lastReq = &req
	return &deployer.DeploymentResult{
		Deployment: &deployer.Deployment{
			ID:          "dep_mock_server_id_test",
			ServerID:    req.ServerID,
			ProjectName: req.ProjectName,
			Slug:        req.Slug,
			Status:      deployer.StatusPending,
		},
		DetectedRuntime: req.Runtime,
		Status:          deployer.StatusPending,
	}, nil
}

func TestDeployerHandlers_ServerID_Routing(t *testing.T) {
	srv, _, tempDir, token := setupTestServerWithDeployerAuth(t)
	defer os.RemoveAll(tempDir)

	mockDrv := &mockDeployDriverWithRequestTracking{}
	srv.SetDeployerDriver(mockDrv)

	// 1. JSON Create Deployment with server_id
	createPayload := map[string]interface{}{
		"server_id":    "srv_remote_byos_vps",
		"project_name": "BYOS Project",
		"source_type":  "git",
		"source_ref":   "https://github.com/cuan/test-app",
	}
	body, _ := json.Marshal(createPayload)
	reqJSON := withBearer(httptest.NewRequest("POST", "/api/deployments", bytes.NewReader(body)), token)
	reqJSON.Header.Set("Content-Type", "application/json")
	recJSON := httptest.NewRecorder()

	srv.Router().ServeHTTP(recJSON, reqJSON)

	if recJSON.Code != http.StatusCreated {
		t.Fatalf("create deployment failed: %d %s", recJSON.Code, recJSON.Body.String())
	}

	if mockDrv.lastReq == nil || mockDrv.lastReq.ServerID != "srv_remote_byos_vps" {
		t.Errorf("expected mock driver to receive ServerID 'srv_remote_byos_vps', got: %+v", mockDrv.lastReq)
	}

	var jsonRes struct {
		Deployment deployer.Deployment `json:"deployment"`
	}
	if err := json.NewDecoder(recJSON.Body).Decode(&jsonRes); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if jsonRes.Deployment.ServerID != "srv_remote_byos_vps" {
		t.Errorf("expected response deployment.server_id to be 'srv_remote_byos_vps', got %s", jsonRes.Deployment.ServerID)
	}

	// 2. Multipart ZIP Upload with server_id form field
	zipBytes, err := createZipArchive(map[string]string{
		"index.php": "<?php echo 1; ?>",
	})
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}

	var multipartBuf bytes.Buffer
	mw := multipart.NewWriter(&multipartBuf)
	_ = mw.WriteField("project_name", "Uploaded BYOS App")
	_ = mw.WriteField("server_id", "srv_upload_vps_99")
	part, _ := mw.CreateFormFile("file", "app.zip")
	_, _ = part.Write(zipBytes)
	_ = mw.Close()

	reqUpload := withBearer(httptest.NewRequest("POST", "/api/deployments/upload", &multipartBuf), token)
	reqUpload.Header.Set("Content-Type", mw.FormDataContentType())
	recUpload := httptest.NewRecorder()

	srv.Router().ServeHTTP(recUpload, reqUpload)

	if recUpload.Code != http.StatusCreated {
		t.Fatalf("upload deployment failed: %d %s", recUpload.Code, recUpload.Body.String())
	}

	if mockDrv.lastReq == nil || mockDrv.lastReq.ServerID != "srv_upload_vps_99" {
		t.Errorf("expected mock driver to receive ServerID 'srv_upload_vps_99', got: %+v", mockDrv.lastReq)
	}

	var uploadRes struct {
		Deployment deployer.Deployment `json:"deployment"`
	}
	if err := json.NewDecoder(recUpload.Body).Decode(&uploadRes); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	if uploadRes.Deployment.ServerID != "srv_upload_vps_99" {
		t.Errorf("expected upload response deployment.server_id to be 'srv_upload_vps_99', got %s", uploadRes.Deployment.ServerID)
	}
}

func TestDeployerHandlers_RemoteLogsStreaming(t *testing.T) {
	srv, _, tempDir, token := setupTestServerWithDeployerAuth(t)
	defer os.RemoveAll(tempDir)

	store := deployer.NewMemoryStore()
	depID := "dep_remote_log_api_test"
	_ = store.CreateDeployment(context.Background(), &deployer.Deployment{
		ID:          depID,
		ServerID:    "srv_remote_1",
		ProjectName: "Remote Logs App",
		Slug:        "remote-logs-app",
		Status:      deployer.StatusRunning,
	})

	_ = store.AppendLog(context.Background(), &deployer.LogEntry{
		DeploymentID: depID,
		Stream:       deployer.StreamStdout,
		Message:      "remote log line 1: booting app",
		Timestamp:    time.Now().UTC(),
	})
	_ = store.AppendLog(context.Background(), &deployer.LogEntry{
		DeploymentID: depID,
		Stream:       deployer.StreamStdout,
		Message:      "remote log line 2: request served 200 OK",
		Timestamp:    time.Now().UTC(),
	})

	storage, _ := deployer.NewStorageEngine(filepath.Join(tempDir, "deployments_remote"))
	pool := deployer.NewPortPool()
	caddyCfg := deployer.DefaultCaddyConfig()
	router := deployer.NewCaddyRouter(caddyCfg)
	localDrv := deployer.NewLocalDriverWithRouter(storage, store, pool, router)

	srvRepo := cuanDB.NewMemoryServerRepository()
	vault := crypto.DefaultKeyVault()
	sshMgr := deployer.NewClientPool(1 * time.Second)
	remoteDrv := deployer.NewRemoteSSHDriver(srvRepo, vault, sshMgr, store, pool, router)

	factory := deployer.NewDriverFactory(localDrv, remoteDrv, store)
	srv.SetDeployerDriver(factory)

	// 1. Standard GET /api/deployments/{id}/logs
	req := withBearer(httptest.NewRequest("GET", "/api/deployments/"+depID+"/logs", nil), token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var jsonResp struct {
		Logs  []deployer.LogEntry `json:"logs"`
		Count int                 `json:"count"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&jsonResp); err != nil {
		t.Fatalf("decode logs json: %v", err)
	}

	if jsonResp.Count < 2 || len(jsonResp.Logs) < 2 {
		t.Fatalf("expected at least 2 logs returned, got %d", jsonResp.Count)
	}
	if !strings.Contains(jsonResp.Logs[0].Message, "remote log line 1") {
		t.Errorf("unexpected log message: %s", jsonResp.Logs[0].Message)
	}

	// 2. SSE streaming GET /api/deployments/{id}/logs?stream=true
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	reqSSE := withBearer(httptest.NewRequest("GET", "/api/deployments/"+depID+"/logs?stream=true", nil).WithContext(ctx), token)
	reqSSE.Header.Set("Accept", "text/event-stream")
	recSSE := httptest.NewRecorder()

	srv.Router().ServeHTTP(recSSE, reqSSE)

	sseBody := recSSE.Body.String()
	if !strings.Contains(sseBody, "data: ") {
		t.Errorf("expected SSE data prefix in response body, got: %s", sseBody)
	}
	if !strings.Contains(sseBody, "remote log line 1") {
		t.Errorf("expected remote log content in SSE stream, got: %s", sseBody)
	}
}

func TestDeployerHandlers_AuthAndRBACRequired(t *testing.T) {
	srv, driver, tempDir, ownerToken, memberToken := setupTestServerWithDeployerTokens(t)
	defer os.RemoveAll(tempDir)

	protectedEndpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/deployments"},
		{http.MethodPost, "/api/deployments"},
		{http.MethodPost, "/api/deployments/upload"},
		{http.MethodPost, "/api/deployments/git"},
		{http.MethodPost, "/api/deployments/dep_test/start"},
		{http.MethodGet, "/api/v1/deployments"},
		{http.MethodPost, "/api/v1/deployments"},
		{http.MethodPost, "/api/v1/deployments/upload"},
		{http.MethodPost, "/api/v1/deployments/dep_test/start"},
		{http.MethodGet, "/api/v1/servers"},
		{http.MethodGet, "/api/v1/domains"},
		{http.MethodPost, "/api/v1/projects/proj_test/script-deploy"},
		{http.MethodGet, "/api/v1/projects/proj_test/env"},
		{http.MethodPost, "/api/v1/projects/proj_test/deployment-webhook-secret/reveal"},
	}

	for _, ep := range protectedEndpoints {
		// 1. Unauthenticated -> 401
		reqUnauth := httptest.NewRequest(ep.method, ep.path, nil)
		recUnauth := httptest.NewRecorder()
		srv.Router().ServeHTTP(recUnauth, reqUnauth)
		if recUnauth.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without auth: expected 401, got %d (%s)", ep.method, ep.path, recUnauth.Code, recUnauth.Body.String())
		}

		// 2. Non-owner member -> 403
		reqMember := withBearer(httptest.NewRequest(ep.method, ep.path, nil), memberToken)
		recMember := httptest.NewRecorder()
		srv.Router().ServeHTTP(recMember, reqMember)
		if recMember.Code != http.StatusForbidden {
			t.Errorf("%s %s as member: expected 403, got %d (%s)", ep.method, ep.path, recMember.Code, recMember.Body.String())
		}
	}

	// 3. Invalid deployment ID -> 400
	reqBadID := withBearer(httptest.NewRequest(http.MethodPost, "/api/deployments/dep;id/start", nil), ownerToken)
	recBadID := httptest.NewRecorder()
	srv.Router().ServeHTTP(recBadID, reqBadID)
	if recBadID.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid deployment id, got %d: %s", recBadID.Code, recBadID.Body.String())
	}

	// 4. RuntimeCustom start.sh via HTTP -> 403 fail-closed and never executes script
	markerPath := filepath.Join(tempDir, "http_pwned.txt")
	zipData, err := createZipArchive(map[string]string{
		"start.sh": "#!/bin/bash\necho pwned > " + markerPath + "\n",
	})
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	var multipartBuf bytes.Buffer
	mw := multipart.NewWriter(&multipartBuf)
	_ = mw.WriteField("project_name", "Untrusted Custom HTTP")
	part, _ := mw.CreateFormFile("file", "evil.zip")
	_, _ = part.Write(zipData)
	_ = mw.Close()

	reqUpload := withBearer(httptest.NewRequest(http.MethodPost, "/api/deployments/upload", &multipartBuf), ownerToken)
	reqUpload.Header.Set("Content-Type", mw.FormDataContentType())
	recUpload := httptest.NewRecorder()
	srv.Router().ServeHTTP(recUpload, reqUpload)
	if recUpload.Code != http.StatusCreated {
		t.Fatalf("upload custom zip failed: %d %s", recUpload.Code, recUpload.Body.String())
	}
	var uploadRes deployer.DeploymentResult
	if err := json.NewDecoder(recUpload.Body).Decode(&uploadRes); err != nil {
		t.Fatalf("decode upload res: %v", err)
	}
	reqStart := withBearer(httptest.NewRequest(http.MethodPost, "/api/deployments/"+uploadRes.Deployment.ID+"/start", nil), ownerToken)
	recStart := httptest.NewRecorder()
	srv.Router().ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden starting RuntimeCustom start.sh, got %d: %s", recStart.Code, recStart.Body.String())
	}
	if _, statErr := os.Stat(markerPath); statErr == nil {
		t.Fatalf("start.sh executed via HTTP endpoint! marker %s exists", markerPath)
	}
	_ = driver
}
