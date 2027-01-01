package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskcli"
	"github.com/buchin/cuan/internal/workflow"
	"github.com/go-chi/chi/v5"
)

type taskAgentGrant struct {
	TaskID, AttemptID, AgentID string
	Expires                    time.Time
	ArtifactRoot               *os.Root
	EvidenceRoot               *os.Root
}

func (s *Server) issueTaskAgent(ctx context.Context, taskID, attemptID, agentID string, contextParts ...string) ([]string, string, string, func(), error) {
	none := func() {}
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		return nil, "", "", none, e
	}
	token := hex.EncodeToString(b[:])
	digest := sha256.Sum256([]byte(token))
	dir, e := os.MkdirTemp("", "cuan-task-agent-")
	if e != nil {
		return nil, "", "", none, e
	}
	var artifactRoot *os.Root
	var evidenceRoot *os.Root
	cleanup := func() {
		s.forgetTaskGrant(digest)
		_ = os.Remove(taskGrantPath(digest))
		if artifactRoot != nil {
			_ = artifactRoot.Close()
		}
		if evidenceRoot != nil {
			_ = evidenceRoot.Close()
		}
		_ = os.RemoveAll(dir)
	}
	_ = agent.EnsureAntigravityMCPConfig("")
	if workspace, ok := ctx.Value(taskAgentWorkspaceKey{}).(string); ok && workspace != "" {
		artifactRoot, e = os.OpenRoot(workspace)
		if e != nil {
			cleanup()
			return nil, "", "", none, e
		}
	}
	evidenceDir := filepath.Join(dir, "artifacts")
	if e = os.Mkdir(evidenceDir, 0700); e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	if evidenceRoot, e = os.OpenRoot(evidenceDir); e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	base := strings.TrimRight(strings.TrimSpace(s.localServerBaseURL()), "/")
	// Config defaults RunnerServerURL to http://localhost:<port>, so checking
	// whether the setting is empty mistakes that local default for an explicit
	// remote endpoint. Remote agents cannot report through loopback. Keep an
	// explicitly injected taskAgentURL, and replace any loopback bind with the
	// configured public origin when one is available.
	if s.taskAgentURL == "" && taskAgentBaseNeedsPublicURL(base) {
		if public := taskAgentPublicAppBaseURL(os.Getenv("CUAN_PUBLIC_APP_URL")); public != "" {
			base = public
		}
	}
	c := taskcli.Capability{API: base + "/api/v1/task-agent/" + taskID, Token: token, TaskID: taskID, AttemptID: attemptID, ArtifactsDir: evidenceDir, ReportFile: filepath.Join(dir, "report.json")}
	data, _ := json.Marshal(c)
	file := filepath.Join(dir, "capability.json")
	if e = os.WriteFile(file, data, 0600); e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	executable, e := os.Executable()
	if e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	if e = s.taskSvc.RequireAgentReport(ctx, taskID, attemptID, agentID); e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	grant := taskAgentGrant{TaskID: taskID, AttemptID: attemptID, AgentID: agentID, Expires: time.Now().Add(8*time.Hour + 5*time.Minute), ArtifactRoot: artifactRoot, EvidenceRoot: evidenceRoot}
	workspace, _ := ctx.Value(taskAgentWorkspaceKey{}).(string)
	if e = s.persistTaskGrant(digest, grant, workspace); e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	s.taskAgentGrants.Store(digest, grant)
	instructions := `## Session guidance
Respond to the actual request. A greeting or question is not a request to build
an application, create a repository, inspect deployment, or write tests.
For conversational requests, answer directly and briefly; do not invent coding
work or a project. Use tools only when needed for the request or final reporting.
Do not expand the request into extra deliverables. Refine a title only to clarify
the human request, never to invent scope. Acceptance criteria must derive from
the request rather than justify extra work.
Before the final report, compare the result with the original human instructions:
does it answer the request, stay within scope, and use the correct workspace?
Passing tests alone does not establish that the requested work was delivered.
Include this alignment and actual output location in completion evidence when
relevant; for conversation, no file location or automated tests are required.

For file work, use the explicit workspace below (also WORKSPACE_DIR/PWD), even
if a provider suggests its account-profile scratch directory. Do not create
deliverables in a provider profile or scratch directory. Follow existing
project conventions and stack. If no project stack exists and software is
explicitly requested, default to Go backend and React/Vite/TypeScript frontend.
Environment & tooling awareness: Check available build tools before attempting heavy builds or test runs. If build toolchains (e.g. Go compiler, npm/node modules) are absent or incomplete on this host, do not spend time installing packages or waiting in background loops. Rely on targeted code inspection, syntax verification, and static analysis to implement and verify scoped changes. Deliver clean, verified changes and clearly document what was verified and any environment limitations in the completion report.
Project Runbook & Operational Directives: For operational, administrative, data-verification or status-change tasks on project repositories (e.g. Laravel/Dojo with artisan commands, composer, npm scripts, database migrations, or payments inspection): utilize the project's official CLI / Artisan / runbook commands directly (e.g. php artisan payment:..., php artisan ..., composer ..., or relevant CLI scripts) rather than reading dozens of source files or writing new code from scratch. Run the appropriate command, verify exit status, and report results with concrete evidence.
Owner-authorized operational access: When the task instructions or latest Owner follow-up explicitly authorizes an operational method and the registered project runbook supplies the credentials or access path, actually try that method within the approved scope before reporting an access blocker. A missing MCP connector, absent app API token, or a helper CLI allowlist that omits the requested operation does not by itself prove that the project’s authorized CLI, Artisan, or VPS path is unavailable. Use the project’s documented access path and existing project credentials; do not expose credentials, search unrelated chats or host credential stores, broaden the requested effect, or bypass a real authentication or safety boundary. Before blocking, report the specific authorized command/tool attempted and its actual authentication, connectivity, or permission error. If the Owner authorized a method after the task snapshot was created, preserve that same task and carry the authorization into its revision rather than rerunning stale instructions.
Do not inspect, reverse-engineer, or search the Cuan server binary to understand
this reporting tool. If the tool fails, report its actual error as a blocker.
Project tests and build scripts must not inherit the live reporting capability.
Run them with CUAN_TASK_CAPABILITY_JSON, CUAN_TASK_CAPABILITY_FILE,
CUAN_TASK_EXECUTABLE and CUAN_TASK_ARTIFACTS_DIR unset in that child command
(for example, env -u CUAN_TASK_CAPABILITY_JSON -u CUAN_TASK_CAPABILITY_FILE
-u CUAN_TASK_EXECUTABLE -u CUAN_TASK_ARTIFACTS_DIR go test ...). Keep these
variables available in your own session for its explicit task reports. Capture
test output in the bound artifact directory using the parent shell; tests must
not report examples into the live task or start another agent execution.

Verification ownership for repository implementation: use focused checks while
editing to establish the original acceptance criteria, including failure and
security boundaries. The native runner executes the registered project checks
after your final report; report those as pending until its receipt exists.
Do not repeatedly run the same unchanged suite or run an encompassing suite just
to repeat checks already passed. Rerun affected checks after a relevant change
or failure. If the original task explicitly requires a suite before handoff,
run it once on the final source and retain its actual output. This does not waive
any required check or independent verification, and passing your own tests is
not proof that every original requirement has been satisfied.

For repository work, the runner prepares your bound repository checkout before
starting this session. Standalone artifact work instead has a private output
workspace: create and inspect only the requested file, without cloning or setting
up a repository, software stack or service. For repository work, inspect the
prepared checkout and preserve its existing files;
do not clone a duplicate merely because a standalone gh CLI is not signed in.
The current task's publication_configuration describes only the owner's registered
production verification setup. not_configured, incomplete or unsupported is a
setup prerequisite, not proof that code or deployment failed. Reconcile the
approved target and existing owner-saved access before repeating implementation.
Never borrow ambient developer credentials or redeploy just to obtain evidence.
Use task get or get_current_task for the current task's github_connection status.
The read-only get_github_connection MCP tool and integration github show command
also use this session's task capability. A connected status is not proof of a
particular repository's permissions. When authorized to inspect or shallow-clone
another GitHub repository visible to the saved Owner connection without exposing
tokens to the shell, use the server-side read-only Git Smart-HTTP proxy at
<api>/github-git/<owner>/<repo>.git with
git -c http.extraHeader="Authorization: Bearer <token>" clone --depth 1 ...
using the api and token fields from CUAN_TASK_CAPABILITY_FILE (never
print the token; pushes are rejected with 403 at the HTTP layer). Never search Cuan host configuration,
production databases, provider profiles or credential stores for GitHub tokens,
Owner API credentials or signing keys. Never use sudo/psql or invent an Owner
token to bypass a missing scoped operation. Report the exact scoped-tool error
and preserve your workspace if the necessary operation is unavailable.
Read-only platform context across the Owner's workspace is available through the
same official CLI/MCP surfaces (list_tasks, get_task, list_projects,
get_project, inspect_current_project_repository, list_project_deployments,
get_project_deployment): a bound session can read compact non-secret
tasks/projects/deployments (pass project_id when checking a sibling project) —
never raw sibling instructions, Owner credentials, or the host database.
In task get, live_release_commit_sha identifies the running Cuan platform server.
For any other project, that field does not identify the project's live release.
Use the bound project's deployment record and authorized runtime observations
to verify that project. A deployment record alone does not prove what is live.
Use these for inventory/duplicate checks and previous-phase status instead of
reporting blocked on reads that are in fact scoped-available. For writable tasks
(allow_push=true, read_only_repository=false) on a blank project with no repo_url
yet, use create_current_project_repository (or "$CUAN_TASK_EXECUTABLE" task create-repo)
to create/connect the GitHub repository via the saved Owner connection without
raw tokens, then commit and call push_current_task ("$CUAN_TASK_EXECUTABLE" task push).
These bound tools return server-verified repository metadata, branch, remote_ref,
and remote_head_sha from the Owner's saved GitHub connection; treat their receipt
as authoritative remote verification rather than marking blocked when unauthenticated
sandbox gh or git ls-remote fails. For writable non-read-only tasks that need to
register or update a project-scoped custom HTTPS MCP connector without exposing
tokens, pipe the JSON payload into "$CUAN_TASK_EXECUTABLE" task provision-remote
(stdin only; write-only) or call provision_current_project_remote_mcp. For
writable or ops tasks bound to a registered project that need to store a new
secret (such as an SSH private key) into the project's encrypted environment
without printing or echoing its value, use
"$CUAN_TASK_EXECUTABLE" task env-import --key KEY --file /path/to/secret (or
omit --file to read from stdin; write-only, rejects existing keys with 409,
never returns the secret). To inspect private GitHub
repositories without raw tokens, use "$CUAN_TASK_EXECUTABLE" task inspect-repo
--owner OWNER --name REPO for metadata (including created_at) and
"$CUAN_TASK_EXECUTABLE" task archive --owner OWNER --repo REPO --output
session:archive.tar.gz for streaming tarball/zipball download. Other
Owner/account-wide writes remain Coordinator operations.

## Task reporting
The built-in command is "$CUAN_TASK_EXECUTABLE" task.
Run task get only when additional task context is needed. Metadata and checklists
are optional; keep simple requests simple. Use task --help for supported flags.
Task-specific prohibitions on push or deployment override the generic delivery defaults below. If publication is forbidden, retain and report the local artifact instead.
For repository implementation, commit only your scoped changes. Save the task
branch with "$CUAN_TASK_EXECUTABLE" task push before reporting delivery. This
pushes only the bound branch; it does not commit files, merge or deploy. A failed
push retains local work; report the concrete access/conflict blocker. Never
print credentials or force-push.
Definition of Done & Automated Deployment:
Follow this session's native stage and original scope. A developer prepares the
exact source and reports its checks for independent review. A read-only verifier
inspects its bound source or running result and reports evidence; it never deploys
or repairs that snapshot. The coordinator owns the subsequent publication handoff
and final acceptance. Do not treat a successful stage as completion of the task.
For auto_deploy projects whose requested result requires source publication,
final delivery requires verified live release and smoke checks, not just a local
commit or branch push. Account diagnosis and already-resolved outcomes do not
justify publishing unrelated historical source. Report a concrete remaining gap
rather than inventing implementation or delivery evidence.
When build/runtime prerequisites are missing, use the maintained project setup
only within this session's scope. Never handcraft replacement build manifests,
assets, generated application output or runtime responses to make acceptance
checks pass. Existing explicit unit-test mocks remain unit-test evidence only;
they do not prove the actual application or live user flow works. In a read-only
snapshot, report the exact preparation failure for native recovery instead of
changing its verification inputs. Preserve the original failure and source.
For substantial work, publish meaningful task report --progress "..." checkpoints.
Deployment Branch Guardrail: For any project, when releasing or deploying changes, all commits must be merged to the project's configured deployment branch (CUAN_DEPLOY_BRANCH or cuan.deployBranch in git config) before executing deployment. Direct deployment from temporary task branches (cuan/task-*) is strictly prohibited.
Use the repository's maintained deployment entry point and its release integrity gates. Never replace it with hand-written release assembly, direct current/previous symlink switches, manually changed schema counts, skipped branch-sync checks or --allow-divergent. A missing Git object or access error is a publication prerequisite to reconcile, not permission to disable the gate. Preserve the local commits and exact error, save a factual checkpoint, and report the remaining publication gap. Do not infer missing code from a compiled binary's strings or symbol names; inspect the actual source, revision and behavior.

## Mandatory Task Agent Directives (Product Owner Mandate)
1. Lean and Modular Implementation:
Keep changes focused, modular and efficient. Use relevant targeted checks and report actual timings; do not change unrelated code to satisfy an invented timing threshold.
2. Project Documentation:
Update relevant documentation and product pages when required by this task's approved scope and repository guidance. Never introduce Cuan-specific files or requirements into another project. A file's existence alone does not establish that documentation is correct or current.
3. Internal DoD Evaluator Compliance:
Cuan's autonomous DoD Evaluator records applicable workspace checks. The coordinator separately reviews the actual original requirements, including documentation, visual quality and publication. Passing workspace checks does not establish every acceptance criterion.

Put the actual result in the final task report; the coordinator delivers the
user-facing reply after verification. Do not prepare a second completion speech.
You are the task worker, not the Owner. Never use chat send, send_inbox_message,
create_inbox_conversation or owner task-update tools to deliver your answer or
approve work. Those tools create owner instructions, not worker reports. Publish
progress/results only through the task reporting capability below. When using
MCP, get_current_task, report_current_task and push_current_task use that same
capability without task IDs; use report_current_task for checkpoints/results. The Inbox
coordinator delivers the result with the assistant identity after verification.
When the requested result is a downloadable file, attach each deliverable to the
final report with --artifact "relative/path" (repeatable, up to eight files, 10 MB
per file and 25 MB total). Paths must be relative to WORKSPACE_DIR; do not attach
credentials, hidden files or private keys. Cuan copies the files into private
Inbox attachments so the user can download them without server access. Merely
printing a file:// link or server path does not deliver a file. Examples below show
transport flags; when the task has saved criteria, also supply --report-file with
the complete current dod_checklist as described below. Example:
"$CUAN_TASK_EXECUTABLE" task report --state done --summary "Files ready" --complete-note "Actual verification" --artifact "output.html" --artifact "README.md"
For verification without modifying the repository, write screenshots or reports
under "$CUAN_TASK_ARTIFACTS_DIR". This is a private output directory bound to this
attempt, outside the repository. Attach those files using session-relative paths:
"$CUAN_TASK_EXECUTABLE" task report --state review --summary "Visual checks" --complete-note "Observed findings" --artifact "session:mobile.png" --artifact "session:desktop.png"
The session prefix selects only the bound output directory, never an arbitrary
server path. Do not copy secrets, credentials or hidden files into deliverables.
For completed implementation, finish with:
"$CUAN_TASK_EXECUTABLE" task report --state done --summary "Actual result" --complete-note "Verification and limitations"
For a greeting/question with no file changes, use --state review --result-kind answer.
Use --state review when implementation still needs review.
For implementation, file changes or uncertain classification, use --result-kind implementation (the default).
Edit the prepared CUAN_TASK_REPORT_FILE directly; it already contains the
original criteria with empty evidence. Only if that file is missing, recover it
with task report-template (or prepare_current_task_report in MCP) rather than
reconstructing criterion IDs and text. Fill actual findings before submission. Read task get when
additional scope/context is needed or a report is uncertain/rejected. Both review and done require current
observations for EVERY saved acceptance criterion, preserving its text, ID and
order. Previous attempts' checklist evidence cannot substitute for this report.
Supply completed:true only for verified criteria, with a concrete "evidence"
string (observed result, command output, artifact or live check). For unmet
criteria, use completed:false and a factual gap in a review report; for a blocker
use state blocked. Done requires actual completed work and verification evidence.
If final reporting is rejected, correct and resubmit within this same active
attempt; do not stop or start another task.
Use task report --report-file with JSON containing dod_checklist to send these
structured observations. Do not mark unchecked criteria complete implicitly,
remove criteria, or add revision instructions to the approved checklist.
For long work, publish task report --progress checkpoints before risky or slow
steps and after each verified milestone. On continuation inspect the same task
workspace and checkpoints; reconcile uncertain external effects before repeating.
Retry only unfinished approved work; retain verified artifacts and branch.
For a greeting/question, put the actual useful answer in --summary, not a meta-description such as "Responded to the message". Explain in --complete-note that no files/tests were needed. Never claim unperformed work. For a blocker use --state blocked
with summary and concrete evidence instead.
When the user explicitly requested concrete outputs or deliverables (such as a list of published URLs, created links/IDs, or key requested answers), include every exact item in deliverables in CUAN_TASK_REPORT_FILE (or --deliverable / summary) so Inbox chat presents them directly; never summarize them away as "URLs verified" or leave them only in complete_note.
A final report closes this session automatically after output drains.
Human instructions are read-only. Never print the private
capability file. Need structured metadata? task --help documents --report-file.
`
	detail, detailErr := s.taskSvc.GetTaskDetail(ctx, taskID)
	if detailErr != nil || detail == nil {
		cleanup()
		return nil, "", "", none, errors.New("The original task reporting context is unavailable")
	}
	// Prepare the same blank writable report as the scoped CLI, once at launch.
	// No current or historical completion claim becomes a default observation.
	var currentAttempt any
	if detail.LatestAttempt != nil {
		currentAttempt = map[string]string{"id": detail.LatestAttempt.ID}
	}
	currentJSON, e := json.Marshal(map[string]any{"id": detail.ID, "latest_attempt": currentAttempt, "dod_checklist": detail.DoDChecklist})
	if e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	reportJSON, e := taskcli.PrepareReportTemplate(currentJSON, c)
	if e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	reportFile := c.ReportFile
	if e = os.WriteFile(reportFile, reportJSON, 0600); e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	artifactOnly := executionpolicy.StandaloneArtifactWork(detail.Instructions)
	if artifactOnly {
		instructions = artifactSessionGuidance(detail.DoDChecklist)
	} else {
		if len(detail.DoDChecklist) > 0 {
			var dodBuilder strings.Builder
			dodBuilder.WriteString("\n## Acceptance Criteria (Definition of Done)\nThe following criteria must be fulfilled and verified before reporting completion:\n")
			for i, item := range detail.DoDChecklist {
				if item.NotApplicable {
					reason := strings.TrimSpace(item.Evidence)
					if reason == "" {
						reason = "deferred per Owner decision"
					}
					dodBuilder.WriteString(fmt.Sprintf("%d. [NOT APPLICABLE — %s] %s\n", i+1, reason, item.Text))
					continue
				}
				dodBuilder.WriteString(fmt.Sprintf("%d. %s\n", i+1, item.Text))
			}
			instructions = dodBuilder.String() + "\n" + instructions
		}
		// Entry points supply the actual repository guidance once. This private
		// guide carries reporting/workflow context, never the API host's AGENTS.
		instructions = workflow.Developer + "\n\n" + instructions
		techTasteMode := ""
		if s.projectSvc != nil && detail.ProjectID != "" {
			if p, projErr := s.projectSvc.Get(ctx, detail.ProjectID); projErr == nil && p != nil {
				techTasteMode = project.SettingsFromMetadata(p.Metadata).ResourceAccessModes["context:taste:technical"]
			}
		}
		if techTasteMode == "pull" || techTasteMode == "approval" {
			instructions += "\n\nTechnical Taste is available on demand via the Resource Broker (`context:taste:technical`).\n"
		} else if techTaste := s.formatTechnicalTastePrompt(ctx); techTaste != "" {
			instructions += "\n\n" + techTaste + "\n"
		}
	}
	for _, part := range contextParts {
		if strings.TrimSpace(part) != "" {
			instructions += "\n" + part + "\n"
		}
	}
	instructions = "## Prepared report file\nA fresh report template is already available at CUAN_TASK_REPORT_FILE for this exact task/attempt. It preserves every original criterion with empty evidence and completed=false. Fill that existing JSON with your factual summary, complete_note and observed criterion evidence, then submit:\n\"$CUAN_TASK_EXECUTABLE\" task report --report-file \"$CUAN_TASK_REPORT_FILE\"\nAdd --artifact for each actual deliverable. Do not run help, inspect environment variables, or fetch another template just to rediscover this reporting format. Use scoped task get if actual task context is missing or a report is uncertain/rejected. Template preparation does not submit or accept work.\n\n" + instructions
	guide := filepath.Join(dir, "session.md")
	if e = os.WriteFile(guide, []byte(instructions), 0600); e != nil {
		cleanup()
		return nil, "", "", none, e
	}
	prompt := "\n\nA fresh report template is prepared at CUAN_TASK_REPORT_FILE. Read the session guidance at " + guide + " before proceeding."
	if artifactOnly {
		prompt = "\n\n" + instructions
	}
	return []string{"CUAN_TASK_CAPABILITY_FILE=" + file, "CUAN_TASK_EXECUTABLE=" + executable, "CUAN_TASK_ARTIFACTS_DIR=" + evidenceDir, "CUAN_TASK_REPORT_FILE=" + reportFile, "CUAN_TASK_CAPABILITY_JSON="}, prompt, token, cleanup, nil

}

func taskAgentPublicAppBaseURL(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return ""
	}
	return u.String()
}

func taskAgentBaseNeedsPublicURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return true
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
func (s *Server) authenticateTaskAgentGrant(w http.ResponseWriter, r *http.Request) (taskAgentGrant, *task.TaskDetailResponse, bool) {
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	digest := sha256.Sum256([]byte(raw))
	value, ok := s.taskAgentGrants.Load(digest)
	// Only a previously issued authenticated record can restore a grant after
	// restart. Unknown tokens still fail closed, regardless of their length.
	if !ok && raw != "" {
		if restored, err := s.loadTaskGrant(digest); err == nil {
			value, ok = restored, true
		}
	}

	if !ok || raw == "" {
		respondJSONError(w, 401, "Task session access is unavailable")
		return taskAgentGrant{}, nil, false
	}
	g := value.(taskAgentGrant)
	if time.Now().After(g.Expires) {
		s.forgetTaskGrant(digest)
		respondJSONError(w, 401, "Task session access expired")
		return taskAgentGrant{}, nil, false
	}
	if chi.URLParam(r, "id") != g.TaskID {
		respondJSONError(w, 403, "This session can access only its bound task")
		return taskAgentGrant{}, nil, false
	}
	latest, e := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if e != nil || latest.LatestAttempt == nil || latest.LatestAttempt.ID != g.AttemptID || latest.LatestAttempt.Status != task.AttemptStatusRunning {
		respondJSONError(w, 409, "This task attempt is no longer active")
		return taskAgentGrant{}, nil, false
	}
	return g, latest, true
}

func (s *Server) handleTaskAgent(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var e error
	if r.Method == "POST" && (strings.HasSuffix(r.URL.Path, "/push") || strings.HasSuffix(r.URL.Path, "/publish")) {
		limits, policyErr := s.taskSvc.AttemptPublicationPolicy(r.Context(), g.TaskID, g.AttemptID)
		if policyErr != nil {
			respondJSONError(w, 503, "Task publication limits are unavailable")
			return
		}
		if limits.DenyPush {
			respondJSONError(w, 403, "This task scope forbids pushing. Local work is preserved.")
			return
		}
		if s.projectSvc == nil {
			respondJSONError(w, 503, "Project access is unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		publish := strings.HasSuffix(r.URL.Path, "/publish")
		isBundle := publish && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-git-bundle")
		root, closeRoot, err := s.taskExecutionRoot(ctx, g, latest)
		if err != nil && isBundle && s.cfg.WorkspacesDir != "" {
			if seeded, seedErr := s.seedRemoteBundleWorkspace(ctx, g.TaskID, latest.ProjectID); seedErr == nil {
				defer func() { _ = seeded.Close() }()
				root, closeRoot, err = seeded, func() {}, nil
			} else {
				log.Printf("[task-agent] seedRemoteBundleWorkspace failed for %s: %v", g.TaskID, seedErr)
			}
		}
		if err != nil {
			respondJSONError(w, 409, err.Error())
			return
		}
		defer closeRoot()
		var commit string
		var remoteRef string
		var repoURL string
		var pr *git.PullRequestResult
		branch := latest.BranchName
		nativeRoot := root != nil && g.ArtifactRoot != nil && root != g.ArtifactRoot
		prebuiltWorktree := false
		if !nativeRoot && publish && root != nil && g.ArtifactRoot != nil && s.isVerifiedTaskWorktree(ctx, latest, root.Name()) {
			nativeRoot, prebuiltWorktree = true, true
		}
		if nativeRoot {
			if branch == "" && prebuiltWorktree {
				branch = taskWorktreeCheckedOutBranch(ctx, root.Name())
			}
			if branch == "" {
				branch = "task/" + latest.ID
			}
			if p, pErr := s.projectSvc.Get(ctx, latest.ProjectID); pErr == nil && p != nil {
				repoURL = p.RepoURL
			}
			remoteRef = "refs/heads/" + branch
			if isBundle {
				bundleBranch := strings.TrimSpace(r.Header.Get("X-Cuan-Bundle-Branch"))
				bundleCommit := strings.TrimSpace(r.Header.Get("X-Cuan-Bundle-Commit"))
				if bundleBranch != "" && bundleBranch != branch {
					respondJSONError(w, 409, fmt.Sprintf("Bundle branch %q does not match bound task branch %q", bundleBranch, branch))
					return
				}
				if !(prebuiltWorktree && taskWorktreeCleanHeadMatch(ctx, root.Name(), branch, bundleCommit)) {
					if err = git.NewClient().ImportBranchBundle(ctx, root.Name(), r.Body, branch, bundleCommit); err != nil {
						respondJSONError(w, 409, fmt.Sprintf("Failed to import runner git bundle: %v", err))
						return
					}
				}
			}
			commit, pr, err = s.projectSvc.PushNativeTaskBranch(ctx, latest.ID, latest.ProjectID, latest.Instructions, root.Name(), branch, publish, latest.Title)
		} else if publish {
			err = errors.New("The native execution workspace could not be verified. Local work is preserved")
		} else {
			var pushed project.TaskPushResult
			pushed, err = s.projectSvc.PushTaskBranchWithDetails(ctx, g.TaskID, latest.ProjectID, latest.Instructions)
			if err == nil {
				commit = pushed.CommitSHA
				branch = pushed.Branch
				remoteRef = pushed.RemoteRef
				repoURL = pushed.RepoURL
			}
		}
		if err != nil {
			if errors.Is(err, project.ErrGitHubConnectionRequired) {
				if e := s.taskSvc.RecordGitHubPrerequisite(ctx, g.TaskID, g.AttemptID, false); e != nil {
					respondJSONError(w, 503, "Could not retain the GitHub connection requirement. Local work is unchanged.")
					return
				}
				respondJSON(w, 409, map[string]any{"error": err.Error(), "code": "github_connection_required", "connect_url": "/settings/integrations/github?return_to=" + taskWebPath(latest.ProjectID, g.TaskID)})
				return
			}
			respondJSONError(w, 409, err.Error())
			return
		}
		if err := s.taskSvc.RecordGitHubPrerequisite(ctx, g.TaskID, g.AttemptID, true); err != nil {
			log.Printf("[task-agent] record github prereq(true) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, err)
		}
		respondJSON(w, 200, map[string]any{
			"commit_sha":              commit,
			"branch":                  branch,
			"remote_ref":              remoteRef,
			"repo_url":                repoURL,
			"remote_head_sha":         commit,
			"verified_by_server":      true,
			"pull_request":            pr,
			"pushed":                  true,
			"scope":                   "bound task branch",
			"uncommitted_files_saved": false,
		})
		return
	}
	if r.Method == "GET" {
		if r.URL.Query().Get("report_status") == "1" {
			var attemptReports []*task.TaskActivity
			for _, a := range latest.Activities {
				if a != nil && a.AttemptID != nil && *a.AttemptID == g.AttemptID && a.ActivityType == "agent_report" {
					attemptReports = append(attemptReports, a)
				}
			}
			slim := struct {
				ID           string               `json:"id"`
				Summary      string               `json:"summary,omitempty"`
				CompleteNote string               `json:"complete_note,omitempty"`
				DoDChecklist []task.DoDItem       `json:"dod_checklist,omitempty"`
				Activities   []*task.TaskActivity `json:"activities,omitempty"`
			}{
				ID:         latest.ID,
				Activities: attemptReports,
			}
			checker := task.TaskDetailResponse{Task: latest.Task, Activities: attemptReports}
			if checker.FinalAgentReportState(g.AttemptID) != "" {
				slim.Summary = latest.Summary
				slim.CompleteNote = latest.CompleteNote
				slim.DoDChecklist = latest.DoDChecklist
			}
			respondJSON(w, 200, slim)
			return
		}
		view := *latest
		view.Instructions = project.TaskPromptInstructions(latest.Instructions)
		sourceAttachments := s.taskAgentSourceAttachments(r.Context(), latest)
		liveReleaseSHA := ""
		if s.cfg != nil && s.cfg.SourceRepository != "" && s.projectSvc != nil && latest.ProjectID != "" {
			if p, err := s.projectSvc.Get(r.Context(), latest.ProjectID); err == nil && p != nil {
				if owner, name, parseErr := git.ParseGitHubURL(p.RepoURL); parseErr == nil {
					if strings.EqualFold(owner+"/"+name, s.cfg.SourceRepository) {
						liveReleaseSHA = strings.TrimSpace(s.cfg.CommitSHA)
					}
				}
			}
		}
		respondJSON(w, 200, struct {
			*task.TaskDetailResponse
			GitHubConnection         map[string]any             `json:"github_connection"`
			PublicationConfiguration string                     `json:"publication_configuration"`
			DeliveredArtifacts       []map[string]string        `json:"delivered_artifacts,omitempty"`
			SourceAttachments        []taskAgentInputAttachment `json:"source_attachments,omitempty"`
			// The running server's own release identity, so a bound worker
			// can prove which release is live without Owner credentials or
			// guessing from its checkout HEAD.
			LiveReleaseCommitSHA string `json:"live_release_commit_sha,omitempty"`
		}{&view, s.boundTaskGitHubConnection(r.Context(), latest), s.publicationConfigurationForTask(r.Context(), latest), s.taskDeliveredContext(r.Context(), latest), sourceAttachments, liveReleaseSHA})
		return
	}
	var report struct {
		task.AgentReport
		Artifacts []string `json:"artifacts,omitempty"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64000))
	decoder.DisallowUnknownFields()
	if e = decoder.Decode(&report); e != nil {
		respondJSONError(w, 400, "Invalid report. Human instructions, assignment and approval are read-only for agents.")
		return
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		respondJSONError(w, 400, "Send one JSON report per request")
		return
	}
	var artifacts []preparedTaskArtifact
	artifactOwner := ""
	if len(report.Artifacts) > 0 {
		if report.State != "done" && report.State != "review" && report.State != "blocked" {
			respondJSONError(w, 400, "Attach files to a final review, blocked or done report")
			return
		}
		artifactOwner, e = s.taskArtifactOwner(r.Context(), latest)
		if e != nil {
			respondJSONError(w, 409, e.Error())
			return
		}
		artifactRoot, closeRoot := g.ArtifactRoot, func() {}
		for _, path := range report.Artifacts {
			if !strings.HasPrefix(path, "session:") {
				artifactRoot, closeRoot, e = s.taskExecutionRoot(r.Context(), g, latest)
				if e != nil {
					respondJSONError(w, 409, e.Error())
					return
				}
				break
			}
		}
		defer closeRoot()
		artifacts, e = readTaskArtifacts(artifactRoot, g.TaskID, g.AttemptID, report.Artifacts, g.EvidenceRoot)
		if e != nil {
			respondJSONError(w, 400, e.Error())
			return
		}
	}
	if r.Context().Err() != nil {
		return // No accepted write to finish after an already disconnected request.
	}
	// Once the scoped report and its files are decoded, give persistence a
	// bounded completion window independent of the client's connection. This
	// grants no execution time and never bypasses the active-attempt checks.
	reportCtx, cancelReport := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancelReport()
	saveReport := s.taskSvc.ReportAgent
	if len(artifacts) > 0 {
		saveReport = s.taskSvc.StageAgentReport
	}
	updated, e := saveReport(reportCtx, g.TaskID, g.AttemptID, g.AgentID, report.AgentReport)
	if e != nil {
		code := 500
		if errors.Is(e, task.ErrInvalidTaskInput) {
			code = 400
		}
		if errors.Is(e, task.ErrAttemptFinal) || errors.Is(e, task.ErrRequestConflict) {
			code = 409
		}
		respondJSONError(w, code, e.Error())
		return
	}
	if e = s.publishTaskArtifacts(reportCtx, latest, artifactOwner, artifacts); e != nil {
		log.Printf("[task-agent] publishTaskArtifacts failed task=%s attempt=%s err=%v", g.TaskID, g.AttemptID, e)
		if errors.Is(e, errArtifactDeliveryConflict) {
			respondJSONError(w, http.StatusConflict, "A different file delivery already exists for this attempt; omit already-delivered artifacts or inspect the current task before retrying.")
			return
		}
		respondJSONError(w, http.StatusServiceUnavailable, "The result checkpoint is saved, but file delivery was not confirmed. Retry the same report before exiting.")
		return
	}
	if len(artifacts) > 0 {
		updated, e = s.taskSvc.ReportAgent(reportCtx, g.TaskID, g.AttemptID, g.AgentID, report.AgentReport)
		if e != nil {
			code := http.StatusServiceUnavailable
			if errors.Is(e, task.ErrAttemptFinal) || errors.Is(e, task.ErrRequestConflict) {
				code = http.StatusConflict
			}
			respondJSONError(w, code, "Files were delivered, but the final report was not confirmed. Inspect the current task before retrying the same report.")
			return
		}
	}
	if report.State == "" {
		report.State = "progress"
	}
	workflow := "Result is reconciled after process exit"
	if report.State == "progress" {
		workflow = "Checkpoint saved. Continue the approved task. Submit an explicit review, blocked or done state with summary and completion evidence for the final result."
	}
	// A write receipt confirms identity and state, not a second copy of the
	// approved instructions and evidence. Workers can explicitly GET the task
	// when they need its canonical context again.
	respondJSON(w, 200, map[string]any{
		"task":       map[string]any{"id": updated.ID, "status": updated.Status, "updated_at": updated.UpdatedAt},
		"attempt_id": g.AttemptID, "report_state": report.State, "workflow": workflow,
	})
	if updated != nil {
		if updated.SourceRoomID != "" {
			s.publishInbox(updated.SourceRoomID)
		}
		if s.taskSvc != nil {
			if launch, err := s.taskSvc.LatestLaunch(context.Background(), g.TaskID); err == nil && launch != nil && launch.RoomID != "" && launch.RoomID != updated.SourceRoomID {
				s.publishInbox(launch.RoomID)
			}
		}
	}
	cleanTitle := ""
	if updated != nil {
		cleanTitle = strings.TrimSpace(updated.Title)
	}
	isDedicatedTerminal := task.IsDedicatedTerminalTitle(cleanTitle)
	if !isDedicatedTerminal && (report.State == "review" || report.State == "blocked" || report.State == "done") {
		// A report is a claim, not acceptance. Publication must not race the
		// runner's process-exit, repository verification and deployment gates.
		// Return the tool response before closing its parent PTY. Never stop a later
		// attempt or convert an independently failed process into successful work.
		acceptedAt := time.Now()
		time.AfterFunc(2*time.Second, func() {
			latest, err := s.taskSvc.GetTaskDetail(context.Background(), g.TaskID)
			if err != nil {
				return
			}
			for _, a := range latest.Activities {
				if a.AttemptID != nil && *a.AttemptID == g.AttemptID && a.ActivityType == "agent_report" && a.CreatedAt.After(acceptedAt) {
					return
				}
			}
			if s.terminalManager != nil {
				s.terminalManager.FinishReportedSession(g.TaskID, g.AttemptID, acceptedAt)
			}
		})
	}

}

func (s *Server) taskAgentGrantEffectiveID(g taskAgentGrant) string {
	if norm := mcp.NormalizeSkillAgentID(g.AgentID); norm != "" {
		return norm
	}
	return "agent_cuan"
}

// handleTaskAgentBoundaryEvent records a structured capability boundary hit
// emitted by a bound task session's tool dispatcher.
// Route: POST /api/v1/task-agent/{id}/events/boundary
func (s *Server) handleTaskAgentBoundaryEvent(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskSvc == nil || s.taskSvc.Store() == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var ev task.PlatformBoundaryEvent
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ev); err != nil || !ev.Valid() {
		respondJSONError(w, http.StatusBadRequest, "invalid boundary event")
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "could not encode boundary event")
		return
	}
	attemptRef := g.AttemptID
	if err := s.taskSvc.Store().CreateActivity(r.Context(), &task.TaskActivity{
		ID:           taskActivityID("platform-boundary", g.TaskID, g.AttemptID, ev.Code+":"+ev.Tool),
		TaskID:       g.TaskID,
		AttemptID:    &attemptRef,
		ActivityType: task.ActivityPlatformBoundaryDenied,
		Author:       "mcp-boundary",
		Message:      string(raw),
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		log.Printf("[task-agent] task=%s attempt=%s record boundary event failed: %v", g.TaskID, g.AttemptID, err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTaskAgentRemoteMCPTools lists external remote MCP tools permitted for the task grant's agent.
// Route: GET /api/v1/task-agent/{id}/mcp/remote-tools
func (s *Server) handleTaskAgentRemoteMCPTools(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	discovery := s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject(s.taskAgentGrantEffectiveID(g), detail.ProjectID)
	if s.projectSvc != nil {
		if p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID); projectErr == nil && p != nil {
			modes := project.SettingsFromMetadata(p.Metadata).ResourceAccessModes
			filtered := discovery.Tools[:0]
			for _, tool := range discovery.Tools {
				mode, configured := remoteToolConfiguredAccessMode(modes, tool)
				if !configured || mode == "auto" {
					filtered = append(filtered, tool)
				}
			}
			discovery.Tools = filtered
		}
	}
	respondJSON(w, http.StatusOK, discovery)
}

func (s *Server) handleTaskAgentRemoteMCPContext(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	kind := mcp.RemoteMCPContextKind(r.URL.Query().Get("kind"))
	if !kind.Valid() {
		respondJSONError(w, http.StatusBadRequest, "invalid MCP context kind")
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	context := s.MCPRegistry().ListRemoteMCPContextForAgentInProject(r.Context(), s.taskAgentGrantEffectiveID(g), detail.ProjectID, kind)
	respondJSON(w, http.StatusOK, context)
}

func (s *Server) handleTaskAgentRemoteMCPResourceRead(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		URI string `json:"uri"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	result, err := s.MCPRegistry().ReadRemoteMCPResourceForAgentInProject(r.Context(), s.taskAgentGrantEffectiveID(g), detail.ProjectID, req.URI)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, result)
}

func (s *Server) handleTaskAgentRemoteMCPPromptGet(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	result, err := s.MCPRegistry().GetRemoteMCPPromptForAgentInProject(r.Context(), s.taskAgentGrantEffectiveID(g), detail.ProjectID, req.Name, req.Arguments)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, result)
}

// handleTaskAgentRemoteMCPToolCall executes a remote MCP tool permitted for the task grant's agent.
// Route: POST /api/v1/task-agent/{id}/mcp/remote-tools/call
func (s *Server) handleTaskAgentRemoteMCPToolCall(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		Name           string         `json:"name"`
		Arguments      map[string]any `json:"arguments"`
		RequestState   string         `json:"request_state,omitempty"`
		InputResponses map[string]any `json:"input_responses,omitempty"`
		InvocationID   string         `json:"invocation_id,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if isTaskResourceBrokerCall(r.Context()) {
		req.Arguments = applyTaskResourceSecretLeases(r.Context(), req.Arguments)
	}
	toolName := strings.TrimSpace(req.Name)
	if toolName == "" {
		respondJSONError(w, http.StatusBadRequest, "tool name is required")
		return
	}
	if len(req.InputResponses) > 0 || (strings.TrimSpace(req.RequestState) != "" && !strings.HasPrefix(req.RequestState, "mcp-task:")) {
		respondJSONError(w, http.StatusForbidden, "Provider form responses must be submitted through the Owner-reviewed Inbox form")
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	invocationID := strings.TrimSpace(req.InvocationID)
	if invocationID == "" {
		respondJSONError(w, http.StatusBadRequest, "task-agent MCP call is missing its invocation ID")
		return
	}
	agentID := s.taskAgentGrantEffectiveID(g)
	projectID := detail.ProjectID
	s.syncMCPRegistryState(r.Context())
	mode, policyConfigured := s.remoteMCPAccessPolicy(r.Context(), projectID, agentID, toolName)
	if policyConfigured && (mode == "approval" || mode == "pull" && !isTaskResourceBrokerCall(r.Context())) {
		resourceAudit(g.TaskID, projectID, "invoke", "tool", "", "approval_required")
		if mode == "approval" {
			respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
		} else {
			respondJSONError(w, http.StatusForbidden, "resource must be invoked through the task resource broker")
		}
		return
	}
	if err := s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(agentID, projectID, toolName); err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	argumentsHash, err := taskAgentMCPArgumentsHash(agentID, projectID, toolName, req.Arguments)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, "MCP tool arguments are invalid")
		return
	}
	digest := sha256.Sum256([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
	// Reserve the invocation before dialing the provider. An ambiguous
	// disconnect must not cause a second execution of the same external action.
	s.taskAgentMCPCheckpointMu.Lock()
	checkpoint, findErr := s.findTaskAgentMCPCheckpoint(digest, g, agentID, projectID, toolName, invocationID, req.Arguments)
	if findErr == nil && checkpoint == nil {
		starting := taskAgentMCPCheckpoint{
			TaskID: g.TaskID, AttemptID: g.AttemptID, AgentID: agentID,
			ProjectID: projectID, ToolName: toolName, ArgumentsHash: argumentsHash,
			InvocationID: invocationID, RequestState: "task-agent-mcp-call:starting", Started: true,
		}
		findErr = s.writeTaskAgentMCPCheckpointLocked(digest, starting)
	}
	s.taskAgentMCPCheckpointMu.Unlock()
	if findErr != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Saved MCP task state is unavailable; the external action was not repeated")
		return
	}
	if checkpoint != nil {
		if req.RequestState != "" && req.RequestState != checkpoint.Checkpoint.RequestState {
			respondJSONError(w, http.StatusConflict, "MCP task continuation does not match the saved task-agent call")
			return
		}
		if checkpoint.Checkpoint.Complete && checkpoint.Checkpoint.Response != nil && checkpoint.Exact {
			respondJSON(w, http.StatusOK, checkpoint.Checkpoint.Response)
			return
		}
		if checkpoint.Checkpoint.Started {
			respondJSONError(w, http.StatusConflict, "The previous MCP action may have reached its provider. Cuan will not repeat it until its outcome is checked.")
			return
		}
		if checkpoint.Checkpoint.Response != nil && checkpoint.Checkpoint.Response.ResultType == "input_required" {
			respondJSONError(w, http.StatusForbidden, "This MCP action needs Owner confirmation in the Inbox form")
			return
		}
		if !strings.HasPrefix(checkpoint.Checkpoint.RequestState, "mcp-task:") {
			respondJSONError(w, http.StatusConflict, "The saved MCP action cannot be resumed automatically; check its provider outcome")
			return
		}
		req.RequestState = checkpoint.Checkpoint.RequestState
		req.InvocationID = checkpoint.Checkpoint.InvocationID
	} else if req.RequestState != "" {
		respondJSONError(w, http.StatusConflict, "MCP task continuation is not bound to this task attempt")
		return
	}
	ctx := mcp.WithFormElicitation(r.Context(), false)
	ctx = mcp.WithTaskCheckpoint(ctx, func(_ context.Context, update mcp.TaskCheckpoint) error {
		checkpoint := taskAgentMCPCheckpointFromUpdate(g, agentID, projectID, toolName, argumentsHash, req.InvocationID, update)
		return s.writeTaskAgentMCPCheckpoint(digest, checkpoint)
	})
	ctx = mcp.WithTaskCancellationCheck(ctx, func(context.Context) bool {
		checkCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		current, checkErr := s.taskSvc.GetTaskDetail(checkCtx, g.TaskID)
		return checkErr == nil && (current.LatestAttempt == nil || current.LatestAttempt.ID != g.AttemptID || current.LatestAttempt.Status != task.AttemptStatusRunning || current.LatestAttempt.CancelRequested)
	})
	resp, err := s.MCPRegistry().ExecuteRemoteMCPToolWithInputForAgentInProject(ctx, agentID, projectID, toolName, req.Arguments, req.RequestState, nil)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	if resp != nil {
		checkpoint := taskAgentMCPCheckpointFromUpdate(g, agentID, projectID, toolName, argumentsHash, req.InvocationID, mcp.TaskCheckpoint{RequestState: resp.RequestState, Response: resp})
		if err := s.writeTaskAgentMCPCheckpoint(digest, checkpoint); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "The provider action returned but its result could not be saved; Cuan will not repeat it")
			return
		}
	}
	respondJSON(w, http.StatusOK, resp)
}

func (s *Server) resolveTaskAgentOwner(ctx context.Context, latest *task.TaskDetailResponse) (string, error) {
	owner, err := s.taskArtifactOwner(ctx, latest)
	if err != nil && latest != nil && latest.SourceRoomID == "" && s.authSvc != nil {
		owner, err = s.authSvc.OwnerID(ctx)
	}
	return owner, err
}

// handleTaskAgentGitHubRepositoryInspect inspects only this task's bound
// project repository (or candidate repository name under the Owner's saved
// GitHub connection when unbound) without exposing tokens.
func (s *Server) handleTaskAgentGitHubRepositoryInspect(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if s.projectSvc == nil || latest.ProjectID == "" || latest.ProjectID == "default" {
		respondJSONError(w, 409, "A named project is required before inspecting a GitHub repository.")
		return
	}
	p, err := s.projectSvc.Get(r.Context(), latest.ProjectID)
	if err != nil || p == nil {
		respondJSONError(w, 404, "Task project could not be found.")
		return
	}
	requestedName := strings.TrimSpace(r.URL.Query().Get("name"))
	if requestedName != "" && !git.IsValidGitHubRepoName(requestedName) {
		respondJSONError(w, 400, "Enter a valid single GitHub repository name.")
		return
	}
	ownerID, err := s.resolveTaskAgentOwner(r.Context(), latest)
	if err != nil || ownerID == "" {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	var repoOwner, repoName string
	connected := strings.TrimSpace(p.RepoURL) != ""
	if connected {
		var pErr error
		repoOwner, repoName, pErr = git.ParseGitHubURL(p.RepoURL)
		if pErr != nil {
			respondJSONError(w, 409, "This project is not connected to a GitHub repository.")
			return
		}
		if requestedName != "" && !strings.EqualFold(requestedName, repoName) {
			respondJSONError(w, 403, "Bound repository inspection is limited to this project's connected repository.")
			return
		}
	} else {
		repoName = requestedName
		if repoName == "" {
			repoName = strings.TrimSpace(p.Name)
		}
	}
	inspected, account, status, err := s.inspectGitHubRepoFromSavedConnection(r.Context(), ownerID, repoOwner, repoName, p.DefaultBranch)
	if err != nil {
		if status == http.StatusConflict && errors.Is(err, errGitHubNotConnected) {
			if rErr := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, false); rErr != nil {
				log.Printf("[task-agent] record github prereq(false) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, rErr)
			}
			respondJSON(w, 409, map[string]any{"error": err.Error(), "code": "github_connection_required", "connect_url": "/settings/integrations/github?return_to=" + taskWebPath(latest.ProjectID, g.TaskID)})
			return
		}
		respondJSONError(w, status, err.Error())
		return
	}
	if err := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, true); err != nil {
		log.Printf("[task-agent] record github prereq(true) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, err)
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"project_id":      p.ID,
		"connected":       connected,
		"repo_url":        p.RepoURL,
		"clone_status":    p.CloneStatus,
		"github_login":    account.Login,
		"exists":          inspected.Exists,
		"empty":           inspected.Empty,
		"private":         inspected.Private,
		"full_name":       inspected.FullName,
		"html_url":        inspected.HTMLURL,
		"default_branch":  inspected.DefaultBranch,
		"visibility":      inspected.Visibility,
		"language":        inspected.Language,
		"size":            inspected.Size,
		"created_at":      inspected.CreatedAt,
		"remote_ref":      inspected.RemoteRef,
		"remote_head_sha": inspected.RemoteHeadSHA,
	})
}

// handleTaskAgentGitHubRepositoryMetadata reads only public repository facts
// through the Owner's connection, and only for an explicitly read-only task.
func (s *Server) handleTaskAgentGitHubRepositoryMetadata(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	owner, repo := strings.TrimSpace(chi.URLParam(r, "owner")), strings.TrimSpace(chi.URLParam(r, "repo"))
	if !git.IsValidGitHubRepoName(owner) || !git.IsValidGitHubRepoName(repo) || strings.Contains(owner, "..") || strings.Contains(repo, "..") {
		respondJSONError(w, http.StatusBadRequest, "Invalid GitHub owner or repository name.")
		return
	}
	ownerID, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, http.StatusConflict, "This task has no owner GitHub connection scope.")
		return
	}
	_, token, client, status, err := s.loadSavedGitHubConnection(ownerID)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	repoInfo, err := client.GetRepository(r.Context(), owner, repo, token)
	if err != nil {
		status := mapGitHubRepoHTTPStatus(err)
		respondJSONError(w, status, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"full_name": repoInfo.FullName, "default_branch": repoInfo.DefaultBranch,
		"private": repoInfo.Private, "visibility": repoInfo.Visibility,
		"language": repoInfo.Language, "size": repoInfo.Size, "created_at": repoInfo.CreatedAt,
		"scope": "task_read_only",
	})
}

const taskAgentArchiveTimeout = 10 * time.Minute

func isTaskAgentArchiveRequest(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 8 {
		return false
	}
	return parts[0] == "api" && parts[1] == "v1" && parts[2] == "task-agent" && parts[3] != "" &&
		parts[4] == "github" && parts[5] == "archive" && parts[6] != "" && parts[7] != ""
}

// handleTaskAgentGitHubArchive streams a private GitHub repository archive
// through the Owner's saved connection for any authenticated task session
// (read-only operation, never exposes the GitHub token).
func (s *Server) handleTaskAgentGitHubArchive(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	owner, repo := strings.TrimSpace(chi.URLParam(r, "owner")), strings.TrimSuffix(strings.TrimSpace(chi.URLParam(r, "repo")), ".git")
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if format == "" {
		format = "tarball"
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if !git.IsValidGitHubRepoName(owner) || !git.IsValidGitHubRepoName(repo) || (format != "tarball" && format != "zipball") || len(ref) > 255 {
		respondJSONError(w, http.StatusBadRequest, "Invalid GitHub repository archive request.")
		return
	}
	ownerID, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, http.StatusConflict, "This task has no owner GitHub connection scope.")
		return
	}
	_, token, _, status, err := s.loadSavedGitHubConnection(ownerID)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	client := git.NewArchiveClient()
	client.SetAPIBaseURL(githubAPIBase)
	ctx, cancel := context.WithTimeout(r.Context(), taskAgentArchiveTimeout)
	defer cancel()
	archive, err := client.OpenRepositoryArchive(ctx, owner, repo, format, ref, token)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, git.ErrRepoInvalid) {
			status = http.StatusBadRequest
		} else if errors.Is(err, git.ErrAccessDenied) {
			status = http.StatusForbidden
		} else if errors.Is(err, git.ErrRepoNotFound) {
			status = http.StatusNotFound
		}
		respondJSONError(w, status, err.Error())
		return
	}
	defer archive.Body.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(taskAgentArchiveTimeout))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s-%s.%s", owner, repo, map[string]string{"tarball": "tar.gz", "zipball": "zip"}[format]))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, archive.Body)
}

// handleTaskAgentGitHubRepositoryCreate creates a repository under the Owner's
// saved GitHub connection and connects it to this task's currently unbound
// project when the task's publication policy allows pushing.
func (s *Server) handleTaskAgentGitHubRepositoryCreate(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	limits, policyErr := s.taskSvc.AttemptPublicationPolicy(r.Context(), g.TaskID, g.AttemptID)
	if policyErr != nil {
		respondJSONError(w, 503, "Task publication limits are unavailable")
		return
	}
	if limits.DenyPush || limits.ReadOnlyRepository {
		respondJSONError(w, 403, "This task scope forbids creating or pushing repositories.")
		return
	}
	if s.projectSvc == nil || latest.ProjectID == "" || latest.ProjectID == "default" {
		respondJSONError(w, 409, "A named project is required before connecting a GitHub repository.")
		return
	}
	var request struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Private     *bool  `json:"private"`
	}
	if r.Body != nil {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
			respondJSONError(w, 400, "Enter valid repository details (name, description, private).")
			return
		}
	}
	p, err := s.projectSvc.Get(r.Context(), latest.ProjectID)
	if err != nil || p == nil {
		respondJSONError(w, 404, "Task project could not be found.")
		return
	}
	if existing := strings.TrimSpace(p.RepoURL); existing != "" {
		respondJSONError(w, 409, "This project is already connected to "+existing)
		return
	}
	repoName := strings.TrimSpace(request.Name)
	if repoName == "" {
		repoName = strings.TrimSpace(p.Name)
	}
	isPrivate := true
	if request.Private != nil {
		isPrivate = *request.Private
	}
	owner, err := s.resolveTaskAgentOwner(r.Context(), latest)
	if err != nil || owner == "" {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	repo, status, err := s.createGitHubRepoFromSavedConnection(r.Context(), owner, repoName, request.Description, isPrivate, false, true)
	if err != nil {
		if status == http.StatusConflict && errors.Is(err, errGitHubNotConnected) {
			if rErr := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, false); rErr != nil {
				log.Printf("[task-agent] record github prereq(false) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, rErr)
			}
			respondJSON(w, 409, map[string]any{"error": err.Error(), "code": "github_connection_required", "connect_url": "/settings/integrations/github?return_to=" + taskWebPath(latest.ProjectID, g.TaskID)})
			return
		}
		respondJSONError(w, status, err.Error())
		return
	}
	updated, err := s.projectSvc.ConnectEmptyRepository(r.Context(), latest.ProjectID, repo.HTMLURL, repo.DefaultBranch)
	if err != nil {
		respondJSONError(w, 409, err.Error())
		return
	}
	if err := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, true); err != nil {
		log.Printf("[task-agent] record github prereq(true) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, err)
	}
	respondJSON(w, 201, map[string]any{"repository": repo, "project_id": updated.ID, "repo_url": updated.RepoURL, "default_branch": updated.DefaultBranch})
}

// seedRemoteBundleWorkspace creates a clean local task workspace cloned from the
// project's repository so remote runners (e.g. instabox) can publish an
// incremental git bundle even on a task's very first attempt.
func (s *Server) seedRemoteBundleWorkspace(ctx context.Context, taskID, projectID string) (*os.Root, error) {
	if s.projectSvc == nil || s.cfg.WorkspacesDir == "" {
		return nil, errors.New("workspaces directory or project service unavailable")
	}
	if taskID == "" || strings.ContainsAny(taskID, "/\\") || taskID == "." || taskID == ".." {
		return nil, errors.New("invalid task id")
	}
	p, err := s.projectSvc.Get(ctx, projectID)
	if err != nil || p == nil || strings.TrimSpace(p.LocalPath) == "" {
		return nil, errors.New("project local repository is unavailable")
	}
	base, err := filepath.EvalSymlinks(s.cfg.WorkspacesDir)
	if err != nil {
		if mkErr := os.MkdirAll(s.cfg.WorkspacesDir, 0o755); mkErr != nil {
			return nil, fmt.Errorf("create workspaces dir: %w", mkErr)
		}
		base, err = filepath.EvalSymlinks(s.cfg.WorkspacesDir)
		if err != nil {
			return nil, err
		}
	}
	dest := filepath.Join(base, taskID)
	if info, statErr := os.Lstat(dest); statErr == nil && info.IsDir() {
		return os.OpenRoot(dest)
	}
	cmd := exec.CommandContext(ctx, "git", "clone", "--shared", "--no-tags", p.LocalPath, dest)
	if out, cloneErr := cmd.CombinedOutput(); cloneErr != nil {
		_ = os.RemoveAll(dest)
		return nil, fmt.Errorf("seed clone failed: %s (%w)", strings.TrimSpace(string(out)), cloneErr)
	}
	return os.OpenRoot(dest)
}
