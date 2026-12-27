package runner

import (
	"testing"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func TestDeveloperFrontendPreparationOnlyOwnsVisualCodeWorkspace(t *testing.T) {
	for _, mode := range []string{"visual developer", "frontend scope developer without vision", "backend developer", "shared workspace", "readonly", "operations", "source verifier", "live inspector", "native release", "missing task", "missing claim"} {
		t.Run(mode, func(t *testing.T) {
			claim := &ClaimTaskResponse{RequiresVision: true, Task: &task.Task{ExecutionCategory: task.ExecutionCategoryCode}}
			isolated := true
			switch mode {
			case "frontend scope developer without vision":
				claim.RequiresVision = false
				claim.Task.Title = "Tambah tombol unduh CSV pada menu Kontak"
				claim.Task.DoDChecklist = []task.DoDItem{{Text: "Verifikasi build/typecheck frontend dan screenshot UI mobile (390px)."}}
			case "backend developer":
				claim.RequiresVision = false
				claim.Task.Title = "Ekstrak helper backend dan unit test"
			case "shared workspace":
				isolated = false
			case "readonly":
				claim.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
			case "operations":
				claim.Task.ExecutionCategory = task.ExecutionCategoryOps
			case "source verifier":
				claim.Verification = &task.VerificationIntent{}
			case "live inspector":
				claim.LiveInspection = &task.LiveInspectionIntent{}
			case "native release":
				claim.NativeRelease = &task.NativeReleaseIntent{}
			case "missing task":
				claim.Task = nil
			case "missing claim":
				claim = nil
			}
			want := mode == "visual developer" || mode == "frontend scope developer without vision"
			if got := developerFrontendDependenciesRequired(claim, isolated); got != want {
				t.Fatalf("preparation admitted=%t for %s, want %t", got, mode, want)
			}
		})
	}
}

func TestReadOnlyFrontendDependenciesRequired(t *testing.T) {
	tests := []struct {
		name string
		lane string
		mod  func(*ClaimTaskResponse)
		want bool
	}{
		{
			name: "readonly ops with vision",
			lane: task.ExecutionCategoryOps,
			mod: func(c *ClaimTaskResponse) {
				c.RequiresVision = true
				c.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
			},
			want: true,
		},
		{
			name: "readonly ops with frontend scope text",
			lane: task.ExecutionCategoryOps,
			mod: func(c *ClaimTaskResponse) {
				c.Task.Instructions = "Jalankan verifikasi UI read-only untuk fixture Inbox."
				c.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
			},
			want: true,
		},
		{
			name: "readonly backend ops skips frontend deps",
			lane: task.ExecutionCategoryOps,
			mod: func(c *ClaimTaskResponse) {
				c.Task.Title = "Audit skema database"
				c.Task.Instructions = "Periksa indeks PostgreSQL tanpa edit kode."
				c.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
			},
			want: false,
		},
		{
			name: "readonly instruction policy enables frontend deps",
			lane: task.ExecutionCategoryReadOnly,
			mod: func(c *ClaimTaskResponse) {
				c.Task.Title = "Check layout screenshot"
				c.Task.Instructions = "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true\nInspect layout."
			},
			want: true,
		},
		{
			name: "code lane handled elsewhere",
			lane: task.ExecutionCategoryCode,
			mod: func(c *ClaimTaskResponse) {
				c.RequiresVision = true
				c.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
			},
			want: false,
		},
		{
			name: "non-readonly ops skips snapshot prep",
			lane: task.ExecutionCategoryOps,
			mod: func(c *ClaimTaskResponse) {
				c.RequiresVision = true
			},
			want: false,
		},
		{
			name: "verification handled elsewhere",
			lane: task.ExecutionCategoryOps,
			mod: func(c *ClaimTaskResponse) {
				c.RequiresVision = true
				c.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
				c.Verification = &task.VerificationIntent{}
			},
			want: false,
		},
		{
			name: "live inspection handled elsewhere",
			lane: task.ExecutionCategoryOps,
			mod: func(c *ClaimTaskResponse) {
				c.RequiresVision = true
				c.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
				c.LiveInspection = &task.LiveInspectionIntent{}
			},
			want: false,
		},
		{
			name: "native release handled elsewhere",
			lane: task.ExecutionCategoryOps,
			mod: func(c *ClaimTaskResponse) {
				c.RequiresVision = true
				c.PublicationLimits = executionpolicy.PublicationPolicy{ReadOnlyRepository: true}
				c.NativeRelease = &task.NativeReleaseIntent{}
			},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claim := &ClaimTaskResponse{Task: &task.Task{ExecutionCategory: tc.lane}}
			tc.mod(claim)
			if got := readOnlyFrontendDependenciesRequired(claim, tc.lane); got != tc.want {
				t.Fatalf("readOnlyFrontendDependenciesRequired() = %t, want %t", got, tc.want)
			}
		})
	}
	if readOnlyFrontendDependenciesRequired(nil, task.ExecutionCategoryOps) {
		t.Fatal("nil claim must return false")
	}
	if readOnlyFrontendDependenciesRequired(&ClaimTaskResponse{}, task.ExecutionCategoryOps) {
		t.Fatal("nil task must return false")
	}
}
