package inboxvisibility

import (
	"testing"

	"github.com/buchin/cuan/internal/db"
)

func TestSystemLifecycleAndPreview(t *testing.T) {
	sys := db.ProjectMessage{AuthorType: "system", AuthorID: "cuan_system_lifecycle", Content: "Sistem baru saja diperbarui."}
	user := db.ProjectMessage{AuthorType: "user", Content: "Halo"}
	link := db.ProjectMessage{AuthorType: "agent", Content: "[View work](/projects/p/tasks/t)"}

	if !IsSystemLifecycleNotice(sys) || IsSystemLifecycleNotice(user) {
		t.Fatal("unexpected system lifecycle classification")
	}
	if !HasOnlySystemLifecycleNotices([]db.ProjectMessage{sys}) || HasOnlySystemLifecycleNotices([]db.ProjectMessage{sys, user}) {
		t.Fatal("unexpected HasOnlySystemLifecycleNotices result")
	}
	preview := ClientPreviewMessage([]db.ProjectMessage{user, link, sys})
	if preview == nil || preview.Content != "Halo" {
		t.Fatalf("expected user message preview, got %+v", preview)
	}
}
