package server

import (
	"context"
	"errors"
	"sort"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A normal conversational turn may delegate an exact saved proposal through the
// existing authenticated delegation path. Recover that proposal's native scope
// without rewriting the user's message or interpreting arbitrary text as consent.
// Any latest undecided proposal from this agent in the room remains eligible
// across ordinary clarifying Q&A turns until a decision, a launched task, or a
// newer proposal supersedes it.
func (s *Server) delegationPlan(ctx context.Context, authorization *db.ProjectMessage, owner, agent string) (*approvedInboxPlan, error) {
	if p := decodeInboxPlanDecision(authorization.Content); p != nil {
		return decodeApprovedInboxPlan(authorization.Content), nil
	}
	if agent == "" {
		store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
		if !ok {
			return nil, errors.New("approval storage unavailable")
		}
		requests, err := store.ListInboxRequests(ctx, authorization.RoomID)
		if err != nil {
			return nil, err
		}
		for _, q := range requests {
			if q.OwnerID == owner && q.MessageID == authorization.ID && q.State != "cancelled" && q.State != "canceled" && q.State != "cancelling" {
				agent = q.AgentID
			}
		}
		if agent == "" {
			return nil, errors.New("owner approval unavailable")
		}
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, authorization.RoomID)
	if err != nil {
		return nil, err
	}
	launchedAuthIDs := map[string]bool{}
	if s.taskSvc != nil {
		if existing, tErr := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: authorization.RoomID}); tErr == nil {
			for _, t := range existing {
				if t != nil && t.SourceMessageID != "" {
					launchedAuthIDs[t.SourceMessageID] = true
				}
			}
		}
	}
	var prior []db.ProjectMessage
	for _, m := range messages {
		if m.CreatedAt.Before(authorization.CreatedAt) {
			prior = append(prior, m)
		}
	}
	sort.SliceStable(prior, func(i, j int) bool {
		if !prior[i].CreatedAt.Equal(prior[j].CreatedAt) {
			return prior[i].CreatedAt.After(prior[j].CreatedAt)
		}
		return prior[i].ID > prior[j].ID
	})
	var candidate *db.ProjectMessage
	for i := range prior {
		m := &prior[i]
		if m.AuthorType == "user" && (decodeInboxPlanDecision(m.Content) != nil || launchedAuthIDs[m.ID]) {
			return nil, nil
		}
		if m.AuthorType == "agent" && m.AuthorID == agent && parseInboxApprovalPlan(m.Content) != nil {
			candidate = m
			break
		}
	}
	if candidate == nil {
		return nil, nil
	}
	p, err := s.persistedInboxPlan(ctx, authorization.RoomID, owner, agent, candidate.ID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("saved proposal unavailable")
	}
	return p, nil
}
