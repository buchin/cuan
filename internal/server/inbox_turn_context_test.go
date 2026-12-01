package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	cuanPrompt "github.com/buchin/cuan/internal/prompt"
	"github.com/buchin/cuan/internal/task"
)

func TestReviewTurnUsesBoundSnapshotAndRepositoryWithoutConversationInspection(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "queued")
	ctx := context.Background()
	root := t.TempDir()
	guidance := "REQUIRED_BOUND_REPOSITORY_GUIDANCE"
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(guidance), 0600); err != nil {
		t.Fatal(err)
	}
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: d.ProjectID, Name: "Bound project", LocalPath: root}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	probe := filepath.Join(t.TempDir(), "git-calls")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nprintf call >> \"$CUAN_REVIEW_GIT_PROBE\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_REVIEW_GIT_PROBE", probe)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Unrelated history must not be read into an automatic result review.
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: q.RoomID, AuthorType: "agent", Content: "UNRELATED_CHAT_HISTORY"}); err != nil {
		t.Fatal(err)
	}
	turn, err := s.prepareInboxTurnContext(ctx, q)
	if err != nil || !turn.Review || turn.Workspace != root {
		t.Fatal("lost native snapshot or exact project root", turn, err)
	}
	if strings.Contains(turn.Prompt, "Conversation history") || strings.Contains(turn.Prompt, "UNRELATED_CHAT_HISTORY") || strings.Contains(turn.Prompt, "Git Working State") {
		t.Fatal("review replayed conversational project analysis")
	}
	if !strings.Contains(turn.Prompt, "original_request") || !strings.Contains(turn.Prompt, "acceptance_checklist") || !strings.Contains(cuanPrompt.GetReviewPromptAdditions(turn.Workspace), guidance) {
		t.Fatal("review lost original acceptance or repository constraints")
	}
	if _, err := os.Stat(probe); !os.IsNotExist(err) {
		t.Fatal("snapshot review ran disposable project Git inspection", err)
	}
	q.MessageID = db.GenerateUUID()
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", AuthorID: "cuan_work_review", Content: "Review /tasks/" + d.ID}); err != nil {
		t.Fatal(err)
	}
	turn, err = s.prepareInboxTurnContext(ctx, q)
	if err != nil || turn.Review || !strings.Contains(turn.Prompt, "Conversation history") {
		t.Fatal("user text spoofed snapshot review", err)
	}
}

func TestPrepareInboxTurnContextPreservesRunnerStateAndRecentCommitsOver24KB(t *testing.T) {
	ctx := context.Background()
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Protected Context Test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("-c", "user.name=test", "-c", "user.email=test@test.local", "commit", "-m", "feat: preserve critical sections")

	s, _ := setupTestChatServer(t)
	s.cfg.Environment = "staging"
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	meta, _ := json.Marshal(map[string]any{
		"cuan_settings": project.Settings{
			Goal:         "Protect runner state and commits",
			Instructions: strings.Repeat("Long project standing instruction line. ", 700), // >26KB before runner state
		},
	})
	if err := store.CreateProject(ctx, &project.Project{ID: "proj_24k", Name: "Proj24K", LocalPath: repo, Metadata: meta}); err != nil {
		t.Fatal(err)
	}
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                "doing-task-protected",
		ProjectID:         "proj_24k",
		Title:             "Doing Task Protected From Truncation",
		Instructions:      "Work",
		Status:            task.TaskStatusDoing,
		ExecutionCategory: task.ExecutionCategoryCode,
	}); err != nil {
		t.Fatal(err)
	}

	room := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "proj_24k", Title: "SM Room", Topic: "discussion"}); err != nil {
		t.Fatal(err)
	}
	msg := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "Cek runner dan commit terbaru"}
	if err := s.projectStudioRepo.CreateMessage(ctx, &msg); err != nil {
		t.Fatal(err)
	}

	turn, err := s.prepareInboxTurnContext(ctx, db.InboxRequest{RoomID: room, MessageID: msg.ID})
	if err != nil {
		t.Fatalf("prepareInboxTurnContext failed: %v", err)
	}
	if !strings.Contains(turn.Prompt, "Project Runner State & Concurrency Lock:") {
		t.Fatalf("expected Project Runner State & Concurrency Lock to survive 24KB truncation, prompt len=%d", len(turn.Prompt))
	}
	if !strings.Contains(turn.Prompt, "doing-task-protected") {
		t.Fatalf("expected active doing task to survive 24KB truncation")
	}
	if !strings.Contains(turn.Prompt, "Recent commits (local snapshot, not fetched from GitHub):") || !strings.Contains(turn.Prompt, "feat: preserve critical sections") {
		t.Fatalf("expected Recent commits to survive 24KB truncation")
	}
}
