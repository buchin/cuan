package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

// A room bound to a real project must carry that project's name in both the
// Inbox list and the Chat Room detail payload, while an unbound room (or one on
// the catch-all "default" project) must carry no project identity at all.
func TestChatContactsCarryBoundProjectNameOnly(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	now := time.Now().UTC()

	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj-cuan", Name: "cuan"}); err != nil {
		t.Fatal(err)
	}
	if err := projects.CreateProject(ctx, &project.Project{ID: "default", Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())

	boundRoom := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: boundRoom, ProjectID: "proj-cuan", Title: "Bound room", Topic: "agent-topic:agent_lifecycle", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	unboundRoom := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: unboundRoom, ProjectID: "default", Title: "Unbound room", Topic: "agent-topic:agent_lifecycle", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	listByRoom := func() map[string]ChatContact {
		t.Helper()
		w := call("GET", "/api/v1/chat/contacts?view=list", "")
		if w.Code != 200 {
			t.Fatalf("list failed: %d %s", w.Code, w.Body.String())
		}
		var response struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		byRoom := map[string]ChatContact{}
		for _, c := range response.Contacts {
			byRoom[c.ConversationID] = c
		}
		return byRoom
	}

	byRoom := listByRoom()
	bound, ok := byRoom[boundRoom]
	if !ok {
		t.Fatal("bound room missing from Inbox list")
	}
	if bound.ProjectName != "cuan" {
		t.Fatalf("bound room must expose its project name, got %q", bound.ProjectName)
	}
	unbound, ok := byRoom[unboundRoom]
	if !ok {
		t.Fatal("unbound room missing from Inbox list")
	}
	if unbound.ProjectName != "" {
		t.Fatalf("default-project room must not expose a project name, got %q", unbound.ProjectName)
	}

	// Search by project name must find the bound room and never leak the default one.
	search := call("GET", "/api/v1/chat/contacts?view=list&q=cuan", "")
	if search.Code != 200 {
		t.Fatal(search.Code)
	}
	var results struct {
		Contacts []ChatContact `json:"contacts"`
	}
	if err := json.Unmarshal(search.Body.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range results.Contacts {
		if c.ConversationID == unboundRoom {
			t.Fatal("search by project name must not surface default-project rooms")
		}
		if c.ConversationID == boundRoom {
			found = true
		}
	}
	if !found {
		t.Fatal("search by project name did not surface the bound room")
	}

	// Chat Room detail payload must expose the same project name.
	detail := call("GET", "/api/v1/chat/conversations/"+boundRoom+"/messages", "")
	if detail.Code != 200 {
		t.Fatalf("detail failed: %d %s", detail.Code, detail.Body.String())
	}
	var detailBody struct {
		Contact ChatContact `json:"contact"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &detailBody); err != nil {
		t.Fatal(err)
	}
	if detailBody.Contact.ProjectName != "cuan" {
		t.Fatalf("Chat Room header payload must expose the bound project name, got %q", detailBody.Contact.ProjectName)
	}

	detailUnbound := call("GET", "/api/v1/chat/conversations/"+unboundRoom+"/messages", "")
	if detailUnbound.Code != 200 {
		t.Fatalf("detail failed: %d %s", detailUnbound.Code, detailUnbound.Body.String())
	}
	var unboundBody struct {
		Contact ChatContact `json:"contact"`
	}
	if err := json.Unmarshal(detailUnbound.Body.Bytes(), &unboundBody); err != nil {
		t.Fatal(err)
	}
	if unboundBody.Contact.ProjectName != "" {
		t.Fatalf("unbound Chat Room must not expose a project name, got %q", unboundBody.Contact.ProjectName)
	}
}
