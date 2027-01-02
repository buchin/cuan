package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
