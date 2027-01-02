package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestContactCredentialsCRUDAndEncryption(t *testing.T) {
	s, token := setupTestChatServer(t)
	ctx := context.Background()
	contact, err := s.crmUpsert(ctx, "owner-cred-test", "Manual", "Nopa", "nopa@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.crmUpsert(ctx, "owner-cred-other", "Manual", "Alice", "")
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}

	base := "/api/v1/contacts/" + contact.ID + "/credentials"
	// Unauthenticated rejected
	if w := call(http.MethodPost, base, `{"label":"VPS Dracin","secret":"SuperSecretPass123!"}`, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create expected 401, got %d", w.Code)
	}

	// Create
	w := call(http.MethodPost, base, `{"label":"VPS Dracin","host":"202.155.94.46","username":"root","secret":"SuperSecretPass123!","notes":"Read-only check"}`, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("create expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "SuperSecretPass123!") {
		t.Fatal("create response leaked plaintext secret")
	}
	var created ContactCredential
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.HasSecret || created.ID == "" {
		t.Fatalf("unexpected created credential: %+v", created)
	}

	// List must never leak plaintext secret
	w = call(http.MethodGet, base, "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("list expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "SuperSecretPass123!") {
		t.Fatal("list response leaked plaintext secret")
	}

	// Summary helper must never leak plaintext secret
	summary := s.formatContactCredentialSummary(ctx, contact.SessionUUID)
	if !strings.Contains(summary, "VPS Dracin") || !strings.Contains(summary, "202.155.94.46") {
		t.Fatalf("unexpected summary: %q", summary)
	}
	if strings.Contains(summary, "SuperSecretPass123!") {
		t.Fatal("summary leaked plaintext secret")
	}

	// Cross-contact reveal denied
	w = call(http.MethodPost, "/api/v1/contacts/"+other.ID+"/credentials/"+created.ID+"/reveal", "", true)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-contact reveal expected 404, got %d", w.Code)
	}

	// Reveal on owning contact decrypts properly
	w = call(http.MethodPost, base+"/"+created.ID+"/reveal", "", true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SuperSecretPass123!") {
		t.Fatalf("reveal failed: %d %s", w.Code, w.Body.String())
	}

	// Update label without overwriting secret
	w = call(http.MethodPatch, base+"/"+created.ID, `{"label":"VPS Dracin Prod"}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("update expected 200, got %d: %s", w.Code, w.Body.String())
	}
	w = call(http.MethodPost, base+"/"+created.ID+"/reveal", "", true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SuperSecretPass123!") {
		t.Fatalf("secret lost after metadata update: %d %s", w.Code, w.Body.String())
	}

	// Delete hides from list and reveal
	w = call(http.MethodDelete, base+"/"+created.ID, "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("delete expected 200, got %d", w.Code)
	}
	if s.formatContactCredentialSummary(ctx, contact.SessionUUID) != "" {
		t.Fatal("deleted credential still appeared in summary")
	}
}

func TestInboxContactCredentialChatAction(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	contact, err := s.crmUpsert(ctx, "owner-cred-chat", "Manual", "Nopa", "nopa@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	room := &db.ProjectRoom{ID: contact.SessionUUID, ProjectID: "default", Title: "Nopa Support", CreatedAt: now, UpdatedAt: now}
	if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	q := db.InboxRequest{
		RoomID:    room.ID,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		OwnerID:   "owner",
		AgentID:   "agent-cred",
		State:     "running",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	msg := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", AuthorID: "operator_user", Content: "@cuan simpan akses VPS customer ini", CreatedAt: now, UpdatedAt: now}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, msg); err != nil {
		t.Fatal(err)
	}
	fence := func(label, secret, authID string) string {
		return "Siap.\n```cuan-credential\n" + fmt.Sprintf(`{"label":%q,"host":"202.155.94.46","username":"root","secret":%q,"notes":"Support SSH","authorization_message_id":%q}`, label, secret, authID) + "\n```"
	}

	// Foreign authorization message rejected
	if out := s.applyInboxContactCredential(ctx, q, fence("VPS Dracin", "FirstSecret!1", db.GenerateUUID())); !strings.Contains(out, "not saved") {
		t.Fatalf("expected rejection for wrong auth message id, got: %s", out)
	}

	// Auto-resolves contact bound to customer room and never echoes secret
	out := s.applyInboxContactCredential(ctx, q, fence("VPS Dracin", "FirstSecret!1", q.MessageID))
	if !strings.HasPrefix(out, "Saved encrypted credential") {
		t.Fatalf("expected saved confirmation, got: %s", out)
	}
	if strings.Contains(out, "FirstSecret!1") {
		t.Fatal("chat confirmation leaked plaintext secret")
	}

	// Coordinator context & summary expose metadata and zero-plaintext SSH tool without secret
	ctxText := s.inboxContactCredentialContext(ctx, q)
	if !strings.Contains(ctxText, "VPS Dracin") || !strings.Contains(ctxText, "run_current_task_contact_ssh") || !strings.Contains(ctxText, "upload_current_task_contact_file") || strings.Contains(ctxText, "reveal_current_task_contact_credential") || strings.Contains(ctxText, "FirstSecret!1") {
		t.Fatalf("unexpected credential context: %q", ctxText)
	}

	// Saving again with same label updates in place
	out = s.applyInboxContactCredential(ctx, q, fence("VPS Dracin", "RotatedSecret!2", q.MessageID))
	if !strings.HasPrefix(out, "Updated encrypted credential") || strings.Contains(out, "RotatedSecret!2") {
		t.Fatalf("expected updated confirmation without secret, got: %s", out)
	}
	creds, err := s.credentialList(ctx, contact.ID)
	if err != nil || len(creds) != 1 {
		t.Fatalf("expected 1 credential after in-place update, got %d (%v)", len(creds), err)
	}

	// Ensure inboxCoordinatorResponse decodes contact_credential cleanly
	rawJSON := coordinatorJSON("Siap disimpan.", "contact_credential", map[string]any{
		"label":                    "VPS Dracin",
		"host":                     "202.155.94.46",
		"username":                 "root",
		"secret":                   "RotatedSecret!2",
		"authorization_message_id": q.MessageID,
	})
	if decoded, err := decodeInboxCoordinatorResponse(rawJSON); err != nil || !strings.Contains(decoded, "```cuan-credential\n") {
		t.Fatalf("decodeInboxCoordinatorResponse failed: %v %q", err, decoded)
	}
}

func TestTaskAgentContactCredentialsScopedAccess(t *testing.T) {
	s, token := setupTestChatServer(t)
	ctx := context.Background()
	contactA, err := s.crmUpsert(ctx, "task-cred-a", "Manual", "Nopa", "nopa@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	contactB, err := s.crmUpsert(ctx, "task-cred-b", "Manual", "Alice", "alice@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	createCred := func(contactID, label, secret string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/contacts/"+contactID+"/credentials", bytes.NewBufferString(fmt.Sprintf(`{"label":%q,"host":"10.0.0.1","username":"root","secret":%q}`, label, secret)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("seed credential failed: %d %s", w.Code, w.Body.String())
		}
		var saved ContactCredential
		if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		return saved.ID
	}
	credAID := createCred(contactA.ID, "Nopa VPS", "SecretNopa!123")
	credBID := createCred(contactB.ID, "Alice VPS", "SecretAlice!456")

	makeBoundTask := func(roomID, capToken string) string {
		tk, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
			ProjectID:    "default",
			Title:        "Support task",
			Instructions: "Check server",
			SourceRoomID: roomID,
		})
		if err != nil {
			t.Fatal(err)
		}
		att, err := s.taskSvc.CreateAttempt(ctx, tk.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
			t.Fatal(err)
		}
		s.taskAgentGrants.Store(sha256.Sum256([]byte(capToken)), taskAgentGrant{
			TaskID:    tk.ID,
			AttemptID: att.ID,
			AgentID:   "agent",
			Expires:   time.Now().Add(time.Hour),
		})
		return tk.ID
	}

	taskAID := makeBoundTask(contactA.SessionUUID, "cap-token-a")
	taskUnboundID := makeBoundTask(db.GenerateUUID(), "cap-token-unbound")

	callTask := func(method, path, capToken string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if capToken != "" {
			req.Header.Set("Authorization", "Bearer "+capToken)
		}
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}

	// Unauthenticated rejected
	if w := callTask(http.MethodGet, "/api/v1/task-agent/"+taskAID+"/contact-credentials", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", w.Code)
	}
	// Wrong task id rejected
	if w := callTask(http.MethodGet, "/api/v1/task-agent/"+taskUnboundID+"/contact-credentials", "cap-token-a"); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched task id, got %d", w.Code)
	}
	// Owning task lists metadata only with no-store
	w := callTask(http.MethodGet, "/api/v1/task-agent/"+taskAID+"/contact-credentials", "cap-token-a")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("list failed: %d cache=%q body=%s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Nopa VPS") || strings.Contains(w.Body.String(), "SecretNopa!123") || strings.Contains(w.Body.String(), "Alice VPS") {
		t.Fatalf("unexpected task list payload: %s", w.Body.String())
	}
	// Owning task reveals its own contact credential
	w = callTask(http.MethodPost, "/api/v1/task-agent/"+taskAID+"/contact-credentials/"+credAID+"/reveal", "cap-token-a")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "SecretNopa!123") {
		t.Fatalf("reveal own credential failed: %d %s", w.Code, w.Body.String())
	}
	// Cross-contact reveal denied
	w = callTask(http.MethodPost, "/api/v1/task-agent/"+taskAID+"/contact-credentials/"+credBID+"/reveal", "cap-token-a")
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-contact task reveal expected 404, got %d", w.Code)
	}
	// Unbound room task sees empty list and 404 on reveal
	w = callTask(http.MethodGet, "/api/v1/task-agent/"+taskUnboundID+"/contact-credentials", "cap-token-unbound")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Nopa VPS") {
		t.Fatalf("unbound task leaked credentials: %d %s", w.Code, w.Body.String())
	}
	w = callTask(http.MethodPost, "/api/v1/task-agent/"+taskUnboundID+"/contact-credentials/"+credAID+"/reveal", "cap-token-unbound")
	if w.Code != http.StatusNotFound {
		t.Fatalf("unbound task reveal expected 404, got %d", w.Code)
	}
}
