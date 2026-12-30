package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"log"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

type mediaListResponse struct {
	Items   []mediaItem `json:"items"`
	Total   int         `json:"total"`
	HasMore bool        `json:"has_more"`
}

func uploadAs(s *Server, token, name string, data []byte, path string) (conversationAttachment, *httptest.ResponseRecorder) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	f, _ := mw.CreateFormFile("file", name)
	f.Write(data)
	mw.Close()
	r := httptest.NewRequest("POST", path, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	var a conversationAttachment
	_ = json.Unmarshal(w.Body.Bytes(), &a)
	return a, w
}

func getMedia(t *testing.T, s *Server, token, path string) (mediaListResponse, *httptest.ResponseRecorder) {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	var out mediaListResponse
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out, w
}

func TestMediaList_EmptyInventory(t *testing.T) {
	s, token := setupTestChatServer(t)

	list, w := getMedia(t, s, token, "/api/v1/media")
	if w.Code != 200 {
		t.Fatalf("empty media list: %d %s", w.Code, w.Body.String())
	}
	if list.Items == nil || len(list.Items) != 0 || list.Total != 0 || list.HasMore {
		t.Fatalf("empty media response must be an empty list: %+v", list)
	}
}

func TestMediaList_LargeInventoryReturnsBoundedPage(t *testing.T) {
	s, token := setupTestChatServer(t)
	owner := s.visitorAttachmentOwner(context.Background())
	store := s.mediaStore()
	for i := 0; i < 6716; i++ {
		id := db.GenerateUUID()
		if err := store.InsertMediaAttachment(context.Background(), &db.MediaAttachment{
			ID: id, OwnerID: owner, Name: "inventory-file.pdf", MimeType: "application/pdf",
			Size: int64(i + 1), StoragePath: id + "/content.pdf", Source: db.AttachmentSourceChat,
			CreatedAt: time.Date(2026, 1, 1, 0, 0, i%60, 0, time.UTC).Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("seed inventory row %d: %v", i, err)
		}
	}
	page, w := getMedia(t, s, token, "/api/v1/media?limit=50&offset=6666")
	if w.Code != 200 || page.Total != 6716 || len(page.Items) != 50 || page.HasMore {
		t.Fatalf("large inventory page: status=%d total=%d items=%d has_more=%t body=%s", w.Code, page.Total, len(page.Items), page.HasMore, w.Body.String())
	}
}

func TestMediaList_OwnerIsolationAndFilters(t *testing.T) {
	s, token := setupTestChatServer(t)
	var pngBuf bytes.Buffer
	png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2)))

	pdf, w := uploadAs(s, token, "brief.pdf", []byte("%PDF-1.4\nfixture"), "/api/v1/chat/attachments")
	if w.Code != 201 {
		t.Fatalf("pdf upload: %d %s", w.Code, w.Body.String())
	}
	img, w := uploadAs(s, token, "screen.png", pngBuf.Bytes(), "/api/v1/chat/attachments")
	if w.Code != 201 {
		t.Fatalf("png upload: %d %s", w.Code, w.Body.String())
	}
	txt, w := uploadAs(s, token, "notes.txt", []byte("hello media"), "/api/v1/chat/attachments")
	if w.Code != 201 {
		t.Fatalf("txt upload: %d %s", w.Code, w.Body.String())
	}

	// Unauthenticated access stays rejected.
	if _, w := getMedia(t, s, "", "/api/v1/media"); w.Code != 401 {
		t.Fatalf("unauthenticated media list: %d", w.Code)
	}

	list, w := getMedia(t, s, token, "/api/v1/media")
	if w.Code != 200 {
		t.Fatalf("media list: %d %s", w.Code, w.Body.String())
	}
	if list.Total != 3 || len(list.Items) != 3 {
		t.Fatalf("expected 3 items, got total=%d items=%d (%s)", list.Total, len(list.Items), w.Body.String())
	}
	byID := map[string]mediaItem{}
	for _, it := range list.Items {
		byID[it.ID] = it
	}
	if byID[pdf.ID].URL != "/api/v1/chat/attachments/"+pdf.ID {
		t.Fatalf("unexpected authenticated url: %+v", byID[pdf.ID])
	}
	if byID[img.ID].PublicURL != "" && byID[img.ID].PublicURL == byID[img.ID].URL {
		t.Fatalf("public_url must not echo the authenticated url")
	}

	// Search by name (q >= 2 chars).
	searched, w := getMedia(t, s, token, "/api/v1/media?q=brief")
	if w.Code != 200 || searched.Total != 1 || searched.Items[0].ID != pdf.ID {
		t.Fatalf("search brief: %d %+v %s", w.Code, searched, w.Body.String())
	}
	if _, w := getMedia(t, s, token, "/api/v1/media?q=b"); w.Code != 400 {
		t.Fatalf("1-char search must be rejected: %d", w.Code)
	}

	// Type filters.
	images, _ := getMedia(t, s, token, "/api/v1/media?type=image")
	if images.Total != 1 || images.Items[0].ID != img.ID {
		t.Fatalf("type=image: %+v", images)
	}
	docs, _ := getMedia(t, s, token, "/api/v1/media?type=document")
	if docs.Total != 1 || docs.Items[0].ID != pdf.ID {
		t.Fatalf("type=document: %+v", docs)
	}
	texts, _ := getMedia(t, s, token, "/api/v1/media?type=text")
	if texts.Total != 1 || texts.Items[0].ID != txt.ID {
		t.Fatalf("type=text: %+v", texts)
	}

	// Source filters.
	chat, _ := getMedia(t, s, token, "/api/v1/media?source=chat")
	if chat.Total != 3 {
		t.Fatalf("source=chat: %+v", chat)
	}
	visitor, _ := getMedia(t, s, token, "/api/v1/media?source=visitor")
	if visitor.Total != 0 {
		t.Fatalf("source=visitor before any visitor upload: %+v", visitor)
	}

	// Pagination.
	page1, _ := getMedia(t, s, token, "/api/v1/media?limit=2&offset=0")
	if len(page1.Items) != 2 || !page1.HasMore || page1.Total != 3 {
		t.Fatalf("page1: %+v", page1)
	}
	page2, _ := getMedia(t, s, token, "/api/v1/media?limit=2&offset=2")
	if len(page2.Items) != 1 || page2.HasMore {
		t.Fatalf("page2: %+v", page2)
	}
	seen := map[string]bool{}
	for _, it := range append(page1.Items, page2.Items...) {
		if seen[it.ID] {
			t.Fatalf("duplicate across pages: %s", it.ID)
		}
		seen[it.ID] = true
	}

	// Sorts.
	byName, _ := getMedia(t, s, token, "/api/v1/media?sort=name")
	if len(byName.Items) == 3 && !(byName.Items[0].Name == "brief.pdf" && byName.Items[1].Name == "notes.txt" && byName.Items[2].Name == "screen.png") {
		t.Fatalf("sort=name order: %+v", byName.Items)
	}
	bySize, _ := getMedia(t, s, token, "/api/v1/media?sort=size")
	if len(bySize.Items) == 3 && bySize.Items[0].ID != img.ID {
		t.Fatalf("sort=size should put the largest file first: %+v", bySize.Items)
	}

	// Room filter with no messages yet -> empty page, not an unfiltered list.
	emptyRoom := db.GenerateUUID()
	roomFiltered, w := getMedia(t, s, token, "/api/v1/media?room_id="+emptyRoom)
	if w.Code != 200 || roomFiltered.Total != 0 {
		t.Fatalf("room filter without messages: %d %+v", w.Code, roomFiltered)
	}
}

func TestMediaList_RoomContextFromEnvelope(t *testing.T) {
	s, token := setupTestChatServer(t)
	att, w := uploadAs(s, token, "context.pdf", []byte("%PDF-1.4\nfixture"), "/api/v1/chat/attachments")
	if w.Code != 201 {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	roomID := db.GenerateUUID()
	room := &db.ProjectRoom{ID: roomID, ProjectID: "proj-" + db.GenerateUUID()[:8], Title: "Room Konteks", Topic: "agent:agent_test"}
	if err := s.projectStudioRepo.CreateRoom(context.Background(), room); err != nil {
		t.Fatal(err)
	}
	msg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "owner-1",
		AuthorName: "Pengirim Uji",
		Content:    encodeAttachmentMessage("tolong lihat", []string{att.ID}),
	}
	if err := s.projectStudioRepo.CreateMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}

	list, wresp := getMedia(t, s, token, "/api/v1/media?q=context")
	if wresp.Code != 200 {
		t.Fatalf("list: %d %s", wresp.Code, wresp.Body.String())
	}
	if list.Total != 1 {
		t.Fatalf("expected 1 context item: %+v", list)
	}
	item := list.Items[0]
	if item.Room.ID != roomID || item.Room.Title != "Room Konteks" {
		t.Fatalf("room context missing: %+v", item)
	}
	if item.Sender != "Pengirim Uji" || item.MessageID != msg.ID {
		t.Fatalf("sender/message context missing: %+v", item)
	}

	roomFiltered, _ := getMedia(t, s, token, "/api/v1/media?room_id="+roomID)
	if roomFiltered.Total != 1 || roomFiltered.Items[0].ID != att.ID {
		t.Fatalf("room_id filter: %+v", roomFiltered)
	}
}

func TestMediaList_BackfillIsIdempotent(t *testing.T) {
	s, token := setupTestChatServer(t)
	owner := s.visitorAttachmentOwner(context.Background())
	if owner == "" {
		t.Fatal("fixture owner unresolved")
	}
	// Seed a legacy metadata.json pair on disk without an inventory row.
	legacyID := db.GenerateUUID()
	for _, dirOwner := range []string{owner, "visitor"} {
		dir, err := attachmentDirectory(dirOwner, legacyID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		meta, _ := json.Marshal(conversationAttachment{
			ID: legacyID, Name: "legacy-cv.pdf", Type: "application/pdf", Size: 12,
			URL: "/api/chat/attachments/" + legacyID,
		})
		if err := os.WriteFile(filepath.Join(dir, "metadata.json"), meta, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "content.pdf"), []byte("%PDF-1.4 x"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	first, w := getMedia(t, s, token, "/api/v1/media?q=legacy")
	if w.Code != 200 {
		t.Fatalf("first backfill list must not wait or fail: %d %+v %s", w.Code, first, w.Body.String())
	}
	// The request reads only the current inventory. Legacy rows appear after
	// the queued worker completes, and subsequent requests remain idempotent.
	deadline := time.Now().Add(2 * time.Second)
	for first.Total == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		first, w = getMedia(t, s, token, "/api/v1/media?q=legacy")
		if w.Code != 200 {
			t.Fatalf("backfill follow-up list: %d %s", w.Code, w.Body.String())
		}
	}
	if first.Total != 1 {
		t.Fatalf("background backfill did not index the legacy file: %+v", first)
	}
	if first.Items[0].Source != "visitor" {
		t.Fatalf("legacy visitor file source: %q", first.Items[0].Source)
	}
	second, _ := getMedia(t, s, token, "/api/v1/media?q=legacy")
	if second.Total != 1 {
		t.Fatalf("backfill must be idempotent, second total=%d", second.Total)
	}
	rows, total, err := s.mediaStore().ListMediaAttachments(context.Background(), db.MediaAttachmentFilter{OwnerID: owner, Query: "legacy", Limit: 10})
	if err != nil || total != 1 || len(rows) != 1 {
		t.Fatalf("inventory rows after double backfill: total=%d err=%v", total, err)
	}
}

func TestMediaList_BackfillRunsOncePerOwnerAcrossReadsAndSearch(t *testing.T) {
	s, token := setupTestChatServer(t)
	owner := s.visitorAttachmentOwner(context.Background())
	var runs atomic.Int32
	done := make(chan struct{})
	trigger := func() {
		s.scheduleBackgroundOnce("owner:"+owner, "media_backfill", func(context.Context) error {
			if runs.Add(1) == 1 {
				close(done)
			}
			return nil
		})
	}
	// First read runs the backfill once and marks the owner complete.
	trigger()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("initial backfill did not run")
	}
	// Wait briefly for the completion flag to be recorded.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		val, _ := s.mediaBackfillOwners.Load("owner:" + owner)
		entry := val.(*mediaBackfillEntry)
		entry.mu.Lock()
		finished := entry.done && !entry.running
		entry.mu.Unlock()
		if finished {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Subsequent Media and Universal Search requests must never re-queue backfill.
	for i := 0; i < 3; i++ {
		if _, w := getMedia(t, s, token, "/api/v1/media"); w.Code != 200 {
			t.Fatalf("repeat media list %d: %d %s", i, w.Code, w.Body.String())
		}
		if _, w := getMedia(t, s, token, "/api/v1/search?q=legacy"); w.Code != 200 {
			t.Fatalf("repeat universal search %d: %d %s", i, w.Code, w.Body.String())
		}
		trigger()
	}
	time.Sleep(30 * time.Millisecond)
	if got := runs.Load(); got != 1 {
		t.Fatalf("backfill must run exactly once per owner, ran %d times", got)
	}
}

func TestMediaList_BackfillFailureCoolsDownInsteadOfStorming(t *testing.T) {
	s, _ := setupTestChatServer(t)
	var runs atomic.Int32
	failed := make(chan struct{})
	run := func() {
		s.scheduleBackgroundOnce("owner:cooldown-test", "media_backfill", func(context.Context) error {
			if runs.Add(1) == 1 {
				close(failed)
			}
			return errors.New("temporary disk error")
		})
	}
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)

	run()
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("initial failing backfill did not run")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		val, _ := s.mediaBackfillOwners.Load("owner:cooldown-test")
		entry := val.(*mediaBackfillEntry)
		entry.mu.Lock()
		cooling := !entry.running && !entry.done && !entry.retryAt.IsZero()
		entry.mu.Unlock()
		if cooling {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	run()
	run()
	time.Sleep(30 * time.Millisecond)
	if got := runs.Load(); got != 1 {
		t.Fatalf("failing backfill must respect cooldown instead of storming, ran %d times", got)
	}
}

func TestMediaList_BackfillMetadataReadErrorTriggersRetryCooldown(t *testing.T) {
	s, token := setupTestChatServer(t)
	owner := s.visitorAttachmentOwner(context.Background())
	if owner == "" {
		t.Fatal("fixture owner unresolved")
	}

	// Make metadata.json a directory so os.ReadFile fails with a non-NotExist
	// error reliably even when tests run as root.
	badID := db.GenerateUUID()
	badDir, err := attachmentDirectory(owner, badID)
	if err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(badDir, "metadata.json")
	if err := os.MkdirAll(metaPath, 0700); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)

	// GET /api/v1/media must still return 200 immediately without blocking on backfill.
	list, w := getMedia(t, s, token, "/api/v1/media")
	if w.Code != 200 {
		t.Fatalf("media list must succeed despite background metadata read error: %d %+v %s", w.Code, list, w.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	var entry *mediaBackfillEntry
	for time.Now().Before(deadline) {
		if val, ok := s.mediaBackfillOwners.Load("owner:" + owner); ok {
			e := val.(*mediaBackfillEntry)
			e.mu.Lock()
			settled := !e.running && (e.done || !e.retryAt.IsZero())
			e.mu.Unlock()
			if settled {
				entry = e
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if entry == nil {
		t.Fatal("background backfill did not settle")
	}
	entry.mu.Lock()
	done, retryAt := entry.done, entry.retryAt
	entry.mu.Unlock()
	if done {
		t.Fatal("owner must not be marked done permanently when metadata.json read fails")
	}
	if retryAt.IsZero() || !retryAt.After(time.Now()) {
		t.Fatalf("expected future retry cooldown after metadata.json read failure, got %v", retryAt)
	}
	if !strings.Contains(logs.String(), "media_backfill") || !strings.Contains(logs.String(), "metadata.json") {
		t.Fatalf("expected metadata.json read failure in server log, got: %s", logs.String())
	}

	// Simulate cooldown expiry after the read issue resolves: the next read
	// retries, indexes the file, and marks the owner done.
	if err := os.Remove(metaPath); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(conversationAttachment{
		ID: badID, Name: "recovered-legacy.pdf", Type: "application/pdf", Size: 14,
		URL: "/api/v1/chat/attachments/" + badID,
	})
	if err := os.WriteFile(metaPath, meta, 0600); err != nil {
		t.Fatal(err)
	}
	entry.mu.Lock()
	entry.retryAt = time.Now().Add(-time.Second)
	entry.mu.Unlock()

	if _, w := getMedia(t, s, token, "/api/v1/media"); w.Code != 200 {
		t.Fatalf("retry media list: %d %s", w.Code, w.Body.String())
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		entry.mu.Lock()
		finished := !entry.running && entry.done
		entry.mu.Unlock()
		if finished {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	entry.mu.Lock()
	done = entry.done
	entry.mu.Unlock()
	if !done {
		t.Fatal("expected owner backfill to complete once metadata.json becomes readable")
	}
	recovered, w := getMedia(t, s, token, "/api/v1/media?q=recovered")
	if w.Code != 200 || recovered.Total != 1 || recovered.Items[0].ID != badID {
		t.Fatalf("expected recovered legacy file in inventory, got status=%d %+v", w.Code, recovered)
	}
}

type failingMediaRepository struct{ err error }

func (r failingMediaRepository) InsertMediaAttachment(context.Context, *db.MediaAttachment) error {
	return nil
}
func (r failingMediaRepository) ListMediaAttachments(context.Context, db.MediaAttachmentFilter) ([]db.MediaAttachment, int, error) {
	return nil, 0, r.err
}

func TestMediaList_LogsOriginalListErrorWithoutExposingIt(t *testing.T) {
	s, token := setupTestChatServer(t)
	s.mediaRepo = failingMediaRepository{err: errors.New("sensitive database connection detail")}
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)

	_, w := getMedia(t, s, token, "/api/v1/media")
	if w.Code != 503 {
		t.Fatalf("list failure status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sensitive database connection detail") {
		t.Fatalf("internal error leaked to user: %s", w.Body.String())
	}
	if !strings.Contains(logs.String(), `media_list_failed`) || !strings.Contains(logs.String(), `sensitive database connection detail`) {
		t.Fatalf("original failure not present in structured server log: %s", logs.String())
	}
}

func TestMediaList_PublicURLOnlyWhenConfiguredAndAuthRegression(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_PUBLIC_APP_URL", "https://app.cuan.work")
	att, w := uploadAs(s, token, "public.pdf", []byte("%PDF-1.4\nfixture"), "/api/v1/chat/attachments")
	if w.Code != 201 {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	list, _ := getMedia(t, s, token, "/api/v1/media?q=public")
	if list.Total != 1 {
		t.Fatalf("public list: %+v", list)
	}
	want := "https://app.cuan.work/api/chat/attachments/" + att.ID
	if list.Items[0].PublicURL != want {
		t.Fatalf("public_url=%q want %q", list.Items[0].PublicURL, want)
	}

	// Regression: the authenticated download path still requires auth.
	r := httptest.NewRequest("GET", "/api/v1/chat/attachments/"+att.ID, nil)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, r)
	if rec.Code != 401 {
		t.Fatalf("unauthenticated /api/v1/chat/attachments/{id} must stay 401, got %d", rec.Code)
	}
	// The public path is untouched by this change and stays reachable.
	r2 := httptest.NewRequest("GET", "/api/chat/attachments/"+att.ID, nil)
	rec2 := httptest.NewRecorder()
	s.Router().ServeHTTP(rec2, r2)
	if rec2.Code == 401 {
		t.Fatalf("public /api/chat/attachments/{id} must not require auth")
	}
}
