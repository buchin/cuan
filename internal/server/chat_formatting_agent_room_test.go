package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
)

func TestAgentRoomOwnerMessagesUseOperatorSenderType(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()
	roomID := cuanDB.GenerateUUID()
	now := time.Now().UTC()

	userMsgID := cuanDB.GenerateUUID()
	agentMsgID := cuanDB.GenerateUUID()
	for _, m := range []*cuanDB.ProjectMessage{
		{
			ID:         userMsgID,
			RoomID:     roomID,
			AuthorType: "user",
			AuthorID:   "operator_user",
			AuthorName: "Owner",
			Content:    "Tolong cek endpoint MCP dojo",
			CreatedAt:  now,
			UpdatedAt:  now,
		},
		{
			ID:         agentMsgID,
			RoomID:     roomID,
			AuthorType: "agent",
			AuthorID:   "agent_cuan",
			AuthorName: "@cuan",
			Content:    "Siap, ane cek sekarang.",
			CreatedAt:  now.Add(time.Second),
			UpdatedAt:  now.Add(time.Second),
		},
	} {
		if err := srv.projectStudioRepo.CreateMessage(ctx, m); err != nil {
			t.Fatalf("create message %s: %v", m.ID, err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/chat/conversations/"+roomID+"/messages", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Messages []ChatMessageDTO `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(resp.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(resp.Messages))
	}

	if resp.Messages[0].AuthorType != "user" || resp.Messages[0].SenderType != "operator" {
		t.Fatalf("expected owner message in agent room to have author_type=user sender_type=operator, got author_type=%q sender_type=%q", resp.Messages[0].AuthorType, resp.Messages[0].SenderType)
	}
	if resp.Messages[1].AuthorType != "agent" || resp.Messages[1].SenderType != "operator" {
		t.Fatalf("expected agent message in agent room to have author_type=agent sender_type=operator, got author_type=%q sender_type=%q", resp.Messages[1].AuthorType, resp.Messages[1].SenderType)
	}
}
