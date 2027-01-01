package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
)

// Choosing a specific brain for a new conversation must actually bind that
// brain. Rewriting every new recipient to the public identity meant an OpenCode
// agent could never receive a chat turn: every message routed to agy instead.
func TestCreateConversationKeepsExplicitBrain(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	if err := s.agentRepo.CreateAgent(context.Background(), &db.Agent{
		ID: "agent_dedicated", Name: "Dedicated (@dedicated)", Harness: "opencode", Provider: "opencode",
		ModelID: "deepseek-flash", Enabled: true, Status: db.AgentStatusActive,
	}); err != nil {
		t.Fatal(err)
	}

	roomID := db.GenerateUUID()
	response := call("POST", "/api/v1/chat/conversations", `{"agent_id":"agent_dedicated","request_id":"`+roomID+`"}`)
	if response.Code != 200 {
		t.Fatalf("create conversation: %d %s", response.Code, response.Body.String())
	}
	room, err := s.projectStudioRepo.GetRoomByID(context.Background(), roomID)
	if err != nil || room == nil {
		t.Fatalf("room missing: %v", err)
	}
	if room.Topic != "agent-topic:agent_dedicated" {
		t.Fatalf("explicit brain was replaced: %s", room.Topic)
	}

	// A message to that room must still resolve to the same brain on every turn.
	resolved := s.resolveConversationContext(context.Background(), roomID, "hello")
	if resolved.TargetAgentID != "agent_dedicated" || resolved.TargetHarness != "opencode" {
		t.Fatalf("turn bound to another brain: %+v", resolved)
	}
}

// A new conversation without an explicit agent still resolves to the public
// identity, which is what keeps a single assistant in the UI.
func TestCreateConversationDefaultUsesPublicIdentity(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	if err := s.agentRepo.CreateAgent(context.Background(), &db.Agent{
		ID: db.AgentIDCuan, Name: "@cuan", Harness: "agy", Provider: "agy", Enabled: true, Status: db.AgentStatusActive,
	}); err != nil {
		t.Fatal(err)
	}
	roomID := db.GenerateUUID()
	response := call("POST", "/api/v1/chat/conversations", `{"request_id":"`+roomID+`"}`)
	if response.Code != 200 {
		t.Fatalf("create conversation: %d %s", response.Code, response.Body.String())
	}
	room, _ := s.projectStudioRepo.GetRoomByID(context.Background(), roomID)
	if room == nil || room.Topic != "agent-topic:"+db.AgentIDCuan {
		t.Fatalf("default conversation did not resolve to the public identity: %+v", room)
	}
}

// The Inbox CLI path must honour each harness's argument contract. OpenCode
// rejects --model and --add-dir (verified on v1.19.6 and v2.4.3), so passing
// them made every OpenCode chat turn fail after the agent finally got a room.
// This pins the source-level contract until the argv builder is extracted.
func TestInboxOpenCodeArgsUseRunSubcommandOnly(t *testing.T) {
	raw, err := os.ReadFile("inbox_cli_args.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, `case "opencode":`)
	if start < 0 {
		t.Fatal("opencode argument branch is missing")
	}
	rest := src[start:]
	end := strings.Index(rest, "\n\tdefault:")
	if end < 0 {
		t.Fatal("unterminated opencode argument branch")
	}
	branch := rest[:end]
	if !strings.Contains(branch, `args = []string{"run", "--standalone", system}`) {
		t.Fatalf("opencode must run its message subcommand: %s", branch)
	}
	for _, line := range strings.Split(branch, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		if strings.Contains(line, "--model") || strings.Contains(line, "--add-dir") {
			t.Fatalf("opencode rejects these flags: %s", branch)
		}
	}
}
