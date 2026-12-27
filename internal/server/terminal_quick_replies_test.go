package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTerminalQuickReplies_CRUD_And_CrossDeviceFreshness(t *testing.T) {
	srv, token, _, _ := inboxFixture(t)
	router := srv.Router()

	authHeader := "Bearer " + token

	// 1. Unauthorized rejected
	reqNoAuth := httptest.NewRequest(http.MethodGet, "/api/v1/terminal/quick-replies", nil)
	recNoAuth := httptest.NewRecorder()
	router.ServeHTTP(recNoAuth, reqNoAuth)
	if recNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", recNoAuth.Code)
	}

	// 2. Initial list returns defaults with Cache-Control: no-store
	reqList := httptest.NewRequest(http.MethodGet, "/api/v1/terminal/quick-replies", nil)
	reqList.Header.Set("Authorization", authHeader)
	recList := httptest.NewRecorder()
	router.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("expected 200 listing quick replies, got %d: %s", recList.Code, recList.Body.String())
	}
	if cc := recList.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}
	var listResp struct {
		QuickReplies []TerminalQuickReply `json:"quick_replies"`
		Total        int                  `json:"total"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listResp.Total < 4 {
		t.Fatalf("expected at least 4 default quick replies, got %d", listResp.Total)
	}

	// 3. Invalid payload rejected
	badBody, _ := json.Marshal(map[string]string{"title": "", "content": "hi"})
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/terminal/quick-replies", bytes.NewReader(badBody))
	reqBad.Header.Set("Authorization", authHeader)
	recBad := httptest.NewRecorder()
	router.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty title, got %d", recBad.Code)
	}

	// 4. Create with optional blank shortcut and explicit client ID (idempotent migration)
	createBody, _ := json.Marshal(map[string]string{
		"id":      "term-qr-custom-1",
		"title":   "Review PR",
		"content": "Review diff dan pastikan tidak ada bug tersembunyi.",
	})
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/terminal/quick-replies", bytes.NewReader(createBody))
	reqCreate.Header.Set("Authorization", authHeader)
	recCreate := httptest.NewRecorder()
	router.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 on create, got %d: %s", recCreate.Code, recCreate.Body.String())
	}
	var created TerminalQuickReply
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.ID != "term-qr-custom-1" || created.Shortcut != "" {
		t.Fatalf("unexpected created quick reply: %+v", created)
	}

	// Replaying the exact same client ID returns 200 without duplicating
	reqReplay := httptest.NewRequest(http.MethodPost, "/api/v1/terminal/quick-replies", bytes.NewReader(createBody))
	reqReplay.Header.Set("Authorization", authHeader)
	recReplay := httptest.NewRecorder()
	router.ServeHTTP(recReplay, reqReplay)
	if recReplay.Code != http.StatusOK {
		t.Fatalf("expected 200 on idempotent create replay, got %d: %s", recReplay.Code, recReplay.Body.String())
	}

	// 5. Update quick reply
	updateBody, _ := json.Marshal(map[string]string{
		"title":    "Review PR cepat",
		"shortcut": "/rev",
		"content":  "Cek diff singkat dan laporkan temuan utama.",
	})
	reqUpdate := httptest.NewRequest(http.MethodPut, "/api/v1/terminal/quick-replies/"+created.ID, bytes.NewReader(updateBody))
	reqUpdate.Header.Set("Authorization", authHeader)
	recUpdate := httptest.NewRecorder()
	router.ServeHTTP(recUpdate, reqUpdate)
	if recUpdate.Code != http.StatusOK {
		t.Fatalf("expected 200 on update, got %d: %s", recUpdate.Code, recUpdate.Body.String())
	}
	var updated TerminalQuickReply
	if err := json.Unmarshal(recUpdate.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if updated.Shortcut != "rev" || updated.Title != "Review PR cepat" {
		t.Fatalf("unexpected updated quick reply: %+v", updated)
	}

	// 6. Second device listing sees the newly created & updated item
	reqList2 := httptest.NewRequest(http.MethodGet, "/api/v1/terminal/quick-replies", nil)
	reqList2.Header.Set("Authorization", authHeader)
	recList2 := httptest.NewRecorder()
	router.ServeHTTP(recList2, reqList2)
	if recList2.Code != http.StatusOK || !bytes.Contains(recList2.Body.Bytes(), []byte("Review PR cepat")) {
		t.Fatalf("expected second device list to include updated quick reply, got %d: %s", recList2.Code, recList2.Body.String())
	}

	// 7. Delete and verify 404 on repeat delete
	reqDel := httptest.NewRequest(http.MethodDelete, "/api/v1/terminal/quick-replies/"+created.ID, nil)
	reqDel.Header.Set("Authorization", authHeader)
	recDel := httptest.NewRecorder()
	router.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d: %s", recDel.Code, recDel.Body.String())
	}
	reqDelAgain := httptest.NewRequest(http.MethodDelete, "/api/v1/terminal/quick-replies/"+created.ID, nil)
	reqDelAgain.Header.Set("Authorization", authHeader)
	recDelAgain := httptest.NewRecorder()
	router.ServeHTTP(recDelAgain, reqDelAgain)
	if recDelAgain.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting already-deleted quick reply, got %d", recDelAgain.Code)
	}
}
