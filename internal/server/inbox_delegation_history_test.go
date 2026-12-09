package server

import (
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestFormatConversationHistoryContext_IncludesPrecedingTurns(t *testing.T) {
	now := time.Now()
	messages := []db.ProjectMessage{
		{
			ID:         "msg-1",
			AuthorType: "user",
			Content:    "Bg tab section yang unused kok opaque ya",
			CreatedAt:  now.Add(-2 * time.Minute),
		},
		{
			ID:         "msg-2",
			AuthorType: "agent",
			Content:    "Bisa kita ubah background tab section yang tidak aktif menjadi transparan.\n```cuan-delegate\n{\"title\":\"Fix tab\"}\n```",
			CreatedAt:  now.Add(-1 * time.Minute),
		},
		{
			ID:         "msg-3",
			AuthorType: "user",
			Content:    "Benahin",
			CreatedAt:  now,
		},
	}

	result := formatConversationHistoryContext(messages, "msg-3", 10)

	if !strings.Contains(result, "## Authoritative Conversation History") {
		t.Fatalf("missing section header: %s", result)
	}
	if !strings.Contains(result, "**User**: Bg tab section yang unused kok opaque ya") {
		t.Fatalf("missing user's original issue: %s", result)
	}
	if !strings.Contains(result, "**User**: Benahin") {
		t.Fatalf("missing authorization message: %s", result)
	}
	// cuan-delegate block should be stripped from coordinator turn
	if strings.Contains(result, "```cuan-delegate") {
		t.Fatalf("coordinator delegate block was not stripped: %s", result)
	}
}

func TestFormatConversationHistoryContext_LimitsMaxTurns(t *testing.T) {
	now := time.Now()
	messages := make([]db.ProjectMessage, 15)
	for i := 0; i < 15; i++ {
		messages[i] = db.ProjectMessage{
			ID:         db.GenerateUUID(),
			AuthorType: "user",
			Content:    "Message " + string(rune('A'+i)),
			CreatedAt:  now.Add(time.Duration(i) * time.Minute),
		}
	}

	authID := messages[14].ID
	result := formatConversationHistoryContext(messages, authID, 5)

	if strings.Contains(result, "Message A") {
		t.Fatalf("expected old messages beyond maxTurns to be excluded: %s", result)
	}
	if !strings.Contains(result, "Message O") {
		t.Fatalf("expected latest message to be included: %s", result)
	}
}

// Review-ladder system inputs embed the full approved scope, and several
// ladder steps for one attempt can land in the same room with identical text.
// Each copy burned 600 runes of the 6000-rune history budget in production,
// crowding out unique turns. Identical long system/coordinator lines carry no
// new information, so only the newest copy is kept; short conversational
// repeats ("Siap." twice) are real turns and must survive.
func TestFormatConversationHistoryContextDedupesIdenticalLongSystemTurns(t *testing.T) {
	now := time.Now()
	repeated := "Review the result for the previous task. " + strings.Repeat("approved scope detail ", 40)
	messages := []db.ProjectMessage{
		{ID: "msg-issue", AuthorType: "user", Content: "kenapa daftar logo malah ke bawah", CreatedAt: now.Add(-30 * time.Minute)},
		{ID: "msg-sys-1", AuthorType: "system", AuthorID: "cuan_work_review", Content: repeated, CreatedAt: now.Add(-20 * time.Minute)},
		{ID: "msg-sys-2", AuthorType: "system", AuthorID: "cuan_work_review", Content: repeated, CreatedAt: now.Add(-15 * time.Minute)},
		{ID: "msg-sys-3", AuthorType: "system", AuthorID: "cuan_work_review", Content: repeated, CreatedAt: now.Add(-10 * time.Minute)},
		{ID: "msg-short-1", AuthorType: "agent", Content: "Siap.", CreatedAt: now.Add(-5 * time.Minute)},
		{ID: "msg-short-2", AuthorType: "agent", Content: "Siap.", CreatedAt: now.Add(-4 * time.Minute)},
		{ID: "msg-auth", AuthorType: "user", Content: "Approved: kembalikan logo ke hero", CreatedAt: now},
	}

	result := formatConversationHistoryContext(messages, "msg-auth", 10)

	if got := strings.Count(result, "Review the result for the previous task."); got != 1 {
		t.Fatalf("identical long system turn kept %d times, want 1:\n%s", got, result)
	}
	if got := strings.Count(result, "**Coordinator**: Siap."); got != 2 {
		t.Fatalf("short repeated coordinator turns kept %d times, want 2:\n%s", got, result)
	}
	if !strings.Contains(result, "**User**: kenapa daftar logo malah ke bawah") {
		t.Fatalf("unique user turn crowded out by deduped history: %s", result)
	}
}

func TestFormatConversationHistoryContext_CapsLargeMessagesAndTotalBudget(t *testing.T) {
	now := time.Now()
	hugeMessage := strings.Repeat("AveryLongReportDataParagraphHere ", 600) // ~20,000 chars
	messages := []db.ProjectMessage{
		{
			ID:         "msg-huge-1",
			AuthorType: "agent",
			Content:    hugeMessage,
			CreatedAt:  now.Add(-2 * time.Minute),
		},
		{
			ID:         "msg-auth",
			AuthorType: "user",
			Content:    "coba cek cloudflare apakah ada akses dns dojo. Creds di env",
			CreatedAt:  now,
		},
	}

	result := formatConversationHistoryContext(messages, "msg-auth", 10)

	if !strings.Contains(result, "## Authoritative Conversation History") {
		t.Fatalf("missing section header: %s", result)
	}
	if !strings.Contains(result, "**User**: coba cek cloudflare apakah ada akses dns dojo. Creds di env") {
		t.Fatalf("missing user auth turn: %s", result)
	}
	// The coordinator's 20,000 char message must be truncated with ellipsis
	if len(result) > 6500 {
		t.Fatalf("expected capped history context (<6500 chars), got %d chars", len(result))
	}
	if !strings.Contains(result, "...") {
		t.Fatalf("expected truncation ellipsis for huge message, got: %s", result)
	}
}
