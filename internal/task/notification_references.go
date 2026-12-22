package task

import (
	"context"
	"sort"
	"strings"
)

const notificationTaskCandidateLimit = 100

// ListNotificationReferences reads the compact projection used by owner
// notification refreshes. Older stores keep working through the existing list
// path until they implement TaskNotificationReferenceReader.
func (s *Service) ListNotificationReferences(ctx context.Context) ([]TaskNotificationReference, error) {
	return s.listNotificationReferences(ctx, nil, false)
}

// ListNotificationCandidates keeps notification refresh proportional to tasks
// that can currently notify the owner plus tasks represented in retained items.
func (s *Service) ListNotificationCandidates(ctx context.Context, retainedTaskIDs []string) ([]TaskNotificationReference, error) {
	return s.listNotificationReferences(ctx, retainedTaskIDs, true)
}

func (s *Service) listNotificationReferences(ctx context.Context, retainedTaskIDs []string, candidatesOnly bool) ([]TaskNotificationReference, error) {
	var refs []TaskNotificationReference
	if candidatesOnly {
		if reader, ok := s.store.(TaskNotificationCandidateReader); ok {
			items, err := reader.TaskNotificationCandidates(ctx, retainedTaskIDs)
			if err != nil {
				return nil, err
			}
			refs = items
		} else if reader, ok := s.store.(TaskNotificationReferenceReader); ok {
			items, err := reader.TaskNotificationReferences(ctx)
			if err != nil {
				return nil, err
			}
			refs = items
		} else {
			items, err := s.ListTasks(ctx, TaskFilter{})
			if err != nil {
				return nil, err
			}
			refs = referencesFromTasks(items)
			refs = limitNotificationCandidates(refs, retainedTaskIDs)
			return refs, nil
		}
	} else if reader, ok := s.store.(TaskNotificationReferenceReader); ok {
		items, err := reader.TaskNotificationReferences(ctx)
		if err != nil {
			return nil, err
		}
		refs = items
	} else {
		items, err := s.ListTasks(ctx, TaskFilter{})
		if err != nil {
			return nil, err
		}
		refs = referencesFromTasks(items)
		return refs, nil
	}
	if candidatesOnly {
		refs = limitNotificationCandidates(refs, retainedTaskIDs)
	}

	if s.projectFinder == nil {
		return refs, nil
	}
	projectNames := make(map[string]string)
	for i := range refs {
		id := refs[i].ProjectID
		if id == "" {
			continue
		}
		name, ok := projectNames[id]
		if !ok {
			if project, err := s.projectFinder.Get(ctx, id); err == nil && project != nil {
				name = project.Name
			}
			projectNames[id] = name
		}
		refs[i].ProjectName = name
	}
	return refs, nil
}

// limitNotificationCandidates matches the notification snapshot's 100 item
// ceiling while preserving every task referenced by retained notifications.
// A task outside the newest 100 candidates cannot enter the final newest 100
// notifications because at least 100 newer task notifications precede it.
func limitNotificationCandidates(refs []TaskNotificationReference, retainedTaskIDs []string) []TaskNotificationReference {
	candidates := filterNotificationCandidates(refs, retainedTaskIDs)
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].UpdatedAt.Equal(candidates[j].UpdatedAt) {
			return candidates[i].ID > candidates[j].ID
		}
		return candidates[i].UpdatedAt.After(candidates[j].UpdatedAt)
	})

	retained := make(map[string]bool, len(retainedTaskIDs))
	for _, id := range retainedTaskIDs {
		retained[id] = true
	}
	result := make([]TaskNotificationReference, 0, notificationTaskCandidateLimit+len(retained))
	seen := make(map[string]bool, cap(result))
	newCandidates := 0
	for _, ref := range candidates {
		if strings.HasPrefix(ref.Title, "Terminal ·") || seen[ref.ID] {
			continue
		}
		if retained[ref.ID] {
			result = append(result, ref)
			seen[ref.ID] = true
			continue
		}
		if newCandidates >= notificationTaskCandidateLimit {
			continue
		}
		result = append(result, ref)
		seen[ref.ID] = true
		newCandidates++
	}
	return result
}

func referencesFromTasks(items []*TaskItemResponse) []TaskNotificationReference {
	refs := make([]TaskNotificationReference, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		attemptID := ""
		if item.LatestAttempt != nil {
			attemptID = item.LatestAttempt.ID
		}
		refs = append(refs, TaskNotificationReference{
			ID: item.ID, ProjectID: item.ProjectID, ProjectName: item.ProjectName,
			Title: item.Title, Summary: item.Summary, Status: item.Status,
			SourceRoomID: item.SourceRoomID, LatestAttemptID: attemptID, UpdatedAt: item.UpdatedAt,
		})
	}
	return refs
}

func filterNotificationCandidates(refs []TaskNotificationReference, retainedTaskIDs []string) []TaskNotificationReference {
	retained := make(map[string]bool, len(retainedTaskIDs))
	for _, id := range retainedTaskIDs {
		retained[id] = true
	}
	candidates := make([]TaskNotificationReference, 0, len(refs))
	for _, ref := range refs {
		if ref.Status == "done" || ref.Status == "review" || ref.Status == "blocked" || retained[ref.ID] {
			candidates = append(candidates, ref)
		}
	}
	return candidates
}
