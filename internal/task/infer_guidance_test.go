package task

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/project"
)

func TestExecutionClassificationUsesApprovedScopeNotProjectDefaults(t *testing.T) {
	p := &project.ProjectResponse{ID: "classifier-project", Metadata: json.RawMessage(`{"cuan_settings":{"goal":"Implement features and deploy production","instructions":"Use backend migrations when necessary","auto_deploy":true,"environment":"DATABASE_MIGRATION_MODE=enabled"}}`)}
	for _, c := range []struct {
		title, scope, explicit, want string
	}{
		{"Audit logs", "Inspect the existing logs and report findings.", ExecutionCategoryReadOnly, ExecutionCategoryReadOnly},
		{"Audit logs with explicit code", "Inspect and fix the log parser.", ExecutionCategoryCode, ExecutionCategoryCode},
		{"Review status icon in Inbox", "Fix the status icon alignment and do not touch customer rooms.", ExecutionCategoryCode, ExecutionCategoryCode},
		{"Sync contacts", "Sync contacts from the existing provider.", ExecutionCategoryOps, ExecutionCategoryOps},
		{"No category defaults to code", "Any language prose: コードを修正する", "", ExecutionCategoryCode},
	} {
		t.Run(c.title, func(t *testing.T) {
			svc := NewService(NewMemoryStore(), &classificationProjectFinder{p: p})
			saved, err := svc.CreateTask(context.Background(), "owner", CreateTaskRequest{
				ProjectID:         p.ID,
				Title:             c.title,
				Instructions:      c.scope,
				ExecutionCategory: c.explicit,
			})
			if err != nil {
				t.Fatal(err)
			}
			if saved.ExecutionCategory != c.want {
				t.Fatalf("classification %s want %s", saved.ExecutionCategory, c.want)
			}
			if !strings.Contains(saved.Instructions, "Implement features and deploy production") || strings.Contains(saved.Instructions, "DATABASE_MIGRATION_MODE") {
				t.Fatal("classification lost approved guidance or exposed project environment")
			}
		})
	}
}

type classificationProjectFinder struct{ p *project.ProjectResponse }

func TestOperationalLoginOutcomePreservesHistoricalCodeAuthority(t *testing.T) {
	item := &Task{Title: "Investigasi dan perbaiki kendala login akun pelanggan", Instructions: "Periksa status akun dan riwayat autentikasi. Verifikasi hasil akun melalui layanan yang sudah ada.", ExecutionCategory: ExecutionCategoryOps}
	if !IsAccountOutcome(item) || !ScopePublicationPolicy(item).ReadOnlyRepository {
		t.Fatal("operational diagnosis entered source publication")
	}
	item.ExecutionCategory = ExecutionCategoryReadOnly
	if !IsAccountOutcome(item) {
		t.Fatal("read-only account diagnosis lost independent outcome workflow")
	}
	item.ExecutionCategory = ExecutionCategoryCode
	if IsAccountOutcome(item) || ScopePublicationPolicy(item).ReadOnlyRepository {
		t.Fatal("existing code task was retroactively restricted or exempted")
	}
	item.ExecutionCategory = ExecutionCategoryOps
	item.Instructions = "Fix the authentication controller for this customer account login."
	if IsAccountOutcome(item) {
		t.Fatal("explicit source repair was treated as account-only evidence")
	}
}

func (f *classificationProjectFinder) Get(context.Context, string) (*project.ProjectResponse, error) {
	return f.p, nil
}

func TestAccountOperationsDoNotGuessFromProseWordlists(t *testing.T) {
	// Without an explicit execution_category or structured contract, prose
	// keywords never downgrade work into ops or readonly.
	for _, c := range []struct{ title, scope, want string }{
		{"Aktivasi Akses Dracin 3", "Berikan hak akses produk Dracin 3.", ExecutionCategoryCode},
		{"Grant access", "Grant permission and deploy a new build.", ExecutionCategoryCode},
		{"Inspect access", "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true\nInspect entitlement.", ExecutionCategoryReadOnly},
	} {
		if got := InferExecutionCategory(c.title, c.scope); got != c.want {
			t.Fatalf("%s: got %s want %s", c.title, got, c.want)
		}
	}
}

func TestFrozenAccountOperationScopeDoesNotRequireSourcePublication(t *testing.T) {
	scope := "Cuan managed delegation v1.\nPublication policy contract: allow_push=false allow_deploy=false read_only_repository=true\n### Problem Statement & Outcome\nPengguna membutuhkan aktivasi hak akses produk."
	title := "Aktivasi Akses Dracin 3 untuk customer@example.invalid di Dojo"
	if got := InferExecutionCategory(title, scope); got != ExecutionCategoryReadOnly {
		t.Fatalf("explicit readonly policy header got %q, want readonly", got)
	}
	policy := ScopePublicationPolicy(&Task{Title: title, Instructions: scope, ExecutionCategory: ExecutionCategoryReadOnly})
	if !policy.ReadOnlyRepository || !policy.DenyPush || !policy.DenyDeploy {
		t.Fatal("explicit readonly contract granted source publication", policy)
	}
}

func TestExplicitPushContractRepositoryWorkIsNotHijackedByAccountOutcome(t *testing.T) {
	instructions := "Cuan managed delegation v1.\nApproved scope digest: 336afcee1880f415db92c0aa30b7f645c87c5510e5681d799881c1e5467125c0\nPublication policy contract: allow_push=true allow_deploy=false read_only_repository=false\n### Scope of Work\nCek dulu apakah buchin/hypeshift sudah ada. Gunakan gh ter-login atau kapabilitas GitHub di akun @buchin. Buat repo PRIVATE buchin/hypeshift lalu commit dan push branch main."
	item := &Task{
		Title:             "Buat repo GitHub buchin/hypeshift dan konekkan project hypeshift",
		Instructions:      instructions,
		ExecutionCategory: ExecutionCategoryOps,
	}
	if IsAccountOutcome(item) || SupportsAccountOutcomeInspection(item) {
		t.Fatal("repository creation/push task with allow_push=true was misclassified as account outcome")
	}
	policy := ScopePublicationPolicy(item)
	if policy.ReadOnlyRepository || policy.DenyPush || !policy.DenyDeploy {
		t.Fatalf("unexpected publication policy: %+v", policy)
	}

	// Even without the contract header, repo creation/push phrasing must not turn read-only.
	noHeader := &Task{
		Title:             "Buat repo GitHub buchin/hypeshift",
		Instructions:      "Cek gh ter-login di akun @buchin lalu buat repo baru dan push branch main.",
		ExecutionCategory: ExecutionCategoryOps,
	}
	if IsAccountOutcome(noHeader) || ScopePublicationPolicy(noHeader).ReadOnlyRepository {
		t.Fatal("repo creation task without contract header was forced read-only")
	}
}
