package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
}
