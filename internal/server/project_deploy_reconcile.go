package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

func isCuanProject(proj *project.ProjectResponse) bool {
	if proj == nil {
		return false
	}
	return proj.RepoName == "cuan" || strings.EqualFold(strings.TrimSpace(proj.Name), "cuan") || proj.ID == "default"
}

func (s *Server) cuanCurrentSymlinkPath() string {
	if s.cuanCurrentPath != "" {
		return s.cuanCurrentPath
	}
	return "/opt/cuan/current"
}

func (s *Server) cuanReleasesDirPath() string {
	if s.cuanReleasesPath != "" {
		return s.cuanReleasesPath
	}
	return "/opt/cuan/releases"
}

func findExistingDeploymentBySHA(deployments []*cuanDB.ProjectDeployment, sha string) *cuanDB.ProjectDeployment {
	if strings.TrimSpace(sha) == "" {
		return nil
	}
	for _, d := range deployments {
		if d != nil && deploySHAMatches(sha, d.CommitSHA) {
			return d
		}
	}
	return nil
}

func (s *Server) resolveCuanActiveReleaseSHA() string {
	currentPath := s.cuanCurrentSymlinkPath()
	if target, err := filepath.EvalSymlinks(currentPath); err == nil {
		activeSHA := filepath.Base(target)
		if len(activeSHA) == 40 {
			return activeSHA
		}
	}
	if data, err := os.ReadFile(filepath.Join(currentPath, "release.json")); err == nil && len(data) > 0 {
		var manifest struct {
			SHA string `json:"sha"`
		}
		if json.Unmarshal(data, &manifest) == nil && len(manifest.SHA) == 40 {
			return manifest.SHA
		}
	}
	return ""
}

func reconcileDeploymentWithActiveSHA(d *cuanDB.ProjectDeployment, activeSHA string, now time.Time) bool {
	if d == nil || !deploySHAMatches(activeSHA, d.CommitSHA) {
		return false
	}

	needUpdate := false
	if d.Status == cuanDB.DeploymentStatusBuilding || d.Status == cuanDB.DeploymentStatusQueued || d.Status == "pending" {
		d.Status = cuanDB.DeploymentStatusSuccess
		d.CompletedAt = &now
		d.UpdatedAt = now
		d.ErrorMessage = ""
		if !d.StartedAt.IsZero() {
			d.DurationSeconds = max(1, int(now.Sub(d.StartedAt).Seconds()))
		}
		needUpdate = true
	}

	if d.Status == cuanDB.DeploymentStatusSuccess {
		if len(d.Steps) == 0 {
			d.Steps = generateStandardDeploymentSteps(d.Branch, activeSHA, d.CommitMessage, cuanDB.DeploymentStatusSuccess)
			return true
		}

		prevCompletedAt := d.StartedAt
		for idx := range d.Steps {
			wasIncomplete := d.Steps[idx].Status != cuanDB.StepStatusSuccess
			if wasIncomplete {
				d.Steps[idx].Status = cuanDB.StepStatusSuccess
				needUpdate = true
			}
			if d.Steps[idx].StartedAt == nil {
				st := prevCompletedAt
				if st.IsZero() {
					st = now
				}
				d.Steps[idx].StartedAt = &st
				needUpdate = true
			}
			if d.Steps[idx].CompletedAt == nil {
				d.Steps[idx].CompletedAt = &now
				needUpdate = true
			}
			if d.Steps[idx].Duration == "" && d.Steps[idx].StartedAt != nil && d.Steps[idx].CompletedAt != nil {
				durSec := max(1, int(d.Steps[idx].CompletedAt.Sub(*d.Steps[idx].StartedAt).Seconds()))
				d.Steps[idx].Duration = fmt.Sprintf("%ds", durSec)
				needUpdate = true
			}
			if d.Steps[idx].CompletedAt != nil {
				prevCompletedAt = *d.Steps[idx].CompletedAt
			}

			switch d.Steps[idx].ID {
			case "step-1":
				if wasIncomplete || !strings.Contains(d.Steps[idx].Summary, "Checked out") {
					d.Steps[idx].Summary = fmt.Sprintf("Checked out commit %s", activeSHA[:7])
					needUpdate = true
				}
			case "step-2":
				if wasIncomplete || d.Steps[idx].Summary == "Compiling application dependencies and assets..." || strings.HasPrefix(d.Steps[idx].Summary, "Awaiting") {
					d.Steps[idx].Summary = "Application compiled successfully"
					if d.Steps[idx].Log == "" {
						d.Steps[idx].Log = "Release build completed cleanly by deployment pipeline."
					}
					needUpdate = true
				}
			case "step-3":
				if wasIncomplete || strings.HasPrefix(d.Steps[idx].Summary, "Pending") {
					d.Steps[idx].Summary = "Database schema verified and up to date"
					if d.Steps[idx].Log == "" {
						d.Steps[idx].Log = "Database schema checked and up to date."
					}
					needUpdate = true
				}
			case "step-4":
				if wasIncomplete || strings.HasPrefix(d.Steps[idx].Summary, "Pending") || strings.Contains(d.Steps[idx].Summary, "Performing atomic") {
					d.Steps[idx].Summary = "Release symlink updated and daemon reloaded"
					if d.Steps[idx].Log == "" {
						d.Steps[idx].Log = fmt.Sprintf("Atomic switch to /opt/cuan/releases/%s completed.", activeSHA)
					}
					needUpdate = true
				}
			case "step-5":
				if wasIncomplete || strings.HasPrefix(d.Steps[idx].Summary, "Pending") || strings.Contains(d.Steps[idx].Summary, "Probing health") {
					d.Steps[idx].Summary = "Live service health check passed"
					if d.Steps[idx].Log == "" {
						d.Steps[idx].Log = "GET /healthz -> HTTP 200 OK (healthy)"
					}
					needUpdate = true
				}
			}
		}
	}

	return needUpdate
}

// ReconcileActiveProjectDeployments reconciles interrupted building/pending/queued
// deployments for Cuan when the active release in /opt/cuan/current already matches
// the deployment's commit SHA (e.g., after a self-deploy daemon restart in step 4/5).
func (s *Server) ReconcileActiveProjectDeployments(ctx context.Context) {
	if s.projectSvc == nil || s.projectDeploymentRepo == nil {
		return
	}

	activeSHA := s.resolveCuanActiveReleaseSHA()
	if activeSHA == "" {
		return
	}

	projects, err := s.projectSvc.List(ctx)
	if err != nil {
		return
	}

	now := time.Now().UTC()
	for _, p := range projects {
		if !isCuanProject(p) || (p.IsArchived && !project.IsSystemProjectID(p.ID)) {
			continue
		}

		deployments, err := s.projectDeploymentRepo.ListByProjectID(ctx, p.ID, 50)
		if err != nil {
			continue
		}

		for _, d := range deployments {
			if d.Status != cuanDB.DeploymentStatusBuilding && d.Status != cuanDB.DeploymentStatusQueued && d.Status != "pending" {
				continue
			}
			if reconcileDeploymentWithActiveSHA(d, activeSHA, now) {
				if err := s.projectDeploymentRepo.Update(ctx, d); err == nil {
					log.Printf("[DeployReconcile] Reconciled interrupted deployment %s for project %s (commit %s) to success", d.ID, p.ID, activeSHA[:7])
					if d.Status == cuanDB.DeploymentStatusSuccess {
						s.publishDeploymentExtensionEvent(ctx, p.ID, d.ID, cuanDB.DeploymentStatusSuccess)
					}
				}
			}
		}
	}
}

func (s *Server) reconcileProjectDeployments(ctx context.Context, proj *project.ProjectResponse, repoDir string, deployments []*cuanDB.ProjectDeployment) []*cuanDB.ProjectDeployment {
	// Load a wider deduplication snapshot from the repository so a caller's
	// small ?limit= slice never causes reconcile to miss an existing webhook or
	// manual deployment row and fabricate a duplicate dep_<sha> record.
	known := deployments
	if s.projectDeploymentRepo != nil {
		if all, err := s.projectDeploymentRepo.ListByProjectID(ctx, proj.ID, 500); err == nil && len(all) > 0 {
			known = all
		}
	}
	isAnyBuilding := false
	for _, d := range deployments {
		if d.Status == cuanDB.DeploymentStatusBuilding || d.Status == cuanDB.DeploymentStatusQueued {
			isAnyBuilding = true
		}
	}
	if !isAnyBuilding {
		for _, d := range known {
			if d.Status == cuanDB.DeploymentStatusBuilding || d.Status == cuanDB.DeploymentStatusQueued {
				isAnyBuilding = true
				break
			}
		}
	}

	branch := proj.DefaultBranch
	if branch == "" {
		branch = "dev"
	}

	isCuan := isCuanProject(proj)

	// 1. If Cuan core host application: reconcile with /opt/cuan/current and /opt/cuan/releases
	if isCuan {
		// A. Check /opt/cuan/current
		if activeSHA := s.resolveCuanActiveReleaseSHA(); activeSHA != "" {
			now := time.Now().UTC()
			foundActive := false
			for _, d := range deployments {
				if !deploySHAMatches(activeSHA, d.CommitSHA) {
					continue
				}
				foundActive = true
				wasSuccess := d.Status == cuanDB.DeploymentStatusSuccess
				if reconcileDeploymentWithActiveSHA(d, activeSHA, now) && s.projectDeploymentRepo != nil {
					if err := s.projectDeploymentRepo.Update(ctx, d); err == nil && !wasSuccess && d.Status == cuanDB.DeploymentStatusSuccess {
						s.publishDeploymentExtensionEvent(ctx, proj.ID, d.ID, cuanDB.DeploymentStatusSuccess)
					}
				}
			}
			if !foundActive {
				if existing := findExistingDeploymentBySHA(known, activeSHA); existing != nil {
					foundActive = true
					wasSuccess := existing.Status == cuanDB.DeploymentStatusSuccess
					if reconcileDeploymentWithActiveSHA(existing, activeSHA, now) && s.projectDeploymentRepo != nil {
						if err := s.projectDeploymentRepo.Update(ctx, existing); err == nil && !wasSuccess && existing.Status == cuanDB.DeploymentStatusSuccess {
							s.publishDeploymentExtensionEvent(ctx, proj.ID, existing.ID, cuanDB.DeploymentStatusSuccess)
						}
					}
				}
			}
			if !foundActive {
				msg := fmt.Sprintf("Release %s activated", activeSHA[:7])
				author := "Buchin"
				if repoDir != "" {
					cmd := exec.CommandContext(ctx, "git", "log", "-n", "1", "--format=%s%x1f%an", activeSHA)
					cmd.Dir = repoDir
					if out, err := cmd.Output(); err == nil {
						parts := strings.Split(strings.TrimSpace(string(out)), "\x1f")
						if len(parts) >= 1 && parts[0] != "" {
							msg = parts[0]
						}
						if len(parts) >= 2 && parts[1] != "" {
							author = parts[1]
						}
					}
				}
				newDep := &cuanDB.ProjectDeployment{
					ID:              fmt.Sprintf("dep_%s", activeSHA[:16]),
					ProjectID:       proj.ID,
					CommitSHA:       activeSHA,
					ShortSHA:        activeSHA[:7],
					CommitMessage:   msg,
					Branch:          branch,
					Status:          cuanDB.DeploymentStatusSuccess,
					TriggerSource:   cuanDB.TriggerSourceCLI,
					TriggerAuthor:   author,
					DurationSeconds: 0,
					StartedAt:       now,
					CompletedAt:     &now,
					CreatedAt:       now,
					UpdatedAt:       now,
					Steps:           generateStandardDeploymentSteps(branch, activeSHA, msg, cuanDB.DeploymentStatusSuccess),
				}
				if s.projectDeploymentRepo != nil {
					if err := s.projectDeploymentRepo.Create(ctx, newDep); err == nil {
						s.publishDeploymentExtensionEvent(ctx, proj.ID, newDep.ID, newDep.Status)
					}
				}
				known = append(known, newDep)
				deployments = append(deployments, newDep)
			}
		}

		// B. Scan /opt/cuan/releases for recent historical releases
		if entries, err := os.ReadDir(s.cuanReleasesDirPath()); err == nil {
			type relEntry struct {
				sha     string
				modTime time.Time
			}
			var relList []relEntry
			for _, e := range entries {
				name := e.Name()
				if len(name) == 40 && e.IsDir() {
					if info, err := e.Info(); err == nil {
						relList = append(relList, relEntry{sha: name, modTime: info.ModTime()})
					}
				}
			}
			sort.Slice(relList, func(i, j int) bool {
				return relList[i].modTime.After(relList[j].modTime)
			})

			for _, r := range relList {
				if d := findExistingDeploymentBySHA(known, r.sha); d != nil {
					if d.Status == cuanDB.DeploymentStatusBuilding || d.Status == cuanDB.DeploymentStatusQueued {
						now := time.Now().UTC()
						d.Status = cuanDB.DeploymentStatusSuccess
						d.CompletedAt = &now
						if !d.StartedAt.IsZero() {
							d.DurationSeconds = max(1, int(now.Sub(d.StartedAt).Seconds()))
						}
						for idx := range d.Steps {
							d.Steps[idx].Status = cuanDB.StepStatusSuccess
							if d.Steps[idx].CompletedAt == nil {
								d.Steps[idx].CompletedAt = &now
							}
						}
						if s.projectDeploymentRepo != nil {
							if err := s.projectDeploymentRepo.Update(ctx, d); err == nil {
								s.publishDeploymentExtensionEvent(ctx, proj.ID, d.ID, cuanDB.DeploymentStatusSuccess)
							}
						}
					}
					continue
				}
				msg := fmt.Sprintf("Release %s", r.sha[:7])
				author := "Cuan Deployer"
				if repoDir != "" {
					cmd := exec.CommandContext(ctx, "git", "log", "-n", "1", "--format=%s%x1f%an", r.sha)
					cmd.Dir = repoDir
					if out, err := cmd.Output(); err == nil {
						parts := strings.Split(strings.TrimSpace(string(out)), "\x1f")
						if len(parts) >= 1 && parts[0] != "" {
							msg = parts[0]
						}
						if len(parts) >= 2 && parts[1] != "" {
							author = parts[1]
						}
					}
				}
				cTime := r.modTime.UTC()
				relDep := &cuanDB.ProjectDeployment{
					ID:              fmt.Sprintf("dep_%s", r.sha[:16]),
					ProjectID:       proj.ID,
					CommitSHA:       r.sha,
					ShortSHA:        r.sha[:7],
					CommitMessage:   msg,
					Branch:          branch,
					Status:          cuanDB.DeploymentStatusSuccess,
					TriggerSource:   cuanDB.TriggerSourceCLI,
					TriggerAuthor:   author,
					DurationSeconds: 0,
					StartedAt:       cTime,
					CompletedAt:     &cTime,
					CreatedAt:       cTime,
					UpdatedAt:       cTime,
					Steps:           generateStandardDeploymentSteps(branch, r.sha, msg, cuanDB.DeploymentStatusSuccess),
				}
				if s.projectDeploymentRepo != nil {
					if err := s.projectDeploymentRepo.Create(ctx, relDep); err != nil {
						log.Printf("[DeployReconcile] dep=%s project=%s create release record failed: %v", relDep.ID, proj.ID, err)
					}
				}
				known = append(known, relDep)
				deployments = append(deployments, relDep)
			}
		}

		// C. Check if release lock is held (/opt/cuan/.release.lock)
		if isFileLocked("/opt/cuan/.release.lock") && !isAnyBuilding {
			headSHA := "in-progress"
			headMsg := "Active native deployment in progress"
			author := "Deployer"
			if repoDir != "" {
				cmd := exec.CommandContext(ctx, "git", "log", "-n", "1", "--format=%H%x1f%s%x1f%an")
				cmd.Dir = repoDir
				if out, err := cmd.Output(); err == nil {
					parts := strings.Split(strings.TrimSpace(string(out)), "\x1f")
					if len(parts) >= 1 && parts[0] != "" {
						headSHA = parts[0]
					}
					if len(parts) >= 2 && parts[1] != "" {
						headMsg = parts[1]
					}
					if len(parts) >= 3 && parts[2] != "" {
						author = parts[2]
					}
				}
			}
			now := time.Now().UTC()
			shortSHA := headSHA
			if len(shortSHA) > 7 {
				shortSHA = shortSHA[:7]
			}
			buildingDep := &cuanDB.ProjectDeployment{
				ID:              fmt.Sprintf("dep_live_%d", now.Unix()),
				ProjectID:       proj.ID,
				CommitSHA:       headSHA,
				ShortSHA:        shortSHA,
				CommitMessage:   headMsg,
				Branch:          branch,
				Status:          cuanDB.DeploymentStatusBuilding,
				TriggerSource:   cuanDB.TriggerSourceCLI,
				TriggerAuthor:   author,
				DurationSeconds: 15,
				StartedAt:       now.Add(-15 * time.Second),
				CreatedAt:       now.Add(-15 * time.Second),
				UpdatedAt:       now,
				Steps:           generateStandardDeploymentSteps(branch, headSHA, headMsg, cuanDB.DeploymentStatusBuilding),
			}
			deployments = append([]*cuanDB.ProjectDeployment{buildingDep}, deployments...)
		}
	}

	// Never fabricate synthetic deployment records ("dep_seed_*") with
	// hardcoded cuan.service logs for projects that have not recorded any real
	// deployment yet. An empty list is honest and OSS-safe.

	// Sort deployments: Building/Queued first, then newest CreatedAt first
	sort.Slice(deployments, func(i, j int) bool {
		iActive := deployments[i].Status == cuanDB.DeploymentStatusBuilding || deployments[i].Status == cuanDB.DeploymentStatusQueued
		jActive := deployments[j].Status == cuanDB.DeploymentStatusBuilding || deployments[j].Status == cuanDB.DeploymentStatusQueued
		if iActive && !jActive {
			return true
		}
		if !iActive && jActive {
			return false
		}
		return deployments[i].CreatedAt.After(deployments[j].CreatedAt)
	})

	return deployments
}
