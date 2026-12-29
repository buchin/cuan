package inboxproject

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

func TestParseAndApplyRejectReservedSystemNames(t *testing.T) {
	ctx := context.Background()
	store := project.NewMemoryStore()
	svc := project.NewService(store, nil, "", t.TempDir())

	reserved := []string{"ops", " OPS ", "server ops", "  Server   Ops  ", "default", " Default "}
	for _, name := range reserved {
		content := "Siap.\n\n```cuan-project\n{\"action\":\"create\",\"name\":\"" + name + "\"}\n```"
		_, _, err := Parse(content)
		if !errors.Is(err, project.ErrReservedProjectName) {
			t.Fatalf("Parse(%q) err = %v, want ErrReservedProjectName", name, err)
		}
		out := Apply(svc, ctx, db.InboxRequest{}, content)
		if !strings.Contains(out, project.ErrReservedProjectName.Error()) {
			t.Fatalf("Apply(%q) = %q, want reserved error message", name, out)
		}
	}

	projects, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 0 {
		t.Fatalf("expected no projects created, got %d", len(projects))
	}
}
