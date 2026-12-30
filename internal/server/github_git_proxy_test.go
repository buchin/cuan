package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskcli"
)

func TestTaskAgentGitHubGitProxy_ReadOnlyEnforcement(t *testing.T) {
	const ownerToken = "ghp_owner_secret_never_leaks_123"
	var gotAuth, gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mock-git-pack"))
	}))
	defer upstream.Close()

	prevBase := githubGitBaseURL
	githubGitBaseURL = upstream.URL
	defer func() { githubGitBaseURL = prevBase }()

	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	ownerID := "owner-proxy-test"
	path, err := githubConnectionPath(ownerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := git.SaveConnection(path, s.cfg.AuthSecret, ownerToken, git.Account{ID: 1, Login: "buchin"}); err != nil {
		t.Fatal(err)
	}

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Proxy", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	msgID := db.GenerateUUID()
	q := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_cuan", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: msgID, ReplyID: db.GenerateUUID(), State: "completed", CreatedAt: time.Now().UTC(), Deadline: time.Now().Add(time.Hour)}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: msgID, RoomID: roomID, AuthorType: "user", AuthorID: ownerID, Content: "Audit", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	tk, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID:         "default",
		Title:             "Read-only Git proxy test",
		Instructions:      "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true",
		ExecutionCategory: task.ExecutionCategoryReadOnly,
		SourceRoomID:      roomID,
		SourceMessageID:   msgID,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, tk.ID, ownerID, task.CreateAttemptRequest{AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	attempt.Status = task.AttemptStatusRunning
	if err := s.taskSvc.Store().UpdateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	env, _, _, cleanup, err := s.issueTaskAgent(ctx, tk.ID, attempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	rawCap, err := os.ReadFile(strings.TrimPrefix(env[0], "CUAN_TASK_CAPABILITY_FILE="))
	if err != nil {
		t.Fatal(err)
	}
	var capObj taskcli.Capability
	if err := json.Unmarshal(rawCap, &capObj); err != nil {
		t.Fatal(err)
	}

	// 1. GET info/refs?service=git-upload-pack succeeds with server-side Basic auth.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tk.ID+"/github-git/buchin/autopost.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", "Bearer "+capObj.Token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for git-upload-pack info/refs, got %d: %s", rec.Code, rec.Body.String())
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+ownerToken))
	if gotAuth != wantAuth {
		t.Fatalf("expected server-side Basic auth, got %q", gotAuth)
	}
	if strings.Contains(rec.Body.String(), ownerToken) {
		t.Fatalf("SECURITY VIOLATION: owner token leaked in response body")
	}
	if gotPath != "/buchin/autopost.git/info/refs" || gotQuery != "service=git-upload-pack" {
		t.Fatalf("unexpected upstream request: %s?%s", gotPath, gotQuery)
	}

	// 2. GET info/refs?service=git-receive-pack is strictly blocked (403).
	gotPath = ""
	pushRefs := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tk.ID+"/github-git/buchin/autopost.git/info/refs?service=git-receive-pack", nil)
	pushRefs.Header.Set("Authorization", "Bearer "+capObj.Token)
	recPush := httptest.NewRecorder()
	s.Router().ServeHTTP(recPush, pushRefs)
	if recPush.Code != http.StatusForbidden || gotPath != "" {
		t.Fatalf("expected 403 and zero upstream calls for git-receive-pack, got code=%d path=%q", recPush.Code, gotPath)
	}

	// 3. POST git-upload-pack succeeds.
	packReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+tk.ID+"/github-git/imdojo/termapi/git-upload-pack", strings.NewReader("want"))
	packReq.Header.Set("Authorization", "Bearer "+capObj.Token)
	recPack := httptest.NewRecorder()
	s.Router().ServeHTTP(recPack, packReq)
	if recPack.Code != http.StatusOK || gotPath != "/imdojo/termapi.git/git-upload-pack" {
		t.Fatalf("expected 200 for POST git-upload-pack, got code=%d path=%q body=%s", recPack.Code, gotPath, recPack.Body.String())
	}

	// 4. Invalid owner/repo rejected.
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tk.ID+"/github-git/bad..owner/repo/info/refs?service=git-upload-pack", nil)
	badReq.Header.Set("Authorization", "Bearer "+capObj.Token)
	recBad := httptest.NewRecorder()
	s.Router().ServeHTTP(recBad, badReq)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid owner, got %d: %s", recBad.Code, recBad.Body.String())
	}

	archiveAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+ownerToken {
			t.Errorf("unexpected archive upstream request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/repos/buchin/cuanaff/tarball/78c91cb":
			_, _ = w.Write([]byte("private archive payload"))
		case "/repos/buchin/cuanaff":
			_, _ = w.Write([]byte(`{"full_name":"buchin/cuanaff","html_url":"https://github.com/buchin/cuanaff","private":true,"visibility":"private","language":"Go","size":214,"created_at":"2018-03-04T05:06:07Z","default_branch":"main"}`))
		default:
			t.Errorf("unexpected GitHub API path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer archiveAPI.Close()
	prevAPI := githubAPIBase
	githubAPIBase = archiveAPI.URL
	defer func() { githubAPIBase = prevAPI }()
	archiveReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tk.ID+"/github/archive/buchin/cuanaff?format=tarball&ref=78c91cb", nil)
	archiveReq.Header.Set("Authorization", "Bearer "+capObj.Token)
	archiveRec := httptest.NewRecorder()
	s.Router().ServeHTTP(archiveRec, archiveReq)
	if archiveRec.Code != http.StatusOK || archiveRec.Body.String() != "private archive payload" || strings.Contains(archiveRec.Body.String(), ownerToken) {
		t.Fatalf("expected streamed archive response without credentials, got %d %q", archiveRec.Code, archiveRec.Body.String())
	}
	if strings.Contains(strings.Join(env, "\n"), ownerToken) {
		t.Fatal("GitHub Owner credential appeared in the worker environment")
	}
	metadataReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tk.ID+"/github/repository/buchin/cuanaff/metadata", nil)
	metadataReq.Header.Set("Authorization", "Bearer "+capObj.Token)
	metadataRec := httptest.NewRecorder()
	s.Router().ServeHTTP(metadataRec, metadataReq)
	if metadataRec.Code != http.StatusOK || !strings.Contains(metadataRec.Body.String(), `"created_at":"2018-03-04T05:06:07Z"`) || !strings.Contains(metadataRec.Body.String(), `"language":"Go"`) || strings.Contains(metadataRec.Body.String(), ownerToken) {
		t.Fatalf("expected private repository metadata without credentials, got %d %s", metadataRec.Code, metadataRec.Body.String())
	}
	noGrant := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tk.ID+"/github/archive/buchin/cuanaff", nil)
	noGrantRec := httptest.NewRecorder()
	s.Router().ServeHTTP(noGrantRec, noGrant)
	if noGrantRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected archive access without task grant to be denied, got %d", noGrantRec.Code)
	}
	rwTask, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID: "default", Title: "Writable task archive denial",
		Instructions:      "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false",
		ExecutionCategory: task.ExecutionCategoryCode, SourceRoomID: roomID, SourceMessageID: msgID,
	})
	if err != nil {
		t.Fatal(err)
	}
	rwAttempt, err := s.taskSvc.CreateAttempt(ctx, rwTask.ID, ownerID, task.CreateAttemptRequest{AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	rwAttempt.Status = task.AttemptStatusRunning
	if err := s.taskSvc.Store().UpdateAttempt(ctx, rwAttempt); err != nil {
		t.Fatal(err)
	}
	rwEnv, _, _, rwCleanup, err := s.issueTaskAgent(ctx, rwTask.ID, rwAttempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer rwCleanup()
	rwRawCap, err := os.ReadFile(strings.TrimPrefix(rwEnv[0], "CUAN_TASK_CAPABILITY_FILE="))
	if err != nil {
		t.Fatal(err)
	}
	var rwCap taskcli.Capability
	if err := json.Unmarshal(rwRawCap, &rwCap); err != nil {
		t.Fatal(err)
	}
	rwArchiveReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+rwTask.ID+"/github/archive/buchin/cuanaff?format=tarball&ref=78c91cb", nil)
	rwArchiveReq.Header.Set("Authorization", "Bearer "+rwCap.Token)
	rwArchiveRec := httptest.NewRecorder()
	s.Router().ServeHTTP(rwArchiveRec, rwArchiveReq)
	if rwArchiveRec.Code != http.StatusOK {
		t.Fatalf("expected authenticated task read-only archive access to succeed, got %d: %s", rwArchiveRec.Code, rwArchiveRec.Body.String())
	}
	rwMetadataReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+rwTask.ID+"/github/repository/buchin/cuanaff/metadata", nil)
	rwMetadataReq.Header.Set("Authorization", "Bearer "+rwCap.Token)
	rwMetadataRec := httptest.NewRecorder()
	s.Router().ServeHTTP(rwMetadataRec, rwMetadataReq)
	if rwMetadataRec.Code != http.StatusOK {
		t.Fatalf("expected authenticated task read-only metadata access to succeed, got %d", rwMetadataRec.Code)
	}
}

func TestTaskAgentGitHubArchiveTimeoutNotCappedByGlobalMiddleware(t *testing.T) {
	s, _ := setupTestChatServer(t)
	var archiveRemaining, otherRemaining time.Duration
	var archiveHasDeadline, otherHasDeadline bool
	s.router.Get("/api/v1/task-agent/{id}/github/archive/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
		if dl, ok := r.Context().Deadline(); ok {
			archiveHasDeadline = true
			archiveRemaining = time.Until(dl)
		}
		ctx, cancel := context.WithTimeout(r.Context(), taskAgentArchiveTimeout)
		defer cancel()
		dl, ok := ctx.Deadline()
		if !ok {
			t.Error("expected archive handler context deadline")
			return
		}
		archiveRemaining = time.Until(dl)
		w.WriteHeader(http.StatusOK)
	})
	s.router.Get("/api/v1/task-agent/{id}/github/repository/{owner}/{repo}/timeout-probe", func(w http.ResponseWriter, r *http.Request) {
		if dl, ok := r.Context().Deadline(); ok {
			otherHasDeadline = true
			otherRemaining = time.Until(dl)
		}
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/task-1/github/archive/buchin/cuanaff", nil)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || archiveHasDeadline || archiveRemaining < 9*time.Minute {
		t.Fatalf("expected archive route to bypass 60s middleware and achieve 10m deadline, got code=%d hasGlobalDL=%v remaining=%s", rec.Code, archiveHasDeadline, archiveRemaining)
	}

	otherReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/task-1/github/repository/buchin/cuanaff/timeout-probe", nil)
	otherRec := httptest.NewRecorder()
	s.Router().ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusOK || !otherHasDeadline || otherRemaining > 61*time.Second {
		t.Fatalf("expected non-archive route to keep 60s middleware timeout, got code=%d hasGlobalDL=%v remaining=%s", otherRec.Code, otherHasDeadline, otherRemaining)
	}
}

func TestTaskAgentGitHubGitProxy_SanitizesUpstreamErrorLog(t *testing.T) {
	if got := classifyGitProxyError(context.DeadlineExceeded); got != "deadline_exceeded" {
		t.Fatalf("deadline_exceeded mismatch: %s", got)
	}
	if got := classifyGitProxyError(syscall.ECONNREFUSED); got != "connection_refused" {
		t.Fatalf("connection_refused mismatch: %s", got)
	}
	if got := classifyGitProxyError(errors.New("secret ghp_never_log_this")); got != "upstream_error" {
		t.Fatalf("expected sanitized fallback category, got %s", got)
	}

	const ownerToken = "ghp_owner_secret_log_test"
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	prevBase := githubGitBaseURL
	githubGitBaseURL = deadURL
	defer func() { githubGitBaseURL = prevBase }()

	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	ownerID := "owner-proxy-err-log"
	path, err := githubConnectionPath(ownerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := git.SaveConnection(path, s.cfg.AuthSecret, ownerToken, git.Account{ID: 1, Login: "buchin"}); err != nil {
		t.Fatal(err)
	}
	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "ProxyErr", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	msgID := db.GenerateUUID()
	q := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_cuan", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: msgID, ReplyID: db.GenerateUUID(), State: "completed", CreatedAt: time.Now().UTC(), Deadline: time.Now().Add(time.Hour)}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: msgID, RoomID: roomID, AuthorType: "user", AuthorID: ownerID, Content: "Audit", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	tk, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID: "default", Title: "Proxy err log test",
		Instructions:      "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true",
		ExecutionCategory: task.ExecutionCategoryReadOnly, SourceRoomID: roomID, SourceMessageID: msgID,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, tk.ID, ownerID, task.CreateAttemptRequest{AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	attempt.Status = task.AttemptStatusRunning
	if err := s.taskSvc.Store().UpdateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	env, _, _, cleanup, err := s.issueTaskAgent(ctx, tk.ID, attempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	rawCap, err := os.ReadFile(strings.TrimPrefix(env[0], "CUAN_TASK_CAPABILITY_FILE="))
	if err != nil {
		t.Fatal(err)
	}
	var capObj taskcli.Capability
	if err := json.Unmarshal(rawCap, &capObj); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldWriter)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tk.ID+"/github-git/buchin/cuanaff.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", "Bearer "+capObj.Token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on dead upstream, got %d: %s", rec.Code, rec.Body.String())
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "category=connection_refused") {
		t.Fatalf("expected sanitized upstream error category in log, got %q", logged)
	}
	if strings.Contains(logged, ownerToken) || strings.Contains(rec.Body.String(), ownerToken) {
		t.Fatal("SECURITY VIOLATION: owner token leaked in proxy error log or response")
	}
}
