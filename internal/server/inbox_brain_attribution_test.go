package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	cuanDB "github.com/buchin/cuan/internal/db"
)

// A reply must say which brain answered, and it must say it in the owner's
// language: a product name, not a routing id and not a harness. The platform
// records this from the route that actually returned output, so the answer cannot
// be a model's own guess about itself.
func TestInboxTurnReportsTheBrainThatAnswered(t *testing.T) {
	s, _, registered, primary, _, home, _ := setupFailoverFixture(t)
	owner := primary.OwnerID

	// The turn runs the model the owner selected, which the catalog labels with a
	// product name. @cuan resolves routes from these ids; owners must not see them.
	registered.ModelID = "gemini-3.8-flash-medium"
	agent.DefaultCatalogCache().Set("agy", []agent.ModelInfo{{
		ID:          "gemini-3.8-flash-medium",
		Name:        "gemini-3.8-flash-medium",
		DisplayName: "Gemini 3.8 Flash (Medium)",
	}})
	t.Cleanup(func() { agent.DefaultCatalogCache().Invalidate("agy") })

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 100}}}
	}

	var trace []string
	output, failure := s.executeInboxWithFailover(context.Background(), owner, registered, "Hello", home, t.TempDir(), false, func(kind, text string) {
		trace = append(trace, kind+":"+text)
	})
	if failure != "" {
		t.Fatalf("turn failed: %q trace=%v", failure, trace)
	}
	if output == "" {
		t.Fatal("turn produced no reply")
	}

	answered := ""
	for _, item := range trace {
		if strings.HasPrefix(item, "brain_answered:") {
			answered = strings.TrimPrefix(item, "brain_answered:")
		}
	}
	if answered != "Gemini 3.8 Flash (Medium)" {
		t.Fatalf("reply did not name the brain that answered: %q trace=%v", answered, trace)
	}
	for _, jargon := range []string{"agy", "harness", "acct_", "byok_", "gemini-3.8-flash-medium"} {
		if strings.Contains(strings.ToLower(answered), jargon) {
			t.Fatalf("attribution exposes routing internals %q: %q", jargon, answered)
		}
	}
}

// The conversation payload must carry the attribution for a reply the owner can
// still see. Pruning every completed request's steps made the honest record
// unreachable: the step was stored, then dropped before it reached the screen.
func TestConversationPayloadKeepsAttributionForVisibleReply(t *testing.T) {
	srv, token := setupTestChatServer(t)
	repo := cuanDB.NewMemoryProjectStudioRepository()
	srv.SetProjectStudioRepository(repo)

	roomID := "770e8400-e29b-41d4-a716-446655440000"
	visibleMessage := "88888888-8888-8888-8888-888888888888"
	if err := repo.CreateRoom(context.Background(), &cuanDB.ProjectRoom{
		ID: roomID, ProjectID: "default", Title: "Attribution", Topic: "agent-topic:general",
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateMessage(context.Background(), &cuanDB.ProjectMessage{
		ID: visibleMessage, RoomID: roomID, AuthorType: "user", AuthorName: "owner", Content: "Siapa yang menjawab?",
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	steps := []cuanDB.InboxStep{
		{Seq: 1, Kind: "accepted", Text: "Message received.", At: now},
		{Seq: 2, Kind: "brain_answered", Text: "Gemini 3.8 Flash (Medium)", At: now},
		{Seq: 3, Kind: "finished", Text: "Reply processing ended.", At: now},
	}
	for _, item := range []struct{ request, message string }{
		{"req-visible", visibleMessage},
		{"req-hidden", "99999999-9999-9999-9999-999999999999"},
	} {
		if _, _, err := repo.AcceptInboxRequest(context.Background(), cuanDB.InboxRequest{
			RoomID: roomID, RequestID: item.request, MessageID: item.message, State: "completed",
			Steps: steps, OwnerID: "admin", AgentID: "agent_cuan",
		}, &cuanDB.ProjectMessage{ID: "m-" + item.request, RoomID: roomID, AuthorType: "user", Content: "q"}); err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/chat/conversations/"+roomID+"/messages?limit=50", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Requests []inboxRecoveryDTO `json:"requests"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	answered := map[string]string{}
	for _, q := range payload.Requests {
		for _, s := range q.Steps {
			if s.Kind == "brain_answered" {
				answered[q.RequestID] = s.Text
			}
		}
	}
	if answered["req-visible"] != "Gemini 3.8 Flash (Medium)" {
		t.Fatalf("visible reply lost its attribution: %v", answered)
	}
	if _, ok := answered["req-hidden"]; ok {
		t.Fatalf("history outside the page kept heavy steps: %v", answered)
	}
}
