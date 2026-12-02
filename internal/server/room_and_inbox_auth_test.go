package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func authenticateTestOwner(t *testing.T, s *Server) string {
	t.Helper()
	if s.authSvc == nil {
		t.Fatal("authSvc is nil")
	}
	ctx := context.Background()
	if err := s.authSvc.AutoSeedDefaultAdmin(ctx); err != nil {
		t.Fatalf("seed default admin: %v", err)
	}
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil {
		t.Fatalf("owner id: %v", err)
	}
	token, err := s.authSvc.IssueEphemeralSession(ctx, ownerID, time.Hour)
	if err != nil {
		t.Fatalf("issue ephemeral session: %v", err)
	}
	return token
}

func TestRoomAndInboxEndpointsRequireOwnerAuth(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()

	// Create a visitor chat session (which creates a ProjectRoom whose ID == session_uuid)
	initBody, _ := json.Marshal(map[string]string{
		"guest_uuid": "guest-sec-" + db.GenerateUUID()[:8],
		"product":    "SecurityCheck",
		"name":       "Visitor Sec",
	})
	initReq := httptest.NewRequest(http.MethodPost, "/api/chat/session", bytes.NewReader(initBody))
	initReq.Header.Set("Content-Type", "application/json")
	initRec := httptest.NewRecorder()
	srv.Router().ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for POST /api/chat/session, got %d: %s", initRec.Code, initRec.Body.String())
	}

	var initResp struct {
		SessionUUID string `json:"session_uuid"`
	}
	if err := json.Unmarshal(initRec.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal session response: %v", err)
	}
	roomID := initResp.SessionUUID
	if roomID == "" {
		t.Fatal("expected non-empty session_uuid")
	}

	// Seed a public visitor message and an internal @cuan note in the room.
	if err := srv.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "visitor",
		Content:    "Halo, butuh bantuan",
	}); err != nil {
		t.Fatal(err)
	}
	internalNote := "@cuan investigate and fix secret internal note"
	if err := srv.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		Content:    internalNote,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Public visitor endpoint MUST remain accessible and MUST filter out internal notes.
	visReq := httptest.NewRequest(http.MethodGet, "/api/chat/messages?session_uuid="+roomID, nil)
	visRec := httptest.NewRecorder()
	srv.Router().ServeHTTP(visRec, visReq)
	if visRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for GET /api/chat/messages, got %d: %s", visRec.Code, visRec.Body.String())
	}
	if strings.Contains(visRec.Body.String(), internalNote) {
		t.Fatalf("visitor /api/chat/messages leaked internal note")
	}
	if !strings.Contains(visRec.Body.String(), "Halo, butuh bantuan") {
		t.Fatalf("visitor /api/chat/messages missing public visitor message")
	}

	// 2. All internal room, SSE event, contact, and conversation endpoints MUST reject unauthenticated requests with 401.
	protectedPaths := []string{
		fmt.Sprintf("/api/rooms/%s/events", roomID),
		fmt.Sprintf("/api/projects/rooms/%s/events", roomID),
		fmt.Sprintf("/api/v1/rooms/%s/events", roomID),
		fmt.Sprintf("/api/v1/projects/rooms/%s/events", roomID),
		fmt.Sprintf("/api/rooms/%s/messages", roomID),
		fmt.Sprintf("/api/projects/rooms/%s/messages", roomID),
		fmt.Sprintf("/api/v1/rooms/%s/messages", roomID),
		fmt.Sprintf("/api/v1/projects/rooms/%s/messages", roomID),
		"/api/chat/contacts",
		"/api/chat/conversations",
		fmt.Sprintf("/api/chat/conversations/%s/messages", roomID),
		fmt.Sprintf("/api/chat/conversations/%s/events", roomID),
		"/api/inbox/conversations",
		"/api/conversations",
		"/api/v1/chat/contacts",
		"/api/v1/chat/conversations",
		"/api/v1/inbox/conversations",
		fmt.Sprintf("/api/v1/chat/conversations/%s/messages", roomID),
		fmt.Sprintf("/api/v1/chat/conversations/%s/events", roomID),
	}

	for _, path := range protectedPaths {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("expected 401 Unauthorized for unauthenticated GET %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// 3. Authenticated owner requests to non-SSE endpoints MUST succeed (200 OK).
	authJSONPaths := []string{
		fmt.Sprintf("/api/rooms/%s/messages", roomID),
		fmt.Sprintf("/api/projects/rooms/%s/messages", roomID),
		fmt.Sprintf("/api/v1/rooms/%s/messages", roomID),
		fmt.Sprintf("/api/v1/projects/rooms/%s/messages", roomID),
		"/api/chat/contacts",
		"/api/chat/conversations",
		fmt.Sprintf("/api/chat/conversations/%s/messages", roomID),
		"/api/inbox/conversations",
		"/api/conversations",
		"/api/v1/chat/contacts",
		"/api/v1/chat/conversations",
		"/api/v1/inbox/conversations",
		fmt.Sprintf("/api/v1/chat/conversations/%s/messages", roomID),
	}

	for _, path := range authJSONPaths {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 OK for authenticated GET %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// 4. Authenticated owner SSE stream MUST succeed (200 OK) and deliver events.
	ctxSSE, cancelSSE := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelSSE()
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	sseReq, err := http.NewRequestWithContext(ctxSSE, http.MethodGet, fmt.Sprintf("%s/api/rooms/%s/events", ts.URL, roomID), nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseResp, err := ts.Client().Do(sseReq)
	if err != nil {
		t.Fatalf("authenticated SSE connect failed: %v", err)
	}
	sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for authenticated SSE /api/rooms/{id}/events, got %d", sseResp.StatusCode)
	}
}
