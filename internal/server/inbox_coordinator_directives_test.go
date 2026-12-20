package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

// TestInboxCoordinatorPromptForbidsOwnerInboxTaskDelegation closes the two real
// passivity loops observed in unresolved Owner rooms:
//
//  1. The Scrum Master delegated an Owner-inbox history read to a bound task
//     session. Bound task sessions are denied Owner rooms (HTTP 403), so the
//     delegation ended in a reported dead end instead of an answer.
//  2. After the task commit was merged and deployed, the last chat message still
//     said "belum rilis / belum aktif", which made the room look unfinished and
//     kept it unresolved. The PO's real test is whether their intent was met and
//     every task is done, not whether a commit merged.
//
// The coordinator prompt must therefore tell the SM to read Owner-inbox history
// itself, to verify completion against the PO's actual intent, and to close the
// room through a supported resolution action only once that intent is met.
func TestInboxCoordinatorPromptForbidsOwnerInboxTaskDelegation(t *testing.T) {
	_, _, call, home := inboxFixture(t)
	w := call("POST", "/api/v1/chat/conversations/agent_lifecycle/messages",
		`{"request_id":"`+db.GenerateUUID()+`","message":"Cari URL MCP Tebar di riwayat inbox"}`)
	if w.Code != 202 {
		t.Fatalf("post message: %d %s", w.Code, w.Body.String())
	}

	// The stub harness appends every system prompt it receives to $HOME/prompts.
	// Poll the file rather than the request state, which a background delivery
	// scan can transiently rewrite.
	promptsPath := filepath.Join(home, "prompts")
	var prompt string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if raw, err := os.ReadFile(promptsPath); err == nil &&
			strings.Contains(string(raw), "Cari URL MCP Tebar di riwayat inbox") {
			prompt = string(raw)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if prompt == "" {
		t.Fatal("captured coordinator prompt never included the target user message")
	}

	for _, want := range []string{
		"inspect the currently registered Apps and Skills before launching work",
		"preserve the existing task and approvals, stop repeating attempts",
		"NEVER delegate an Owner-inbox read to a task session",
		"Pass the message's uuid field to read_inbox_attachment.message_id",
		"inspect this room's linked tasks and search the project task list",
		"do not create a speculative duplicate",
		"do not retry until the missing access, evidence, or code condition has changed",
		"Close the loop against the PO's intent, not task status alone",
		"belum rilis / belum aktif",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("coordinator prompt missing required Scrum Master directive %q", want)
		}
	}
}
