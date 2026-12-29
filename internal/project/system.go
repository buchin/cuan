package project

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Installation-level projects that exist for the application itself rather than
// for the owner's work. They are hidden from project selection and exempt from
// the archive gate: archived hides them from lists, it does not mean their work
// is disallowed.
const (
	// ProjectIDDefault is the home for the owner's general, unassigned work.
	ProjectIDDefault = "default"
	// ProjectIDOps holds host maintenance: disk reclamation, cache sweeps and
	// other installation-level operations. It is deliberately separate from
	// Default so host maintenance never shares a lane, checkout, progress or
	// history with the owner's general work.
	ProjectIDOps = "ops"
)

// ErrReservedProjectName is returned when a caller attempts to create a user
// workspace with a name reserved for installation-level system projects.
var ErrReservedProjectName = errors.New("project name is reserved for the system")

// IsSystemProjectID reports whether id names an installation-level project.
// Call sites that special-case project identity must use this instead of
// comparing against one literal, or a second system project silently loses the
// same exemptions.
func IsSystemProjectID(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case ProjectIDDefault, ProjectIDOps:
		return true
	}
	return false
}

// normalizeSystemProjectName collapses surrounding and internal whitespace and
// lowercases name so comparisons handle variations like "  Server   Ops ".
func normalizeSystemProjectName(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(name))), " ")
}

// IsOpsProjectName reports whether name refers to the installation-level
// Server Ops project.
func IsOpsProjectName(name string) bool {
	switch normalizeSystemProjectName(name) {
	case ProjectIDOps, "server ops":
		return true
	}
	return false
}

// IsReservedSystemProjectName reports whether name collides with any
// installation-level system project (ops, server ops, default).
func IsReservedSystemProjectName(name string) bool {
	if IsOpsProjectName(name) {
		return true
	}
	return normalizeSystemProjectName(name) == ProjectIDDefault
}

// EnsureOps makes installation-level operations usable without a repository.
// It is archived so it never appears in project selection, while remaining
// addressable by ID for host maintenance tasks.
func (s *Service) EnsureOps(ctx context.Context) (*ProjectResponse, error) {
	if p, err := s.Get(ctx, ProjectIDOps); err == nil {
		return p, nil
	} else if !errors.Is(err, ErrProjectNotFound) {
		return nil, err
	}
	now := time.Now().UTC()
	p := &Project{ID: ProjectIDOps, Name: "Server Ops", ProjectType: "custom", DefaultBranch: "", IsArchived: true, CreatedAt: now, UpdatedAt: now}
	if err := s.store.CreateProject(ctx, p); err != nil {
		return s.Get(ctx, ProjectIDOps)
	}
	return s.Get(ctx, ProjectIDOps)
}
