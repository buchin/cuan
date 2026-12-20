package diagnostics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadInboxAttachmentMatchesNumericMessageID(t *testing.T) {
	downloads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/chat/conversations/room/messages"):
			_, _ = w.Write([]byte(`{"messages":[{"id":205,"uuid":"message-uuid","attachments":[{"id":"attachment-uuid","name":"evidence.png","type":"image/png"}]}]}`))
		case r.URL.Path == "/api/v1/chat/attachments/attachment-uuid":
			downloads++
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("image-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := &CuanClient{BaseURL: server.URL, AuthToken: "fixture-token", HTTPClient: server.Client()}

	name, mimeType, data, err := c.ReadInboxAttachment(context.Background(), "room", "205", "attachment-uuid")
	if err != nil {
		t.Fatal(err)
	}
	if name != "evidence.png" || mimeType != "image/png" || string(data) != "image-bytes" {
		t.Fatalf("unexpected attachment: name=%q type=%q data=%q", name, mimeType, data)
	}
	if downloads != 1 {
		t.Fatalf("attachment downloads = %d, want 1", downloads)
	}
}

func TestReadInboxAttachmentStillRequiresExactMessageReference(t *testing.T) {
	downloads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/chat/conversations/room/messages") {
			_, _ = w.Write([]byte(`{"messages":[{"id":205,"attachments":[{"id":"attachment-uuid","name":"evidence.png","type":"image/png"}]}]}`))
			return
		}
		downloads++
	}))
	defer server.Close()
	c := &CuanClient{BaseURL: server.URL, AuthToken: "fixture-token", HTTPClient: server.Client()}

	if _, _, _, err := c.ReadInboxAttachment(context.Background(), "room", "206", "attachment-uuid"); err == nil {
		t.Fatal("attachment was accepted for a message that does not reference it")
	}
	if downloads != 0 {
		t.Fatalf("downloaded an unreferenced attachment %d times", downloads)
	}
}
