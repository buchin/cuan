package task

import "context"

// ListNotificationReferences reads the compact projection used by owner
// notification refreshes. Older stores keep working through the existing list
// path until they implement TaskNotificationReferenceReader.
func (s *Service) ListNotificationReferences(ctx context.Context) ([]TaskNotificationReference, error) {
	var refs []TaskNotificationReference
	if reader, ok := s.store.(TaskNotificationReferenceReader); ok {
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
		refs = make([]TaskNotificationReference, 0, len(items))
		for _, item := range items {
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
		return refs, nil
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
