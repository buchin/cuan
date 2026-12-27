package server

import (
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestIsNonRuntimeChangedFiles(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  bool
	}{
		{"empty fails closed", nil, false},
		{"go unit test only", []string{"internal/diagnostics/cli_chat_approval_test.go"}, true},
		{"js/mjs tests and docs", []string{"web/tests/item-actions-error.test.mjs", "docs/README.md"}, true},
		{"standalone cli and test", []string{"internal/diagnostics/cli_chat_approval_test.go", "internal/diagnostics/cli_chat.go"}, true},
		{"cmd cuan cli only", []string{"cmd/cuan/main.go"}, true},
		{"mcp server diagnostics still inspected", []string{"internal/diagnostics/mcp.go"}, false},
		{"mixed test and prod server file", []string{"internal/server/foo_test.go", "internal/server/foo.go"}, false},
		{"prod tsx file", []string{"web/src/features/tasks/TaskTerminal.tsx"}, false},
		{"deploy script", []string{"scripts/deploy.sh"}, false},
		{"spec file", []string{"web/src/foo.spec.ts"}, true},
		{"nested docs path", []string{"docs/design/guide.md"}, true},
		{"file in __tests__ dir", []string{"web/src/__tests__/widget.test.tsx"}, true},
		{"blank entry fails closed", []string{"internal/a_test.go", " "}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNonRuntimeChangedFiles(tc.files); got != tc.want {
				t.Fatalf("isNonRuntimeChangedFiles(%v) = %v, want %v", tc.files, got, tc.want)
			}
		})
	}
}

func TestRequiresPostDeployLiveInspectionFiles(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  bool
	}{
		{"empty fails closed", nil, true},
		{"blank entry fails closed", []string{"internal/server/inbox_cli.go", " "}, true},
		{"pure internal backend refactor", []string{"internal/server/inbox_cli.go", "internal/server/inbox_cli_budget.go", "internal/server/inbox_cli_budget_test.go"}, false},
		{"internal task package refactor", []string{"internal/task/infer.go", "internal/task/infer_test.go"}, false},
		{"web frontend test only", []string{"web/tests/item-actions-error.test.mjs"}, false},
		{"web frontend component", []string{"web/src/features/inbox/InboxView.tsx"}, true},
		{"stylesheet change", []string{"web/src/index.css"}, true},
		{"migration sql", []string{"migrations/0071_add_col.sql"}, true},
		{"deploy script", []string{"scripts/deploy.sh"}, true},
		{"release manifest", []string{".cuan/release.json"}, true},
		{"http routes file", []string{"internal/server/routes_runner.go"}, true},
		{"http handlers file", []string{"internal/server/project_deploy_handlers.go"}, true},
		{"api subpackage handler", []string{"internal/server/teamapi/team.go"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := requiresPostDeployLiveInspectionFiles(tc.files); got != tc.want {
				t.Fatalf("requiresPostDeployLiveInspectionFiles(%v) = %v, want %v", tc.files, got, tc.want)
			}
		})
	}
}

func TestAllIncompleteDoDArePublicationOrHealth(t *testing.T) {
	cases := []struct {
		name  string
		items []task.DoDItem
		want  bool
	}{
		{"empty", nil, false},
		{"all completed", []task.DoDItem{{Text: "Publish ke branch dev", Completed: true}}, false},
		{"heavy e2e 9 pub/health item", []task.DoDItem{
			{Text: "Diff hanya menyentuh tepat 3 file.", Completed: true},
			{Text: "Publish ke branch dev dan verifikasi kesehatan rilis live ditangani otomatis oleh pipeline rilis Cuan setelah verifikasi selesai.", Completed: false},
		}, true},
		{"word sesuai does not trigger ui guard", []task.DoDItem{
			{Text: "Publish ke dev sesuai rencana dan pastikan rilis sehat.", Completed: false},
		}, true},
		{"visual screenshot still requires inspection", []task.DoDItem{
			{Text: "Publish ke dev dan lampirkan screenshot mobile 390px.", Completed: false},
		}, false},
		{"migration criterion still requires inspection", []task.DoDItem{
			{Text: "Deploy dan pastikan migrasi database berhasil.", Completed: false},
		}, false},
		{"endpoint criterion still requires inspection", []task.DoDItem{
			{Text: "Publish dan cek endpoint mengembalikan status code 200.", Completed: false},
		}, false},
		{"unrelated unfinished work", []task.DoDItem{
			{Text: "Tambahkan unit test untuk fungsi baru.", Completed: false},
		}, false},
		{"blank incomplete item fails closed", []task.DoDItem{
			{Text: "  ", Completed: false},
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := allIncompleteDoDArePublicationOrHealth(tc.items); got != tc.want {
				t.Fatalf("allIncompleteDoDArePublicationOrHealth(%v) = %v, want %v", tc.items, got, tc.want)
			}
		})
	}
}
