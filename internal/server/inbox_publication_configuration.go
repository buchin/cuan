package server

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/publication"
	"github.com/buchin/cuan/internal/task"
)

const publicationConfigurationActivity = "publication_config_observed"

type publicationConfigurationRecord struct {
	ProjectID string `json:"project_id"`
	State     string `json:"state"`
}

func (s *Server) publicationConnectionState(p *project.ProjectResponse) string {
	if p == nil {
		return "unavailable"
	}
	if s.cfg != nil && s.cfg.Environment == "production" && releaseObjectID.MatchString(s.cfg.CommitSHA) {
		owner, name, err := git.ParseGitHubURL(p.RepoURL)
		if err == nil && strings.ToLower(owner+"/"+name) == s.cfg.SourceRepository {
			return "current_process"
		}
	}
	settings := project.SettingsFromMetadata(p.Metadata)
	if project.EffectiveDeployScript(p.Metadata, p.LocalPath) != "" {
		return "configured"
	}
	return publication.ConfigurationState(project.ParseEnvironment(settings.Environment))
}

// projectRequiresLiveDeployment reports whether auto-deploy verification and
// auto-apply actually apply to this project. A project must both have
// auto_deploy enabled and have a live deployment channel (deploy script,
// managed release, configured verifier, or running as the current Cuan
// production process). A bare Git repository URL does not count as live deploy.
func (s *Server) projectRequiresLiveDeployment(p *project.ProjectResponse) bool {
	if p == nil || !project.SettingsFromMetadata(p.Metadata).IsAutoDeployEnabled() {
		return false
	}
	if s.publicationConnectionState(p) == "current_process" {
		return true
	}
	return project.HasLiveDeployChannel(p.Metadata, p.LocalPath)
}

func (s *Server) publicationConfigurationForTask(ctx context.Context, d *task.TaskDetailResponse) string {
	if d == nil || s.projectSvc == nil || d.ProjectID == "" {
		return "unavailable"
	}
	p, err := s.projectSvc.Get(ctx, d.ProjectID)
	if err != nil {
		return "unavailable"
	}
	return s.publicationConnectionState(p)
}

func publicationConfigurationObservation(d *task.TaskDetailResponse) *task.TaskActivity {
	if d == nil || d.LatestAttempt == nil {
		return nil
	}
	var latest *task.TaskActivity
	for _, e := range d.Activities {
		if e == nil || e.TaskID != d.ID || e.AttemptID == nil || *e.AttemptID != d.LatestAttempt.ID || e.ActivityType != publicationConfigurationActivity || e.Author != "coordinator" {
			continue
		}
		if latest == nil || e.CreatedAt.After(latest.CreatedAt) || (e.CreatedAt.Equal(latest.CreatedAt) && e.ID > latest.ID) {
			latest = e
		}
	}
	return latest
}

// A changed registered connection is new review evidence, not a new execution
// approval or deployment receipt. Wake the normal snapshot review once, without
// copying credentials, executing a task or rewriting the previous diagnosis.
func (s *Server) observeInboxPublicationConfiguration(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) {
	if d == nil || s.projectSvc == nil || d.ProjectID == "" || !s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) || (d.ExecutionCategory != "" && d.ExecutionCategory != task.ExecutionCategoryCode) {
		return
	}
	base := executionpolicy.FromInstructions(d.Instructions)
	if base.DenyDeploy || base.ReadOnlyRepository {
		return
	}
	owner, ownerErr := s.taskArtifactOwner(ctx, d)
	if ownerErr != nil || owner != origin.OwnerID {
		return
	}
	p, err := s.projectSvc.Get(ctx, d.ProjectID)
	if err != nil || p == nil || p.IsArchived || !project.SettingsFromMetadata(p.Metadata).IsAutoDeployEnabled() {
		return
	}
	// Only the publication configuration state is review evidence. The project
	// row's updated_at is volatile bookkeeping (every unrelated project write
	// bumps it), so including it minted a fresh review and invalidated phase
	// handoffs on every write even though the connection never changed.
	record := publicationConfigurationRecord{ProjectID: p.ID, State: s.publicationConnectionState(p)}
	raw, _ := json.Marshal(record)
	if current := publicationConfigurationObservation(d); current != nil && current.Message == string(raw) {
		return
	}
	event := &task.TaskActivity{ID: delegationMessageID("publication-configuration:" + d.ID + ":" + d.LatestAttempt.ID + ":" + string(raw)), TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: publicationConfigurationActivity, Author: "coordinator", Message: string(raw), CreatedAt: time.Now().UTC()}
	if s.taskSvc.Store().CreateActivity(ctx, event) != nil {
		// A concurrent dispatcher may have saved this identical observation.
		if saved, readErr := s.taskSvc.Store().ListActivities(ctx, d.ID); readErr == nil {
			for _, existing := range saved {
				if existing != nil && existing.ID == event.ID && existing.Message == event.Message {
					d.Activities = append(d.Activities, existing)
					return
				}
			}
		}
		log.Printf("publication configuration observation persistence failed task=%s attempt=%s", d.ID, d.LatestAttempt.ID)
		return
	}
	d.Activities = append(d.Activities, event)
}

func missingPublicationConnection(state string) bool {
	return state == "not_configured" || state == "unsupported" || state == "incomplete"
}

const missingPublicationConnectionGuidance = "The registered project has no usable production verification connection. This is a setup prerequisite, not evidence that implementation or deployment failed. Reconcile the approved production target and the owner's existing saved project connections before requesting more implementation. Reuse already authorized access where available; if access is genuinely absent, identify only the indispensable connection or consent. Never borrow ambient developer credentials, bypass host trust, alter the approved target, modify application code or repeat deployment solely to obtain a receipt. Inspect the actual saved outcome against every original criterion and preserve other verified gaps."
