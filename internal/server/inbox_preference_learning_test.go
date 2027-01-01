package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
)

func TestBackgroundTasteUsesPersistedMemberWithoutGrantingHTTPIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &Server{taste: newTasteStore()}
	for member, content := range map[string]string{"member-a": "Use ane and ente in conversation.", "member-b": "Use formal English in correspondence."} {
		if _, err := s.createTasteItem(member, "brand", "Personal voice", content); err != nil {
			t.Fatal(err)
		}
	}
	for _, member := range []string{"member-a", "member-b"} {
		ctx := context.WithValue(context.Background(), tasteMemberKey{}, member)
		if auth.GetOwnerFromContext(ctx) != nil {
			t.Fatal("preference selection granted an HTTP identity")
		}
		prompt := s.formatBrandTastePrompt(ctx)
		if member == "member-a" && (!strings.Contains(prompt, "ane and ente") || strings.Contains(prompt, "formal English")) {
			t.Fatal("member A preferences mixed")
		}
		if member == "member-b" && (!strings.Contains(prompt, "formal English") || strings.Contains(prompt, "ane and ente")) {
			t.Fatal("member B preferences mixed")
		}
	}
}

func TestInboxWorkerInjectsRequestingMemberTasteIntoProviderPrompt(t *testing.T) {
	s, token, call, home := inboxFixture(t)
	owner, err := s.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.createTasteItem(owner.ID, "brand", "Voice", "Use ane and ente; keep replies conversational and concise."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.createTasteItem("other-member", "brand", "Voice", "OTHER_MEMBER_PRIVATE_VOICE"); err != nil {
		t.Fatal(err)
	}
	w := call("POST", "/api/v1/chat/conversations/agent_lifecycle/messages", `{"request_id":"e5e82615-16ae-4acf-912e-d6f20effe19e","message":"Hello"}`)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct{ Request db.InboxRequest }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	waitInboxState(t, s, result.Request.RoomID, result.Request.RequestID, "completed")
	prompt, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(prompt), "Use ane and ente") || strings.Contains(string(prompt), "OTHER_MEMBER_PRIVATE_VOICE") {
		t.Fatal("background provider did not receive isolated personal taste")
	}
}
