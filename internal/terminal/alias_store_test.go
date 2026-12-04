package terminal

import (
	"os"
	"testing"
)

// A "Terminal ·" task's attachment lived only in memory. After a restart the
// zombie reaper could no longer prove attachment and retired an attempt that was
// still streaming: production task task_508f5175ea78 shows five attempts marked
// failed with no ended_at and no error, while its project terminal kept serving.
func TestTaskAliasSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)

	first := NewManager(ManagerConfig{})
	first.RegisterTaskAlias("task_abc", "project-term-proj_1")

	if _, err := os.Stat(first.aliasFilePath()); err != nil {
		t.Fatalf("registration must persist the alias: %v", err)
	}

	// A fresh manager stands for the next process after a restart.
	second := NewManager(ManagerConfig{})
	key, ok := second.TaskAlias("task_abc")
	if !ok || key != "project-term-proj_1" {
		t.Fatalf("alias lost across restart: key=%q ok=%v", key, ok)
	}
	if tasks := second.AliasedTasks("project-term-proj_1"); len(tasks) != 1 || tasks[0] != "task_abc" {
		t.Fatalf("reverse lookup lost across restart: %v", tasks)
	}
}

// A file that cannot be parsed must not break attach.
func TestTaskAliasRestoreIgnoresGarbage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	m := NewManager(ManagerConfig{})
	if err := os.WriteFile(m.aliasFilePath(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	next := NewManager(ManagerConfig{})
	if _, ok := next.TaskAlias("task_abc"); ok {
		t.Fatal("a corrupt spool must not invent an alias")
	}
	next.RegisterTaskAlias("task_ok", "project-term-proj_2")
	if key, ok := next.TaskAlias("task_ok"); !ok || key != "project-term-proj_2" {
		t.Fatal("a corrupt spool must not block later registrations")
	}
}
