package task

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// AcceptInboxResolution accepts a server-executed archive operation. The
// caller must bind the receipt to an Owner-approved task and verify every room.
// Historical worker attempts stay intact.
func (s *Service) AcceptInboxResolution(ctx context.Context, item *Task, receiptID, detail string) (*Task, error) {
	if item == nil || item.ExecutionCategory != ExecutionCategoryOps ||
		(item.Status != TaskStatusBlocked && item.Status != TaskStatusReview) || receiptID == "" || detail == "" {
		return nil, fmt.Errorf("%w: expected a blocked or reviewable Inbox operation", ErrInvalidTaskInput)
	}
	for _, criterion := range item.DoDChecklist {
		if !criterion.Completed && !criterion.NotApplicable {
			return nil, fmt.Errorf("%w: Inbox operation still has unchecked criteria", ErrInvalidTaskInput)
		}
	}
	launch, err := s.LatestLaunch(ctx, item.ID)
	if err != nil && !errors.Is(err, ErrTaskNotFound) {
		return nil, err
	}
	if launch != nil && launch.State != "stopped" {
		return nil, ErrTaskActive
	}
	if err := s.store.CreateActivity(ctx, &TaskActivity{
		ID: receiptID, TaskID: item.ID, Author: "coordinator", ActivityType: "inbox_resolution_verified",
		Message: detail, CreatedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}
	status := TaskStatusDone
	summary := "Pengarsipan Inbox terverifikasi."
	return s.updateTask(ctx, item.ID, "coordinator", UpdateTaskRequest{
		Status: &status, Summary: &summary, CompleteNote: &detail,
		DoDChecklist: &item.DoDChecklist, ExpectedUpdatedAt: &item.UpdatedAt,
	}, true)
}
