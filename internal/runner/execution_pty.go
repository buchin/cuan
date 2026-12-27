package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/buchin/cuan/internal/taskprocess"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func ptyReportTiming(timeout time.Duration) (time.Duration, time.Duration) {
	poll, drain := 2*time.Second, 1500*time.Millisecond
	if timeout <= 0 {
		return poll, drain
	}
	if budget := timeout / 8; budget < poll {
		poll = budget
	}
	if budget := timeout / 4; budget < drain {
		drain = budget
	}
	if poll < 10*time.Millisecond {
		poll = 10 * time.Millisecond
	}
	if drain < 10*time.Millisecond {
		drain = 10 * time.Millisecond
	}
	return poll, drain
}

// postReportIdleThreshold bounds output silence after the agent has filed a
// durable progress checkpoint for the attempt. Production evidence: brains
// repeatedly end their turn at the PTY composer right after a checkpoint
// report — the work is saved, the process is alive, and nothing will ever
// arrive — yet the watchdog waited out the full progress-idle timeout
// (7m by default) before stopping the attempt so its saved progress could
// resume. Two flat minutes is far longer than any composer redraw, so a
// parked agent with a checkpoint on record and no active command descendant
// is done, not slow: stop it as STALLED and let the existing resume machinery
// continue. When an active I/O/network command descendant is running (e.g.
// ssh, certbot, mysqldump, curl — even at 0 CPU), effectiveIdleTimeout keeps
// the full progress-idle budget instead of cutting it off early.
const postReportIdleThreshold = 2 * time.Minute

// effectiveIdleTimeout picks the silence budget for one watchdog tick. Only
// a never-shorter configured budget is shortened, and only once a progress
// checkpoint is durably recorded with no active I/O/network command running.
func effectiveIdleTimeout(idle time.Duration, progressReported bool, activeCommand bool) time.Duration {
	if progressReported && !activeCommand && postReportIdleThreshold < idle {
		return postReportIdleThreshold
	}
	return idle
}

// childCPUCredit decides whether descendant CPU consumption since the last
// credit proves a silent agent is working rather than merely alive. The bar
// is the project verifier watchdog's projectVerifierCPUProgressTicks (0.1s
// of CPU at USER_HZ=100): a compiling or testing descendant passes it within
// one check window, while a hung agent whose provider helper retries on a
// timer accumulates single ticks that must not refresh the stall clock
// forever. Production evidence: a verification attempt stayed silent for
// 26 minutes because every 15s sample showed a >0 tick increase. Uncredited
// ticks carry over, so slow-but-real CPU work still earns credit eventually;
// a decreasing total means the process tree churned and re-anchors the
// baseline. The returned value is the next baseline.
func childCPUCredit(prev, cur uint64, count int) (bool, uint64) {
	if count <= 0 {
		return false, prev
	}
	if cur < prev {
		return false, cur
	}
	if cur >= prev+projectVerifierCPUProgressTicks {
		return true, cur
	}
	return false, prev
}

// cpuSilenceCeiling bounds how long descendant CPU consumption alone may
// keep an attempt alive without any work output. CPU credit answers "is
// something computing?", not "is it progressing?": production attempt
// att_1f233d94261f7bc3b84ddf3faef03318 stayed silent for 81 minutes while
// descendant CPU earned credit on every sample, and att_9e0af180 sat silent
// for 21 minutes before stopping. Two idle budgets of silent-but-busy grace
// (14m at the 7m default) gives legitimate builds ample headroom while cutting
// wasted quota on stalled attempts sooner.
func cpuSilenceCeiling(idle time.Duration) time.Duration {
	if idle <= 0 {
		return 0
	}
	return 2 * idle
}

// idleWatchdogPollInterval aligns both PTY and CLI idle watchdogs with short
// test budgets while capping production polling at five seconds.
func idleWatchdogPollInterval(idle time.Duration) time.Duration {
	if idle <= 0 {
		return 5 * time.Second
	}
	poll := min(idle/4, 5*time.Second)
	if poll < 25*time.Millisecond {
		poll = 25 * time.Millisecond
	}
	return poll
}

// stallRouteCooldownDuration benches a route after a zero-output stall: the
// attempt burned a full silence ceiling (21m at the default idle budget)
// without the provider producing one line of work, so relaunching the same
// route seconds later only buys the same hang. Fifteen minutes matches the
// launch queue's existing cap on capacity delays and frees the lane for
// other queued work in the meantime. A stall after real output records no
// cooldown — that hang says nothing about the route.
const stallRouteCooldownDuration = 15 * time.Minute

// executeWithBrains spawns agy inside a native pseudo-terminal (creack/pty) and binds
// Unix domain sockets for decoupled streaming to cuan-server.
// Finish one process before switching brains. Resume the same task and workspace;
// AGY retries may also continue the native conversation scoped to that workspace
// and account profile. Reconcile partial effects before repeating external work.
func mergeTaskProfileEnvironment(env map[string]string, profile []string, phpBin string) map[string]string {
	child := make(map[string]string, len(env)+len(profile))
	for key, value := range env {
		child[key] = value
	}
	for _, item := range profile {
		if key, value, ok := strings.Cut(item, "="); ok {
			child[key] = value
		}
	}
	// Profile setup owns the base PATH. Apply the task toolchain after
	// the profile merge so every provider route keeps the runtime.
	if phpBin != "" {
		child["PATH"] = managedPHPPath(phpBin, child["PATH"])
	}
	return child
}

func (r *Runner) executeWithBrains(ctx context.Context, claim ClaimTaskResponse, t *task.Task, att *task.TaskAttempt, prompt, workingDir string, env map[string]string, timeout time.Duration, count *int64) (*agent.ExecutionResult, error) {
	if strings.HasPrefix(t.Title, "Terminal ·") && timeout < 24*time.Hour {
		timeout = 24 * time.Hour
	}
	if claim.OwnerID == "" {
		return r.executeWithPTY(ctx, claim, t, att, prompt, workingDir, env, timeout, count)
	}
	routed, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r.mu.Lock()
	if act := r.activeAttempts[att.ID]; act != nil {
		act.cancel = cancel
	}
	r.mu.Unlock()
	tried := map[string]bool{}
	// assignedDone retires the pinned lease for this attempt once the assigned
	// route is exhausted (capacity refusal, zero-output stall or quota) and
	// its account opted into failover. failoverOnly then restricts any
	// continuation lease to accounts the owner allowed as backups, so a
	// pinned task never silently borrows an arbitrary provider's brain —
	// production pinned tasks (agent_cuan on @pin5, cooling to Dec 13 with
	// healthy CommandCode/Dahono brains idle) sat queued for days because
	// this path never read AllowFailover at all.
	assignedDone := false
	failoverOnly := false
	sawQuota := false
	var lastRouteResult *agent.ExecutionResult
	var lastSetupErr error
	for len(tried) < 16 && routed.Err() == nil {
		// Honour the task's assigned brain. Leasing "any healthy brain" made a
		// task assigned to a CommandCode agent run on an unrelated provider's
		// brain, which cannot satisfy that agent's own runtime contract.
		var home string
		var brain *agent.ProviderAccount
		var release func()
		var err error
		if claim.AssignedAccountID != "" && !assignedDone {
			home, brain, release, err = agent.LeaseSpecificBrain(claim.OwnerID, claim.AssignedAccountID)
			if brain == nil {
				if assigned, gerr := agent.GetProviderAccount(claim.OwnerID, claim.AssignedAccountID); gerr == nil && assigned != nil {
					if assigned.AllowFailover {
						// The assigned account itself consented to backup
						// brains. Retire its route for this attempt and
						// continue the same saved work below on an allowed
						// healthy backup — named on the task terminal, never
						// a silent provider switch.
						tried[agent.BrainRouteKey(assigned.ID, assigned.ExecutionModelID())] = true
						assignedDone = true
						failoverOnly = true
						r.streamLogLine(routed, att.ID, "system", "The assigned AI brain is at capacity; continuing the same saved work on an allowed backup brain.")
					} else {
						// The assigned brain exists but is cooling down, busy
						// or unhealthy, and its account never opted into
						// failover. Waiting for it is the owner's routing
						// policy: silently running another provider's brain
						// would break the assigned agent's runtime contract.
						// Report capacity so the attempt completes without
						// work and the launch queue re-times the resume
						// against this brain's cooldown. Only a truly
						// missing account falls through to the healthy pool.
						if lastSetupErr != nil {
							return nil, lastSetupErr
						}
						if !sawQuota && lastRouteResult != nil {
							return lastRouteResult, nil
						}
						return &agent.ExecutionResult{Status: "QUOTA_LIMITED", ExitCode: 75, Error: agent.ErrBrainCapacity.Error()}, nil
					}
				}
			}
		}
		if brain == nil {
			if failoverOnly {
				home, brain, release, err = agent.LeaseHealthyBrainForTaskFailover(claim.OwnerID, tried, claim.RequiresVision)
			} else {
				home, brain, release, err = agent.LeaseHealthyBrainForTask(claim.OwnerID, tried, claim.RequiresVision)
			}
		}
		if err != nil {
			if lastSetupErr != nil {
				return nil, lastSetupErr
			}
			if !sawQuota && lastRouteResult != nil {
				return lastRouteResult, nil
			}
			return &agent.ExecutionResult{Status: "QUOTA_LIMITED", ExitCode: 75, Error: agent.ErrBrainCapacity.Error()}, nil
		}
		activeModel := brain.ExecutionModelID()
		tried[agent.BrainRouteKey(brain.ID, activeModel)] = true
		if brain.Provider == "agy" || brain.Provider == "antigravity" || (brain.Provider == "google" && !strings.HasPrefix(brain.ID, "byok_")) {
			_ = agent.PrepareAntigravitySettings(home, workingDir)
			_ = agent.EnsureAntigravityOnboarding(home)
		}
		childEnv := mergeTaskProfileEnvironment(env, agent.AntigravityProfileEnvironment(home), claim.managedPHPBin)
		childEnv["CUAN_BRAIN_MODEL"] = activeModel
		childEnv["CUAN_BRAIN_PROVIDER"] = brain.Provider
		if t != nil && strings.TrimSpace(t.AssignedAgent) != "" {
			childEnv["CUAN_AGENT_ID"] = strings.TrimSpace(t.AssignedAgent)
		}
		nextPrompt := prompt
		if len(tried) > 1 {
			nextPrompt = "Continue the SAME approved task after an AI capacity interruption. Inspect existing files, git state, saved task reports and external effects FIRST. Preserve completed work. Reconcile uncertain operations before deploying, messaging or other external writes without verification. Perform only unfinished original scope.\n\n" + prompt
			r.streamLogLine(routed, att.ID, "system", "Continuing saved work automatically with available AI capacity.")
		}
		// Name the route on the task terminal before it starts. A task that later
		// looks wrong cannot be diagnosed without knowing which brain ran it: an
		// interactive PTY brain and a print-mode harness behave completely
		// differently, and "agent 'agy'" in the start line is the runner adapter,
		// not the provider that did the work. Provider/account/model only.
		// Decide the path once: the label the owner reads and the path that actually
		// runs must never disagree. They did — a CommandCode brain took the PTY path
		// while the label still said "not an interactive terminal", because the
		// label used the older Antigravity-only predicate.
		harness, harnessInteractive := interactiveHarnessForBrain(brain, nextPrompt, workingDir)
		openCodeSessionID := ""
		commandCodeSessionID := ""
		providerName := strings.ToLower(strings.TrimSpace(brain.Provider))
		if harnessInteractive && (providerName == agent.ProviderOpenCode || providerName == agent.ProviderCommandCode) {
			if strings.TrimSpace(childEnv["HOME"]) == "" && strings.TrimSpace(home) != "" {
				childEnv["HOME"] = home
			}
			brainHome := strings.TrimSpace(childEnv["HOME"])
			if providerName == agent.ProviderOpenCode {
				// These names are runner-owned. A project environment must not be able
				// to redirect the plugin's checkpoint or claim another task session.
				delete(childEnv, "CUAN_OPENCODE_SESSION_FILE")
				delete(childEnv, "CUAN_OPENCODE_WORKSPACE")
				delete(childEnv, "CUAN_OPENCODE_ACCOUNT_ID")
				// The interactive TUI has no --model flag, so the generated brain
				// config is the only thing pinning provider, endpoint and model.
				prepareOpenCodeBrainEnv(brain, childEnv)
				brainHome = strings.TrimSpace(childEnv["HOME"])
				if brainHome != "" {
					_ = agent.EnsureHarnessMCPConfig(agent.HarnessOpenCode, brainHome, agent.ResolveCuanMCPBinary(), []string{"mcp"}, extractTaskMCPEnv(childEnv))
					if err := agent.EnsureOpenCodeTaskSessionPlugin(brainHome); err == nil {
						if checkpointPath, eligible := openCodeTaskSessionCheckpointPath(r.cfg.WorkspacesDir, claim, t, att, workingDir, childEnv, brain.ID); eligible {
							childEnv["CUAN_OPENCODE_SESSION_FILE"] = checkpointPath
							childEnv["CUAN_OPENCODE_WORKSPACE"] = workingDir
							childEnv["CUAN_OPENCODE_ACCOUNT_ID"] = brain.ID
							if shouldContinueTaskConversation(r.cfg.WorkspacesDir, claim, t, att, workingDir, childEnv) {
								if sessionID, found := readOpenCodeTaskSessionCheckpoint(checkpointPath, brain.ID, workingDir); found {
									openCodeSessionID = sessionID
									r.streamLogLine(routed, att.ID, "system", "Resuming the prior OpenCode session bound to this task and AI account; saved task context remains authoritative.")
								} else {
									r.streamLogLine(routed, att.ID, "system", "No matching OpenCode session was saved for this task and AI account; starting a new session with the complete saved task context.")
								}
							}
						}
					} else if shouldContinueTaskConversation(r.cfg.WorkspacesDir, claim, t, att, workingDir, childEnv) {
						r.streamLogLine(routed, att.ID, "system", "OpenCode session continuation is unavailable; starting a new session with the complete saved task context.")
					}
				}
			} else if brainHome != "" {
				// CommandCode's MCP config lives in the per-brain HOME. Install the
				// task server for the interactive PTY as well as the print-mode path.
				delete(childEnv, "CUAN_COMMANDCODE_SESSION_FILE")
				delete(childEnv, "CUAN_COMMANDCODE_WORKSPACE")
				delete(childEnv, "CUAN_COMMANDCODE_ACCOUNT_ID")
				if err := agent.EnsureHarnessMCPConfig(agent.HarnessCommandCode, brainHome, agent.ResolveCuanMCPBinary(), []string{"mcp"}, extractTaskMCPEnv(childEnv)); err != nil {
					r.streamLogLine(routed, att.ID, "system", "CommandCode Cuan MCP setup failed: "+err.Error())
				}
				if checkpointPath, eligible := commandCodeTaskSessionCheckpointPath(r.cfg.WorkspacesDir, claim, t, att, workingDir, childEnv, brain.ID); eligible {
					if err := agent.EnsureCommandCodeTaskSessionHook(brainHome); err == nil {
						childEnv["CUAN_COMMANDCODE_SESSION_FILE"] = checkpointPath
						childEnv["CUAN_COMMANDCODE_WORKSPACE"] = workingDir
						childEnv["CUAN_COMMANDCODE_ACCOUNT_ID"] = brain.ID
						if shouldContinueTaskConversation(r.cfg.WorkspacesDir, claim, t, att, workingDir, childEnv) {
							if sessionID, found := readCommandCodeTaskSessionCheckpoint(checkpointPath, brain.ID, workingDir); found {
								commandCodeSessionID = sessionID
								r.streamLogLine(routed, att.ID, "system", "Resuming the prior CommandCode session bound to this task and AI account; saved task context remains authoritative.")
							} else {
								r.streamLogLine(routed, att.ID, "system", "No matching CommandCode session was saved for this task and AI account; starting a new session with the complete saved task context.")
							}
						}
					} else if shouldContinueTaskConversation(r.cfg.WorkspacesDir, claim, t, att, workingDir, childEnv) {
						r.streamLogLine(routed, att.ID, "system", "CommandCode session continuation is unavailable; starting a new session with the complete saved task context.")
					}
				}
			}
		}
		if openCodeSessionID != "" || commandCodeSessionID != "" {
			harness, harnessInteractive = interactiveHarnessForBrain(brain, nextPrompt, workingDir, interactiveHarnessOptions{
				openCodeSessionID:    openCodeSessionID,
				commandCodeSessionID: commandCodeSessionID,
			})
		}
		routeLabel, interactive := describeBrainRoute(brain, activeModel)
		interactive = interactive || harnessInteractive
		// One line of routing fact. Whether this attempt was gated on reading
		// images decides which brains were even candidates, and that used to be
		// invisible: a task that mentions a screenshot got a text brain and nobody
		// could tell whether the gate fired or the rotation simply picked it.
		visionGate := "images not required"
		if claim.RequiresVision {
			visionGate = "images required"
		}
		r.streamLogLine(routed, att.ID, "system", fmt.Sprintf("Routing: %s; brain %s reads images: %v.", visionGate, strings.TrimSpace(brain.ID), agent.ModelReadsImages(brain.Provider, activeModel)))
		if routeLabel != "" {
			mode := "streaming logs; not an interactive terminal"
			if interactive {
				mode = "interactive terminal"
			}
			r.streamLogLine(routed, att.ID, "system", fmt.Sprintf("AI route: %s (%s).", routeLabel, mode))
		}
		beforeFP, beforeFPErr := repositoryFingerprint(routed, workingDir)
		brainStarted := time.Now()
		result, runErr := func() (*agent.ExecutionResult, error) {
			defer release()
			if harness.Codex {
				key, endpoint, err := prepareCodexTaskEnv(brain, childEnv)
				if err != nil {
					return nil, err
				}
				if key != "" {
					childEnv["OPENAI_API_KEY"] = key
					harness.Args = append(harness.Args, agent.CodexResponsesArgs(endpoint)...)
				}
			}
			if harnessInteractive {
				return r.executeHarnessInPTY(routed, claim, t, att, nextPrompt, workingDir, childEnv, timeout, count, harness)
			}
			if brain.Provider == "agy" || brain.Provider == "antigravity" || (brain.Provider == "google" && !strings.HasPrefix(brain.ID, "byok_")) {
				return r.executeWithPTY(routed, claim, t, att, nextPrompt, workingDir, childEnv, timeout, count)
			}
			return r.executeBrainTask(routed, brain, claim, t, att, nextPrompt, workingDir, childEnv, timeout, count)
		}()
		if setupErr, accountWide := classifyRouteLaunchSetupError(runErr); setupErr && routed.Err() == nil {
			lastSetupErr = runErr
			_ = agent.RecordProviderRouteStall(claim.OwnerID, brain.ID, activeModel, stallRouteCooldownDuration)
			if accountWide {
				tried[brain.ID] = true
			}
			r.streamLogLine(routed, att.ID, "system", fmt.Sprintf("The AI route could not start (%v); cooling it down before trying available capacity.", runErr))
			if claim.AssignedAccountID != "" && claim.AssignedAccountID == brain.ID {
				if brain.AllowFailover {
					assignedDone = true
					failoverOnly = true
					continue
				}
				return result, runErr
			}
			continue
		}
		if runErr != nil || result == nil || routed.Err() != nil {
			return result, runErr
		}
		if result.Status == "STALLED" {
			// A stall with no work output is a hung route, not a slow task:
			// bench this route before anything relaunches it. Production
			// eliminasi attempts att2/att3 each burned 21m of spinner-only
			// silence and the next attempt leased the identical brain one
			// second later, because only quota outcomes ever recorded a
			// cooldown. A stall after real work keeps the immediate resume.
			if result.SawWorkOutput {
				return result, runErr
			}
			_ = agent.RecordProviderRouteStall(claim.OwnerID, brain.ID, activeModel, stallRouteCooldownDuration)
			r.streamLogLine(routed, att.ID, "system", "The AI route produced no work output before stopping; cooling it down before the next attempt.")
			if claim.AssignedAccountID != "" && claim.AssignedAccountID == brain.ID {
				if brain.AllowFailover {
					// The pinned account allowed backup brains: retire this
					// route and continue the same saved work on an allowed
					// healthy brain in this attempt, exactly like the quota
					// failover below. The log line above and the route label
					// of the next lease name the switch; nothing is silent.
					assignedDone = true
					failoverOnly = true
					continue
				}
				// Pinned brain without failover consent: honour the
				// assignment and let the launch queue's backoff re-time the
				// resume. Never fail a pinned task over to another
				// provider's brain without that consent.
				return result, runErr
			}
			// Unpinned: the saved work may continue on another healthy route
			// now, exactly like the quota failover below. The tried set and
			// the recorded cooldown both keep this route out of the next lease.
			continue
		}
		if result.Status == "FAILED" && result.ExitCode != 0 && !result.SawWorkOutput && routed.Err() == nil {
			reportSnap := r.agentReportSnapshot(routed, claim)
			confirmedFinal := reportSnap.finalState == task.TaskStatusReview || reportSnap.finalState == task.TaskStatusDone
			hasProgressReport := !reportSnap.progressReportAt.IsZero()
			if confirmedFinal {
				return result, runErr
			}
			diagnostic := result.Stdout + "\n" + result.Stderr + "\n" + result.Error
			shouldFailover := false
			if agent.IsAuthRefusal(diagnostic) {
				_ = agent.RecordProviderAuthRequired(claim.OwnerID, brain.ID, "")
				tried[brain.ID] = true
				r.streamLogLine(routed, att.ID, "system", "Provider sign-in expired or was revoked; marking this account login_required before trying available capacity.")
				shouldFailover = true
			} else if !hasProgressReport && time.Since(brainStarted) < 30*time.Second {
				repoUnchanged := claim.PublicationLimits.ReadOnlyRepository || workingDir == "" || (beforeFPErr != nil && r.gitClient == nil)
				if !repoUnchanged && beforeFPErr == nil {
					if afterFP, afterFPErr := repositoryFingerprint(routed, workingDir); afterFPErr == nil && afterFP == beforeFP {
						repoUnchanged = true
					}
				}
				if repoUnchanged {
					_ = agent.RecordProviderRouteStall(claim.OwnerID, brain.ID, activeModel, stallRouteCooldownDuration)
					r.streamLogLine(routed, att.ID, "system", "The AI route exited immediately without starting work; cooling it down before trying available capacity.")
					shouldFailover = true
				}
			}
			if shouldFailover {
				lastRouteResult = result
				if claim.AssignedAccountID != "" && claim.AssignedAccountID == brain.ID {
					if brain.AllowFailover {
						assignedDone = true
						failoverOnly = true
						continue
					}
					return result, runErr
				}
				continue
			}
		}
		if result.Status != "QUOTA_LIMITED" {
			return result, runErr
		}
		sawQuota = true
		duration, resetStr, _ := agent.ParseProviderQuotaResetDuration(result.Error)
		if duration > 7*24*time.Hour {
			duration = 7 * 24 * time.Hour
		}
		if err := agent.RecordProviderModelQuotaWithDuration(claim.OwnerID, brain.ID, activeModel, duration); err != nil {
			return nil, fmt.Errorf("could not retain AI capacity cooldown")
		}
		// A plan limit (days) applies to every model on the account, so bench the
		// account for this attempt too: retrying its fallback model only repeats
		// the same refusal. A shorter limit belongs to one model or usage bucket,
		// so it stays model-scoped and the account may still serve its fallback.
		// The reset string is kept so the UI can say when capacity returns.
		if agent.QuotaBacksOffAccount(duration) {
			if err := agent.RecordProviderAccountQuotaWithDuration(claim.OwnerID, brain.ID, duration, resetStr); err != nil {
				return nil, fmt.Errorf("could not retain AI account cooldown")
			}
			tried[brain.ID] = true
		}
		if claim.AssignedAccountID != "" && claim.AssignedAccountID == brain.ID && brain.AllowFailover {
			// The pinned route just refused on quota. Retire it for this
			// attempt so the next lease goes straight to an allowed backup
			// brain instead of racing the cooldown just recorded.
			assignedDone = true
			failoverOnly = true
		}
	}
	if routed.Err() != nil {
		return nil, routed.Err()
	}
	if lastSetupErr != nil {
		return nil, lastSetupErr
	}
	if !sawQuota && lastRouteResult != nil {
		return lastRouteResult, nil
	}
	return &agent.ExecutionResult{Status: "QUOTA_LIMITED", ExitCode: 75, Error: agent.ErrBrainCapacity.Error()}, nil
}

var routeLaunchSetupErrorRules = []struct {
	needle      string
	accountWide bool
}{
	{"open task codex profile:", true},
	{"prepare codex profile:", true},
	{"requires an isolated account profile", true},
	{"requires an installed interactive cli", true},
	{"requires the opencode cli harness", true},
	{"requires the commandcode cli", true},
	{"is an api endpoint without an agent runtime", true},
	{"no credentials found for brain provider", true},
	{"resolve agy binary:", false},
}

// IsRouteLaunchSetupMessage reports whether errorMessage describes a platform
// brain-route or runtime-profile setup failure before workspace execution.
func IsRouteLaunchSetupMessage(errorMessage string) bool {
	lower := strings.ToLower(strings.TrimSpace(errorMessage))
	if lower == "" {
		return false
	}
	for _, rule := range routeLaunchSetupErrorRules {
		if strings.Contains(lower, rule.needle) {
			return true
		}
	}
	return false
}

// classifyRouteLaunchSetupError reports whether err is a brain-route launch or
// runtime-profile failure before workspace execution (and whether it disables the
// entire account rather than a single model).
func classifyRouteLaunchSetupError(err error) (setupErr bool, accountWide bool) {
	if err == nil {
		return false, false
	}
	lower := strings.ToLower(err.Error())
	for _, rule := range routeLaunchSetupErrorRules {
		if strings.Contains(lower, rule.needle) {
			return true, rule.accountWide
		}
	}
	return false, false
}

// codexTaskSandboxArgs scopes Codex's sandbox to the task's repository policy.
// Writable developer tasks run in isolated Cuan task clones and must be able
// to write .git/index.lock for normal `git add`/`git commit` (which
// workspace-write blocks read-only, causing Kepatuhan auto_deploy rejections);
// read-only verification tasks keep workspace-write (protecting .git) with
// loopback network enabled for UI fixtures and sub-processes.
func codexTaskSandboxArgs(args []string, readOnlyRepo bool) []string {
	out := make([]string, 0, len(args)+4)
	sawSandbox := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--sandbox" && i+1 < len(args) {
			mode := args[i+1]
			if !readOnlyRepo && mode == "workspace-write" {
				mode = "danger-full-access"
			}
			out = append(out, "--sandbox", mode)
			sawSandbox = true
			i++
			continue
		}
		out = append(out, args[i])
	}
	if !sawSandbox {
		if readOnlyRepo {
			out = append(out, "--sandbox", "workspace-write")
		} else {
			out = append(out, "--sandbox", "danger-full-access")
		}
	}
	if readOnlyRepo {
		out = append(out, "-c", "sandbox_workspace_write.network_access=true")
	}
	return out
}

// codexTaskApprovedMCPTools returns the bound task tools and read-only
// cuan-inspect tools pre-approved for Codex task sessions running with
// --ask-for-approval=never. Mutation tools remain excluded unless explicitly
// authorized by publication policy.
func codexTaskApprovedMCPTools(limits executionpolicy.PublicationPolicy) []string {
	tools := []string{
		"get_current_task",
		"inspect_current_project_repository",
		"prepare_current_task_report",
		"report_current_task",
		"inspect_deployment_status",
		"list_project_deployments",
		"get_project_deployment",
		"get_project_deployment_config",
		"probe_endpoint_health",
		"browser_fetch",
		"http_request",
		"web_fetch",
		"verify_project_ui",
		"get_task",
		"list_tasks",
		"get_project",
		"list_projects",
		"get_project_environment",
		"list_contacts",
		"get_contact",
		"inspect_system_health",
		"inspect_app_logs",
		"get_inbox_messages",
		"list_inbox_conversations",
		"get_system_settings",
		"get_secrets_status",
		"list_provider_accounts",
		"get_provider_account_usage",
		"get_github_connection",
		"inspect_git_status",
		"inspect_git_log",
		"inspect_git_diff",
		"inspect_git_branches",
		"inspect_typecheck",
		"inspect_database_schema",
		"inspect_database_query",
	}
	if !limits.DenyPush && !limits.ReadOnlyRepository {
		tools = append(tools, "push_current_task", "create_current_project_repository")
	}
	return tools
}

// ptyHarness describes the CLI an attempt should run inside a pseudo-terminal.
// A PTY is what makes a task terminal attachable and lets the owner type into the
// running turn, so any harness that accepts a prompt argument can use this path —
// not only Antigravity.
type ptyHarness struct {
	Binary                   string
	Args                     []string
	Codex                    bool
	ResumeLatestConversation bool
}

func (r *Runner) executeWithPTY(
	ctx context.Context,
	claim ClaimTaskResponse,
	t *task.Task,
	att *task.TaskAttempt,
	prompt, workingDir string,
	env map[string]string,
	timeoutDuration time.Duration,
	liveStreamedCount *int64,
) (*agent.ExecutionResult, error) {
	agyBin, err := agent.ResolveAGYBinaryPath()
	if err != nil || agyBin == "" {
		return nil, fmt.Errorf("resolve agy binary: %w", err)
	}
	resumeConversation := shouldContinueTaskConversation(r.cfg.WorkspacesDir, claim, t, att, workingDir, env)
	if resumeConversation {
		r.streamLogLine(ctx, att.ID, "system", "Resuming the prior AGY conversation for this task workspace when available; saved task context remains authoritative.")
	}
	return r.executeHarnessInPTY(ctx, claim, t, att, prompt, workingDir, env, timeoutDuration, liveStreamedCount,
		ptyHarness{Binary: agyBin, ResumeLatestConversation: resumeConversation})
}

// executeHarnessInPTY runs a harness CLI inside a PTY and exposes it over the
// terminal socket bridge. When harness.Args is empty the native Antigravity
// argument set is used; otherwise the caller supplies the CLI arguments.
func (r *Runner) executeHarnessInPTY(
	ctx context.Context,
	claim ClaimTaskResponse,
	t *task.Task,
	att *task.TaskAttempt,
	prompt, workingDir string,
	env map[string]string,
	timeoutDuration time.Duration,
	liveStreamedCount *int64,
	harness ptyHarness,
) (*agent.ExecutionResult, error) {
	interactiveArgs := len(harness.Args) == 0

	var (
		execCtx    context.Context
		cancelExec context.CancelFunc
	)
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		execCtx, cancelExec = context.WithCancel(ctx)
	} else {
		execCtx, cancelExec = context.WithTimeout(ctx, timeoutDuration)
	}
	defer cancelExec()

	r.mu.Lock()
	if act, ok := r.activeAttempts[att.ID]; ok && claim.OwnerID == "" {
		act.cancel = cancelExec
	}
	r.mu.Unlock()

	ptyArgs := append([]string{}, harness.Args...)
	if interactiveArgs {
		ptyArgs = []string{
			"--dangerously-skip-permissions",
			"--add-dir", workingDir,
		}
		if harness.ResumeLatestConversation {
			ptyArgs = append(ptyArgs, "--continue")
		}
		if !strings.HasPrefix(t.Title, "Terminal ·") && prompt != "" {
			ptyArgs = append(ptyArgs, "--prompt-interactive", prompt)
		}
	}
	diagnosticDir, err := os.MkdirTemp("", "cuan-provider-log-")
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			return nil, errors.New(StorageInterruptionMessage)
		}
		return nil, fmt.Errorf("prepare private provider diagnostics: %w", err)
	}
	defer os.RemoveAll(diagnosticDir)
	deadline, _ := execCtx.Deadline()
	diagnosticPath := filepath.Join(diagnosticDir, "provider.log")
	if interactiveArgs {
		hookRoot, hookEnv, hookErr := prepareAGYReportHook(diagnosticDir, env, deadline)
		if hookErr != nil {
			return nil, hookErr
		}
		env = hookEnv
		if hookRoot != "" {
			ptyArgs = append(ptyArgs, "--add-dir", hookRoot)
		}
		ptyArgs = append(ptyArgs, "--log-file", diagnosticPath)
		if model := env["CUAN_BRAIN_MODEL"]; model != "" {
			ptyArgs = append(ptyArgs, "--model", model)
		}
	}
	delegatedEnv := project.ParseEnvironment(claim.Environment)
	if harness.Codex {
		ptyArgs = codexTaskSandboxArgs(ptyArgs, claim.PublicationLimits.ReadOnlyRepository)
		if claim.PublicationLimits.ReadOnlyRepository {
			// Grant only the owner-specific caches provisioned by the runner
			// and actually in use. Project environment paths grant no access.
			for _, key := range []string{"GOMODCACHE", "GOCACHE"} {
				if path := claim.managedGoBuildEnv[key]; path != "" && path == env[key] {
					ptyArgs = append(ptyArgs, "--add-dir", path)
				}
			}
			// Go stores the checksum database's trusted tree heads apart from
			// the module cache. Keep checksum verification enabled.
			if goPath := claim.managedGoBuildEnv["GOPATH"]; goPath != "" && goPath == env["GOPATH"] {
				ptyArgs = append(ptyArgs, "--add-dir", filepath.Join(goPath, "pkg", "sumdb"))
			}
		}
		ptyArgs = append(ptyArgs, agent.CodexWorkspaceTrustArgs(workingDir)...)
		codexHome, closeCodex, err := agent.OpenCodexRunHome(env["HOME"])
		if err != nil {
			return nil, fmt.Errorf("open task Codex profile: %w", err)
		}
		defer closeCodex()
		env["CODEX_HOME"] = codexHome
		for _, key := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "CUSTOM_API_KEY", "CUAN_AUTH_TOKEN", "SSH_AUTH_SOCK", "GIT_SSH_COMMAND"} {
			delete(delegatedEnv, key)
		}
		if key := env["OPENAI_API_KEY"]; key != "" {
			if delegatedEnv == nil {
				delegatedEnv = map[string]string{}
			}
			delegatedEnv["OPENAI_API_KEY"] = key
		}
		taskMCPEnv := extractTaskMCPEnv(env)
		hasTaskCapability := taskMCPEnv["CUAN_TASK_CAPABILITY_FILE"] != "" || taskMCPEnv["CUAN_TASK_CAPABILITY_JSON"] != ""
		if hasTaskCapability {
			keys := make([]string, 0, len(taskMCPEnv))
			for key := range taskMCPEnv {
				if key != "CUAN_AUTH_TOKEN" {
					keys = append(keys, key)
				}
			}
			// Prefer the worker binary that owns this attempt. A separate cuan
			// installation on PATH may expose a stale reporting contract.
			binary := taskMCPEnv["CUAN_TASK_EXECUTABLE"]
			if binary == "" {
				binary = agent.ResolveCuanMCPBinary()
			}
			ptyArgs = append(ptyArgs, agent.CodexMCPArgs(binary, []string{"mcp"}, keys)...)
			// Bound task tools and read-only inspection tools must not be
			// rejected under --ask-for-approval=never.
			for _, tool := range codexTaskApprovedMCPTools(claim.PublicationLimits) {
				ptyArgs = append(ptyArgs, "-c", "mcp_servers.cuan-inspect.tools."+tool+`.approval_mode="approve"`)
			}
			if report := taskMCPEnv["CUAN_TASK_REPORT_FILE"]; filepath.IsAbs(report) {
				ptyArgs = append(ptyArgs, "--add-dir", filepath.Dir(report))
			}
		}
		if prompt != "" {
			// Linux limits individual arguments to 128 KiB.
			if len(prompt) > 64*1024 {
				path := filepath.Join(diagnosticDir, "approved-task.txt")
				if err := os.WriteFile(path, []byte(prompt), 0600); err != nil {
					return nil, fmt.Errorf("write approved Codex task instructions: %w", err)
				}
				prompt = "Read and follow the full approved task instructions in " + path
			}
			initialPrompt := prompt
			if hasTaskCapability {
				initialPrompt = "Use the bound Cuan MCP tools get_current_task, report_current_task and push_current_task for task operations. They use the same authorization and reporting contract as the Cuan CLI.\n\n" + initialPrompt
			}
			ptyArgs = append(ptyArgs, "--", initialPrompt)
		}
	} else if homeDir := strings.TrimSpace(env["HOME"]); homeDir != "" {
		if taskMCPEnv := extractTaskMCPEnv(env); len(taskMCPEnv) > 0 {
			_ = agent.EnsureHarnessMCPConfig("agy", homeDir, agent.ResolveCuanMCPBinary(), []string{"mcp"}, taskMCPEnv)
		}
	}

	ptyEnv := []string{
		"SSH_CONNECTION=127.0.0.1 22 127.0.0.1 22",
		"SSH_CLIENT=127.0.0.1 22 22",
		"SSH_TTY=/dev/pts/0",
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	}
	for k, v := range env {
		ptyEnv = append(ptyEnv, fmt.Sprintf("%s=%s", k, v))
	}

	proc, err := terminal.SpawnPTY(execCtx, terminal.PTYConfig{
		TaskID:       t.ID,
		WorkDir:      workingDir,
		Shell:        harness.Binary,
		Args:         ptyArgs,
		Env:          ptyEnv,
		DelegatedEnv: delegatedEnv,
		InitialCols:  80,
		InitialRows:  24,
	})
	if err != nil {
		return nil, fmt.Errorf("spawn pty: %w", err)
	}
	defer proc.Close()
	LowerAgentPriority(proc.PID())
	guardrail := StartAgentMemoryGuardrail(execCtx, proc.PID(), AgentMaxRSSMB(), func(detail string) {
		r.streamLogLine(execCtx, att.ID, "system", "Agent memory guardrail: "+detail+". Stopping this attempt to keep the shared host responsive.")
	})

	// Terminate process group promptly when execution context is canceled
	go func() {
		select {
		case <-execCtx.Done():
			_ = proc.Close()
		case <-proc.Done():
		}
	}()

	sessionID := "runner-sess-" + att.ID
	sess := terminal.NewSession(sessionID, t.ID, proc, terminal.ModeInteractive)
	defer sess.Close()

	// Expose Unix domain socket bridge for both task ID and attempt ID
	bridgeTask, _ := terminal.NewSocketBridge(sess, terminal.SocketPath(t.ID))
	if bridgeTask != nil {
		defer bridgeTask.Close()
	}
	bridgeAtt, _ := terminal.NewSocketBridge(sess, terminal.SocketPath(att.ID))
	if bridgeAtt != nil {
		defer bridgeAtt.Close()
	}
	if claim.RemoteTerminalWatch && r.cfg.RunnerToken != "" {
		go r.publishRemoteTerminalWatch(execCtx, sess, t, att)
	}

	// Register steering function
	steerFunc := func(steerPrompt string) error {
		_, wErr := sess.WriteInput("steer", []byte(steerPrompt+"\r"))
		return wErr
	}

	r.mu.Lock()
	var steerCh <-chan string
	if act, ok := r.activeAttempts[att.ID]; ok {
		act.pid = proc.PID()
		act.steerFunc = steerFunc
		steerCh = act.steerChan
	}
	r.mu.Unlock()

	if steerCh != nil {
		go func() {
			for {
				select {
				case <-execCtx.Done():
					return
				case p, ok := <-steerCh:
					if !ok {
						return
					}
					_ = steerFunc(p)
				}
			}
		}()
	}

	// Subscribe logger to feed database logs in real time. A fast process may exit
	// before this point; that is completion, not a failure, so retain its output.
	logSubID := "logger-" + att.ID
	logSub, history, subscribeErr := sess.Subscribe(logSubID, terminal.ModeWatch)
	if subscribeErr != nil {
		if !errors.Is(subscribeErr, terminal.ErrSessionClosed) {
			return nil, fmt.Errorf("subscribe task output: %w", subscribeErr)
		}
		early := &agent.ExecutionResult{Status: "SUCCESS", ExitCode: proc.ExitCode()}
		if early.ExitCode != 0 {
			early.Status = "FAILED"
			early.Error = fmt.Sprintf("exit code %d", early.ExitCode)
		}
		if output := sess.Scrollback(); len(output) > 0 {
			probe := &ptyDiagnosticCollector{}
			lines, _ := probe.Feed(output)
			if len(lines) > 0 {
				r.streamOutputLogs(ctx, att.ID, strings.Join(lines, "\n"), "")
				// The caller's report and completion log read Stdout; a fast run
				// must not report an empty answer it actually produced.
				early.Stdout = strings.Join(lines, "\n")
			}
		}
		if early.ExitCode != 0 && agent.IsQuotaRefusal(early.Stdout) {
			early.Status = "QUOTA_LIMITED"
			early.ExitCode = 75
			early.Error = "Provider quota is limited."
			if _, reset, ok := agent.ParseProviderQuotaResetDuration(early.Stdout); ok && reset != "" {
				early.Error += " Resets in " + reset + "."
			}
		}
		return early, nil
	}
	defer sess.Unsubscribe(logSubID)

	var quotaHit atomic.Bool
	var quotaReset string
	var diagnostics ptyDiagnosticCollector
	// Harnesses render the submitted prompt into the transcript before the
	// model answers; the collector must not credit that echo (or startup
	// chrome) as work output, or a route that hangs before its first token
	// looks like it worked and is never benched (production 2026-12-12).
	diagnostics.promptEcho = normalizeEchoText(prompt)
	var logMu sync.Mutex
	var pendingLogLines []string
	// Progress watchdog: the attempt stops when the agent stops producing work,
	// not when a fixed wall-clock guess expires. The execution deadline remains a
	// hard ceiling so a genuinely runaway process still ends.
	var lastProgress atomic.Int64
	lastProgress.Store(time.Now().UnixNano())
	// lastOutputProgress advances only on real work output, never on CPU
	// credit, so the watchdog can bound how long silent-but-busy stretches
	// may keep an attempt alive (see cpuSilenceCeiling).
	var lastOutputProgress atomic.Int64
	lastOutputProgress.Store(time.Now().UnixNano())
	// sawWorkOutput latches only on durable work evidence: a progress
	// checkpoint filed by the agent (reportSnapshot below). PTY transcript
	// lines are NOT evidence — harnesses echo the prompt, print session
	// headers and startup chrome before the model answers, and every one
	// of those lines looks factual to the collector. Crediting them made
	// zero-output stalls indistinguishable from mid-task stalls, so hung
	// routes were never benched and relaunched identically forever
	// (production 2026-12-12, CommandCode PTY). The collector still drives
	// the progress watchdog via lastOutputProgress; only the stall
	// benching signal is checkpoint-gated. (The non-PTY CLI harness keeps
	// per-line latching: its stdout is the model's own output stream, with
	// no prompt echo to mistake for work.)
	var sawWorkOutput atomic.Bool
	// UnixNano of the newest durable progress checkpoint for this attempt
	// (0 = none filed yet). Written by the report ticker below, read by the
	// watchdog; declared here so both goroutines share one atomic.
	var progressReportAt atomic.Int64
	lastProgressActivity := func() {
		lastProgress.Store(time.Now().UnixNano())
		r.recordAttemptActivity(att.ID)
	}
	var stalled atomic.Bool
	flushPendingLogs := func(logCtx context.Context) {
		logMu.Lock()
		if len(pendingLogLines) == 0 {
			logMu.Unlock()
			return
		}
		batch := pendingLogLines
		pendingLogLines = nil
		logMu.Unlock()
		atomic.AddInt64(liveStreamedCount, int64(len(batch)))
		// One batched request per flush interval instead of one HTTP POST per terminal frame.
		r.streamOutputLogs(logCtx, att.ID, strings.Join(batch, "\n"), "")
	}
	consumeOutput := func(chunk []byte) {
		logMu.Lock()
		lines, quota := diagnostics.Feed(chunk)
		progressed := diagnostics.Progressed()
		if len(lines) > 0 {
			pendingLogLines = append(pendingLogLines, lines...)
		}
		shouldFlush := len(pendingLogLines) >= 32
		logMu.Unlock()
		if progressed {
			// Watchdog progress only — see sawWorkOutput's declaration for
			// why transcript lines must not latch the benching signal.
			lastOutputProgress.Store(time.Now().UnixNano())
			lastProgressActivity()
		}
		if quota != "" && !quotaHit.Swap(true) {
			if _, reset, ok := agent.ParseProviderQuotaResetDuration(quota); ok {
				quotaReset = reset
			}
			flushPendingLogs(ctx)
			r.streamLogLine(ctx, att.ID, "system", "AI capacity limit detected. Preserving work before selecting another available route.")
			cancelExec()
			_ = sess.Close()
			return
		}
		if shouldFlush {
			flushPendingLogs(ctx)
		}
	}
	defer func() {
		logMu.Lock()
		flushed := diagnostics.Flush()
		if len(flushed) > 0 {
			pendingLogLines = append(pendingLogLines, flushed...)
		}
		logMu.Unlock()
		// The execution deadline must stop the agent, not discard its final
		// diagnostic fragment. This separate budget grants no execution time.
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		flushPendingLogs(flushCtx)
	}()
	// Stop a stalled attempt early instead of waiting for the wall-clock ceiling.
	// A working agent keeps refreshing progress, so silence is the real signal.
	// Start only after the output subscription exists: a very short fixture can
	// finish before this point, and that is completion, not a stall.
	watchdogDone := make(chan struct{})
	startWatchdog := func() {
		go func() {
			defer close(watchdogDone)
			idle := task.ProgressIdleTimeout()
			ticker := time.NewTicker(idleWatchdogPollInterval(idle))
			defer ticker.Stop()
			var prevChildCPU uint64
			var lastChildCheck time.Time
			var lastActiveCommand bool
			for {
				select {
				case <-execCtx.Done():
					return
				case <-ticker.C:
					// A finished agent is not a stalled one; redraw animations are
					// excluded from progress, so check liveness before acting.
					if sess.IsClosed() {
						return
					}
					silent := time.Since(time.Unix(0, lastProgress.Load()))
					outputSilent := time.Since(time.Unix(0, lastOutputProgress.Load()))
					if ceiling := cpuSilenceCeiling(idle); ceiling > 0 && outputSilent >= ceiling {
						stalled.Store(true)
						r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("No new work output for %v; stopping this attempt so saved progress can continue on the next one.", outputSilent.Round(time.Second)))
						cancelExec()
						_ = sess.Close()
						return
					}
					if silent >= 15*time.Second && time.Since(lastChildCheck) >= 15*time.Second {
						lastChildCheck = time.Now()
						childCPU, childCount, activeIO := descendantActivity(proc.PID())
						lastActiveCommand = activeIO
						credit, next := childCPUCredit(prevChildCPU, childCPU, childCount)
						prevChildCPU = next
						if credit {
							lastProgressActivity()
							continue
						}
					}
					if silent < effectiveIdleTimeout(idle, progressReportAt.Load() != 0, lastActiveCommand) {
						continue
					}
					stalled.Store(true)
					r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("No new work output for %v; stopping this attempt so saved progress can continue on the next one.", silent.Round(time.Second)))
					cancelExec()
					_ = sess.Close()
					return
				}
			}
		}()
	}

	consumeOutput(history)
	startWatchdog()
	defer func() {
		cancelExec()
		<-watchdogDone
	}()
	loggerDone := make(chan struct{})
	go func() {
		defer close(loggerDone)
		flushTicker := time.NewTicker(500 * time.Millisecond)
		defer flushTicker.Stop()
		for {
			select {
			case <-logSub.CloseChan:
				if !sess.IsClosed() {
					r.streamLogLine(ctx, att.ID, "system", "Diagnostic log viewer fell behind and detached. Retained output may be incomplete; live execution continues.")
				}
				for {
					select {
					case chunk := <-logSub.SendChan:
						consumeOutput(chunk)
					default:
						flushPendingLogs(ctx)
						return
					}
				}
			case <-execCtx.Done():
				flushPendingLogs(context.WithoutCancel(ctx))
				return
			case <-flushTicker.C:
				flushPendingLogs(ctx)
			case chunk, ok := <-logSub.SendChan:
				if !ok {
					flushPendingLogs(ctx)
					return
				}
				consumeOutput(chunk)
			}
		}
	}()

	// Only a runner-initiated reported stop may normalize a signal exit.
	// A final report alone cannot turn a genuinely failed process into success.
	var reportedStop atomic.Bool
	var stoppedReport atomic.Value
	var reportMu sync.Mutex
	// reportSnapshot is the one-fetch read behind reportState: it also
	// publishes the newest progress checkpoint time for the watchdog, so a
	// checkpoint filed since the last tick shortens the silence budget on
	// the very next tick instead of after another poll round-trip.
	reportSnapshot := func() agentReportSnapshot {
		reportMu.Lock()
		defer reportMu.Unlock()
		snap := r.agentReportSnapshot(execCtx, claim)
		if !snap.progressReportAt.IsZero() {
			// A filed progress checkpoint is work output even when the
			// terminal showed nothing creditable for it.
			sawWorkOutput.Store(true)
			progressReportAt.Store(snap.progressReportAt.UnixNano())
		}
		return snap
	}
	reportState := func() string {
		return reportSnapshot().finalState
	}
	// Monitor agent task report completion in background
	reportBudget := timeoutDuration
	if executionDeadline, ok := execCtx.Deadline(); ok {
		reportBudget = time.Until(executionDeadline)
	}
	reportPollInterval, reportDrainInterval := ptyReportTiming(reportBudget)
	reportCheckTicker := time.NewTicker(reportPollInterval)
	defer reportCheckTicker.Stop()

	isDedicatedTerminal := (t != nil && (strings.HasPrefix(strings.TrimSpace(t.Title), "Terminal ·") || strings.HasPrefix(strings.TrimSpace(t.Title), "Terminal -") || strings.HasPrefix(strings.TrimSpace(t.Title), "Terminal:"))) ||
		(claim.Task != nil && (strings.HasPrefix(strings.TrimSpace(claim.Task.Title), "Terminal ·") || strings.HasPrefix(strings.TrimSpace(claim.Task.Title), "Terminal -") || strings.HasPrefix(strings.TrimSpace(claim.Task.Title), "Terminal:"))) ||
		(att != nil && att.RunnerID == "local_terminal") ||
		(claim.Attempt != nil && claim.Attempt.RunnerID == "local_terminal")

	// Ignore any final report already recorded earlier in this same attempt
	// (e.g. before an in-attempt native-check repair round or brain failover),
	// otherwise the 2s ticker immediately kills the newly spawned session.
	baselineFinalMarker := ""
	if !isDedicatedTerminal {
		if initial := reportSnapshot(); initial.finalState != ReportStateInactiveConflict {
			baselineFinalMarker = initial.finalMarker
		}
	}
	reportReady := func() bool {
		snap := reportSnapshot()
		return (snap.finalState == task.TaskStatusReview || snap.finalState == task.TaskStatusDone) &&
			snap.finalMarker != baselineFinalMarker
	}

	doneChan := make(chan struct{})
	go func() {
		defer close(doneChan)
		for {
			select {
			case <-execCtx.Done():
				return
			case <-reportCheckTicker.C:
				if isDedicatedTerminal {
					// Interactive dedicated terminals (project/brain terminals) never auto-close on agent reports
					continue
				}
				snap := reportSnapshot()
				state := snap.finalState
				if state == ReportStateInactiveConflict {
					log.Printf("[Worker %s] Attempt %s is no longer active on server (HTTP 409 Conflict); terminating detached session.",
						r.cfg.RunnerID, att.ID)
					_ = sess.Close()
					cancelExec()
					return
				}
				if hasFreshFinalReport(snap, baselineFinalMarker) {
					// Drain final output, but do not stop a newer progress turn.
					drain := time.NewTimer(reportDrainInterval)
					select {
					case <-execCtx.Done():
						drain.Stop()
						return
					case <-drain.C:
					}
					current := reportSnapshot()
					if current.finalState == ReportStateInactiveConflict {
						_ = sess.Close()
						cancelExec()
						return
					}
					if !hasFreshFinalReport(current, baselineFinalMarker) || current.finalState != state || current.finalMarker != snap.finalMarker {
						continue
					}
					if sess.IsClosed() {
						return
					}
					stoppedReport.Store(state)
					reportedStop.Store(true)
					_ = sess.Close()
					// Ensure a quiet PTY child that ignores SIGHUP/EOF cannot stall
					// another 2m until the inactivity watchdog kills it.
					time.AfterFunc(2*time.Second, cancelExec)
					return
				}
			}
		}
	}()

	defer func() { cancelExec(); <-doneChan }()

	// Wait for PTY process completion or context cancellation
	waitErr := proc.Wait()
	exitCode := proc.ExitCode()
	// Give the existing reader a bounded opportunity to persist the final batch.
	select {
	case <-loggerDone:
	case <-time.After(2 * time.Second):
	}

	res := &agent.ExecutionResult{
		Status:   "SUCCESS",
		ExitCode: exitCode,
		Duration: timeoutDuration,
		// The terminal is the agent's transcript. Without it the caller reports an
		// empty answer and the completion log shows nothing, even though the run
		// produced output — the task report then looks like it did no work.
		Stdout: sanitizeTerminalTranscript(sess.Scrollback()),
	}
	if detail, tripped := guardrail.Tripped(); tripped {
		res.Status = "FAILED"
		res.Error = AgentMemoryGuardrailFailure(detail)
		return res, nil
	}
	finalState := ""
	if reportedStop.Load() || exitCode == 0 {
		finalState = reportState()
	}
	if exitCode != 0 {
		// Preserve real process failures, even when a final report was saved.
		if reportedStop.Load() && reportedStopExit(exitCode) && finalState != "" && finalState != ReportStateInactiveConflict && stoppedReport.Load() == finalState {
			r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Confirmed final report; runner closed the terminal (native exit %d).", exitCode))
			res.Status = "SUCCESS"
			res.ExitCode = 0
			res.Error = ""
		} else {
			res.Status = "FAILED"
			res.Error = fmt.Sprintf("exit code %d", exitCode)
		}
	}
	if res.Status == "SUCCESS" && finalState == task.TaskStatusBlocked {
		res.Status = "BLOCKED"
		res.Error = "Agent reported a blocker; saved findings require review."
	}
	res.SawWorkOutput = sawWorkOutput.Load()
	if waitErr != nil && stalled.Load() && finalState == "" {
		// The agent stopped producing work before the ceiling was reached and had
		// not filed a final report. Report the real cause so retry can continue.
		res.Status = "STALLED"
		res.Error = task.ProgressStalledMessage
	} else if waitErr != nil && stalled.Load() && finalState == task.TaskStatusBlocked {
		res.Status = "BLOCKED"
		res.Error = "Agent reported a blocker; saved findings require review."
	} else if waitErr != nil && errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		res.Status = "TIMEOUT"
		res.Error = "execution timed out"
	} else if waitErr != nil && errors.Is(execCtx.Err(), context.Canceled) && !reportedStop.Load() {
		res.Status = "CANCELED"
		res.Error = "execution canceled"
	}

	if res.Status == "BLOCKED" {
		return res, nil
	}

	if quotaHit.Load() && ctx.Err() == nil {
		if (exitCode == 0 || (reportedStop.Load() && reportedStopExit(exitCode))) && reportReady() {
			res.Status = "SUCCESS"
			res.ExitCode = 0
			res.Error = ""
			return res, nil
		}
		res.Status = "QUOTA_LIMITED"
		res.ExitCode = 75
		res.Error = "Provider quota is limited."
		logMu.Lock()
		resetMsg := quotaReset
		logMu.Unlock()
		if resetMsg == "" && res.Stdout != "" {
			if _, reset, ok := agent.ParseProviderQuotaResetDuration(res.Stdout); ok {
				resetMsg = reset
			}
		}
		if resetMsg != "" {
			res.Error += " Resets in " + resetMsg + "."
		}
	}
	if res.Status == "FAILED" && ctx.Err() == nil && providerStorageExhausted(diagnosticPath, env["HOME"]) {
		res.Status = "INTERRUPTED"
		res.Error = StorageInterruptionMessage
	}
	return res, nil
}

func reportedStopExit(code int) bool {
	return code == -1 || code == 128+int(syscall.SIGHUP) || code == 128+int(syscall.SIGTERM) || code == 128+int(syscall.SIGKILL)
}

// prepareCustomHarnessBrainEnv points a coding-agent CLI at the brain's own
// endpoint, key and model. A background task has no interactive launch earlier
// in the request to do this, so without it the harness starts with no
// ANTHROPIC_* / OPENAI_* credentials and silently runs as whatever account the
// HOME happens to hold — or fails outright. The terminal and inbox paths already
// applied this; task execution did not, which is the exact trap that makes BYOK
// work in chat and quietly use the wrong account in tasks.
func prepareCustomHarnessBrainEnv(harness string, brain *agent.ProviderAccount, env map[string]string) {
	if brain == nil || env == nil {
		return
	}
	home := strings.TrimSpace(env["HOME"])
	if home == "" {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(brain.Provider))
	if provider == "" {
		return
	}
	// Read the key and endpoint from the brain itself, not from the per-provider
	// store: a provider may own several brains (a free gateway and a paid one), and
	// the store only remembers one. The account's own credential wins; a legacy
	// record without one still resolves through the store.
	apiKey, baseURL, brainModel, _ := brain.BYOKCredential()
	cfg := agent.DefaultAIProviderStore().GetConfig(provider)
	// A subscription brain keeps its credential in its own HOME and must not be
	// handed a store key that belongs to a different account.
	if apiKey == "" {
		return
	}
	if baseURL == "" {
		baseURL = cfg.BaseURL
	}
	model := brain.ExecutionModelID()
	if model == "" {
		model = brainModel
	}
	if model == "" {
		model = cfg.DefaultModel
	}
	customProviderID := ""
	if strings.EqualFold(harness, agent.HarnessOpenCode) {
		customProviderID = strings.ToLower(strings.TrimSpace(brain.Label))
	}
	if err := agent.PrepareHarnessCustomConfig(harness, home, apiKey, baseURL, model, 128000, customProviderID); err != nil {
		return
	}
	for _, item := range agent.HarnessCustomEnv(harness, apiKey, baseURL, model, home, 128000) {
		if key, value, ok := strings.Cut(item, "="); ok {
			env[key] = value
		}
	}
}

// prepareOpenCodeBrainEnv points the OpenCode CLI at the brain's own provider,
// endpoint and model. Without OPENCODE_CONFIG the CLI falls back to its built-in
// defaults instead of the user's endpoint, which is a silent misconfiguration.
func prepareOpenCodeBrainEnv(brain *agent.ProviderAccount, env map[string]string) {
	if brain == nil || env == nil {
		return
	}
	home := strings.TrimSpace(env["HOME"])
	if home == "" {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(brain.Provider))
	if provider == "" {
		provider = agent.ProviderOpenCode
	}
	// Read the key and endpoint from the brain itself, not from the per-provider
	// store: a provider may own several brains (a free gateway and a paid one), and
	// the store only holds one. The account's own credential wins; a legacy record
	// without one still resolves through the store.
	apiKey, baseURL, model, _ := brain.BYOKCredential()
	if model == "" {
		model = brain.ExecutionModelID()
	}
	if apiKey == "" || baseURL == "" {
		return
	}
	customProviderID := strings.ToLower(strings.TrimSpace(brain.Label))
	if customProviderID == "" {
		customProviderID = agent.OpenCodeCustomProviderID
	}
	if err := agent.PrepareHarnessCustomConfig(agent.HarnessOpenCode, home, apiKey, baseURL, model, 128000, customProviderID); err != nil {
		return
	}
	for _, item := range agent.HarnessCustomEnv(agent.HarnessOpenCode, apiKey, baseURL, model, home, 128000) {
		if key, value, ok := strings.Cut(item, "="); ok {
			env[key] = value
		}
	}
}

// detectOpenCodeHarness resolves the installed OpenCode CLI used to run an
// OpenCode brain. It is a variable so routing tests can prove the fail-closed
// path without depending on what this host has installed.
var detectOpenCodeHarness = func() agent.HarnessBinaryStatus {
	return agent.DefaultBinaryManager().DetectHarness(agent.HarnessOpenCode)
}

// detectHarnessBinary resolves an installed harness CLI. It is a variable so
// routing tests can prove fail-closed paths without depending on host installs.
var detectHarnessBinary = func(harness string) agent.HarnessBinaryStatus {
	return agent.DefaultBinaryManager().DetectHarness(harness)
}

// resolveHarnessBinary returns the installed path of a harness CLI, or "" when
// it is missing. Detection is shared so a brain never launches a binary that
// Cuan reports as unavailable.
func resolveHarnessBinary(harness string) string {
	status := detectHarnessBinary(harness)
	if !status.Installed {
		return ""
	}
	return strings.TrimSpace(status.Path)
}

func extractTaskMCPEnv(env map[string]string) map[string]string {
	if len(env) == 0 {
		return nil
	}
	keys := []string{
		"CUAN_TASK_CAPABILITY_FILE",
		"CUAN_TASK_CAPABILITY_JSON",
		"CUAN_TASK_EXECUTABLE",
		"CUAN_TASK_ARTIFACTS_DIR",
		"CUAN_TASK_REPORT_FILE",
		"CUAN_AGENT_ID",
		"CUAN_API_URL",
		"CUAN_AUTH_TOKEN",
	}
	out := make(map[string]string)
	for _, k := range keys {
		if v := strings.TrimSpace(env[k]); v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func prepareCodexTaskEnv(brain *agent.ProviderAccount, env map[string]string) (string, string, error) {
	profile := strings.TrimSpace(env["HOME"])
	if profile == "" {
		return "", "", fmt.Errorf("Codex brain %q requires an isolated account profile", brain.ID)
	}
	home, err := agent.PrepareCodexHome(profile)
	if err != nil {
		return "", "", fmt.Errorf("prepare Codex profile: %w", err)
	}
	env["CODEX_HOME"] = home
	for _, key := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL", "CUSTOM_API_KEY", "SSH_AUTH_SOCK", "GIT_SSH_COMMAND"} {
		delete(env, key)
	}
	return brain.CodexAPIConnection()
}

func (r *Runner) executeBrainTask(ctx context.Context, brain *agent.ProviderAccount, claim ClaimTaskResponse, t *task.Task, att *task.TaskAttempt, prompt, workingDir string, env map[string]string, timeout time.Duration, count *int64) (*agent.ExecutionResult, error) {
	pType := strings.ToLower(strings.TrimSpace(brain.Provider))
	cuanMCPCmd := agent.ResolveCuanMCPBinary()
	taskMCPEnv := extractTaskMCPEnv(env)
	brainHome := ""
	if env != nil {
		brainHome = strings.TrimSpace(env["HOME"])
	}
	switch pType {
	case "commandcode":
		bin := resolveHarnessBinary("commandcode")
		if bin == "" {
			return nil, fmt.Errorf("commandcode brain %q requires the CommandCode CLI, but no install was detected: install it or remove this brain from task routing", strings.TrimSpace(brain.ID))
		}
		// A BYOK-materialised CommandCode brain keeps its key in the provider
		// store, not in the brain HOME. A subscription brain already holds its
		// sign-in in $HOME/.commandcode/auth.json, so never inject a store key
		// there: that could run a subscription brain on a different account's key.
		if strings.HasPrefix(brain.ID, "byok_") {
			if env == nil {
				env = map[string]string{}
			}
			if _, ok := env["COMMAND_CODE_API_KEY"]; !ok {
				if key, _ := agent.DefaultAIProviderStore().GetDecryptedAPIKey(agent.ProviderCommandCode); key != "" {
					env["COMMAND_CODE_API_KEY"] = key
				}
			}
		}
		if brainHome != "" {
			_ = agent.EnsureHarnessMCPConfig("commandcode", brainHome, cuanMCPCmd, []string{"mcp"}, taskMCPEnv)
		}
		// A detached runner has no TTY, so CommandCode must run in print mode.
		// Without -p it refuses outright ("Interactive mode requires a TTY
		// terminal") and the attempt is burned before doing any work. Yolo must
		// be passed explicitly: --permission-mode yolo still blocks writes.
		//
		// The output format decides whether the task terminal shows work at all.
		// "text" prints one blob when the run finishes, so a long attempt showed
		// nothing until the very end and the terminal looked dead. "json" is an
		// NDJSON event stream: text_delta as the model writes, tool events as it
		// acts, turn boundaries, and a final result line. Verified against
		// commandcode 1.94.0.
		//
		// The turn budget has to be explicit: without --max-turns the CLI runs
		// with its own small default and stops mid-task when a job simply needs
		// more steps, which looks like the harness gave up rather than finished.
		args := []string{"-p", prompt, "--output-format", "json", "--no-session", "--trust", "--yolo", "--max-turns", "1000", "--tools-all", "--add-dir", workingDir}
		if model := brain.ExecutionModelID(); model != "" && model != "commandcode-default" && model != "default" {
			args = append(args, "-m", model)
		}
		return r.executeCLIHarness(ctx, att.ID, bin, args, workingDir, env, timeout, count)
	case "claude", "anthropic":
		if bin, err := exec.LookPath("claude"); err == nil && bin != "" {
			prepareCustomHarnessBrainEnv("claude", brain, env)
			if brainHome != "" {
				_ = agent.EnsureHarnessMCPConfig(agent.HarnessClaude, brainHome, cuanMCPCmd, []string{"mcp"}, taskMCPEnv)
			}
			return r.executeCLIHarness(ctx, att.ID, bin, []string{"--dangerously-skip-permissions", prompt}, workingDir, env, timeout, count)
		}
	case "codex", "openai":
		return nil, fmt.Errorf("Codex brain %q requires an installed interactive CLI", brain.ID)
	case "grok", "xai":
		// Grok is a real coding agent with workspace tools, so a task must run its
		// CLI. Without this case it fell through to the tool-less HTTP completion,
		// which can only emit text — it cannot edit files or report completion.
		// Mirrors the chat invocation; --always-approve is required because a
		// detached task has nobody to answer a permission prompt.
		if bin, err := exec.LookPath("grok"); err == nil && bin != "" {
			prepareCustomHarnessBrainEnv("grok", brain, env)
			if brainHome != "" {
				_ = agent.EnsureHarnessMCPConfig(agent.HarnessGrok, brainHome, cuanMCPCmd, []string{"mcp"}, taskMCPEnv)
			}
			args := []string{"--prompt", prompt, "--always-approve"}
			if model := brain.ExecutionModelID(); model != "" && model != "default" {
				args = append(args, "-m", model)
			}
			return r.executeCLIHarness(ctx, att.ID, bin, args, workingDir, env, timeout, count)
		}
	case agent.ProviderOpenCode:
		// The OpenCode CLI is a real agent with workspace tools. The raw BYOK
		// completion below cannot inspect or write files, so an OpenCode brain
		// would emit tool markup as plain text and end without a task report.
		// Run the installed harness against the brain's own endpoint instead.
		status := detectOpenCodeHarness()
		if !status.Installed || strings.TrimSpace(status.Path) == "" {
			// Never fall through to the bare completion for this provider: a
			// silent no-op attempt that writes nothing looks like a mysteriously
			// fast failure instead of a missing capability. Report it.
			return nil, fmt.Errorf("opencode brain %q requires the OpenCode CLI harness, but no install was detected: install the OpenCode CLI or remove this brain from task routing", strings.TrimSpace(brain.ID))
		}
		prepareOpenCodeBrainEnv(brain, env)
		if brainHome != "" {
			_ = agent.EnsureHarnessMCPConfig(agent.HarnessOpenCode, brainHome, cuanMCPCmd, []string{"mcp"}, taskMCPEnv)
		}
		return r.executeCLIHarness(ctx, att.ID, status.Path, []string{"run", "--standalone", prompt}, workingDir, env, timeout, count)
	}

	// Universal BYOK Provider execution
	// Past this point there is no agent CLI: only a plain text completion. A
	// brain that needs tools must never reach it, or it "runs" a task while
	// being unable to read, edit or report. Fail loudly instead.
	if !agent.ProviderCanRunTasks(pType) {
		return nil, fmt.Errorf("brain %q is backed by %s, which is an API endpoint without an agent runtime: it can answer in chat but cannot run tasks. Move this key to a coding-agent brain (Claude, Codex, Grok, OpenCode, CommandCode) pointed at the same endpoint", strings.TrimSpace(brain.ID), pType)
	}
	store := agent.DefaultAIProviderStore()
	apiKey, _ := store.GetDecryptedAPIKey(pType)
	cfg := store.GetConfig(pType)
	if apiKey == "" && pType != agent.ProviderOllama {
		if agyBin, err := agent.ResolveAGYBinaryPath(); err == nil && agyBin != "" {
			return r.executeWithPTY(ctx, claim, t, att, prompt, workingDir, env, timeout, count)
		}
		return nil, fmt.Errorf("no credentials found for brain provider %s", pType)
	}

	byokClient := agent.NewUniversalBYOKProvider(pType)
	if cfg.BaseURL != "" {
		byokClient.SetBaseURL(cfg.BaseURL)
	}
	model := brain.ExecutionModelID()
	if model == "" {
		model = cfg.DefaultModel
	}
	if model == "" {
		defModels := agent.DefaultBYOKModels(pType)
		if len(defModels) > 0 {
			model = defModels[0].ID
		}
	}

	r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Executing task with Brain: %s (%s)", byokClient.Name(), model))
	start := time.Now()

	req := agent.AIProviderRequest{
		Model:  model,
		Prompt: prompt,
	}

	resp, err := byokClient.Stream(ctx, apiKey, req, func(chunk string) error {
		atomic.AddInt64(count, 1)
		r.streamLogLine(ctx, att.ID, "stdout", chunk)
		return nil
	})
	if err != nil {
		errStr := strings.ToLower(err.Error())
		if strings.Contains(errStr, "429") || strings.Contains(errStr, "quota") || strings.Contains(errStr, "rate limit") {
			return &agent.ExecutionResult{Status: "QUOTA_LIMITED", ExitCode: 75, Error: err.Error()}, nil
		}
		return &agent.ExecutionResult{Status: "FAILED", ExitCode: 1, Error: err.Error(), Duration: time.Since(start)}, nil
	}

	return &agent.ExecutionResult{
		Status:   "SUCCESS",
		ExitCode: 0,
		Stdout:   resp.Content,
		Duration: time.Since(start),
	}, nil
}

// executeCLIHarness runs a non-PTY agent CLI (CommandCode, Claude, Codex, Grok,
// OpenCode). These harnesses print their work to stdout as they go.
//
// cmd.CombinedOutput() buffered everything until the process exited. A task that
// ran for minutes therefore showed only the runner's pre-flight lines: the
// terminal had nothing live to attach to, keystrokes went nowhere, and steering
// degraded to "agent adapter does not support interactive steering". Production
// reproduced this on attempt att_3f0030a3 (5 lines of log, nothing after
// "execution_stage started").
//
// Stream each line as it arrives and refresh the progress clock, which is what
// the stall watchdog reads. The final buffer is still returned so completion
// logging and the no-live-output fallback keep working.
func (r *Runner) executeCLIHarness(ctx context.Context, attemptID, binPath string, args []string, workingDir string, env map[string]string, timeout time.Duration, count *int64) (*agent.ExecutionResult, error) {
	return r.executeCLIHarnessWithIdle(ctx, attemptID, binPath, args, workingDir, env, timeout, task.ProgressIdleTimeout(), count)
}

func (r *Runner) executeCLIHarnessWithIdle(ctx context.Context, attemptID, binPath string, args []string, workingDir string, env map[string]string, timeout, idleTimeout time.Duration, count *int64) (*agent.ExecutionResult, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, binPath, args...)
	cmd.Dir = workingDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}
	var envList []string
	for k, v := range env {
		envList = append(envList, fmt.Sprintf("%s=%s", k, v))
	}
	cmd.Env = taskprocess.WithGoBuildGate(append(os.Environ(), envList...))

	var (
		output             bytes.Buffer
		assistantText      strings.Builder
		readableLog        strings.Builder
		streamed           int64
		batch              []string
		batchMu            sync.Mutex
		lastProgress       atomic.Int64
		lastOutputProgress atomic.Int64
		stalled            atomic.Bool
		// sawWorkOutput latches on the first streamed line; the initial
		// touchOutputProgress below only arms the clocks and must not set it.
		sawWorkOutput atomic.Bool
	)
	touchProgress := func() {
		lastProgress.Store(time.Now().UnixNano())
	}
	touchOutputProgress := func() {
		now := time.Now().UnixNano()
		lastProgress.Store(now)
		lastOutputProgress.Store(now)
	}
	touchOutputProgress()
	// One flush per contiguous burst keeps the terminal live without one HTTP
	// round-trip per line, which a chatty harness would otherwise turn into a log
	// flood. The progress clock advances per batch for the same reason.
	flushBatch := func() {
		batchMu.Lock()
		// Assistant text is emitted between events, so the flush order keeps the
		// stream readable: prose first, then the activity that followed it.
		var pending []string
		if assistantText.Len() > 0 {
			if text := strings.TrimSpace(assistantText.String()); text != "" {
				pending = append(pending, text)
			}
			assistantText.Reset()
		}
		pending = append(pending, batch...)
		batch = nil
		batchMu.Unlock()
		if len(pending) == 0 {
			return
		}
		r.recordAttemptActivity(attemptID)
		atomic.AddInt64(count, int64(len(pending)))
		r.streamOutputLogs(ctx, attemptID, strings.Join(pending, "\n"), "")
	}
	streamLine := func(line string) {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			return
		}
		// A harness may emit a machine event stream (CommandCode's
		// --output-format json). Persist the readable projection, never raw JSON.
		rendered, streamedText := renderHarnessStreamLine(line)
		if streamedText {
			// Assistant text usually arrives one delta per token. Persisting each
			// delta as its own log line would flood the terminal, so accumulate
			// them and keep the buffer truthful for the completion fallback.
			batchMu.Lock()
			assistantText.WriteString(rendered)
			readableLog.WriteString(rendered)
			batchMu.Unlock()
			atomic.AddInt64(&streamed, 1)
			return
		}
		line = rendered
		if strings.TrimSpace(line) == "" {
			return
		}
		batchMu.Lock()
		readableLog.WriteString(line + "\n")
		batch = append(batch, line)
		size := len(batch)
		batchMu.Unlock()
		atomic.AddInt64(&streamed, 1)
		if size >= 20 {
			flushBatch()
		}
	}

	start := time.Now()
	cmdStdout, pipeErr := cmd.StdoutPipe()
	if pipeErr != nil {
		return nil, fmt.Errorf("capture harness stdout: %w", pipeErr)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start harness %s: %w", filepath.Base(binPath), err)
	}
	LowerAgentPriority(cmd.Process.Pid)
	guardrail := StartAgentMemoryGuardrail(cmdCtx, cmd.Process.Pid, AgentMaxRSSMB(), func(detail string) {
		r.streamLogLine(ctx, attemptID, "system", "Agent memory guardrail: "+detail+". Stopping this attempt to keep the shared host responsive.")
	})

	readDone := make(chan struct{})
	watchdogDone := make(chan struct{})
	go func() {
		defer close(watchdogDone)
		if idleTimeout <= 0 {
			return
		}
		ticker := time.NewTicker(idleWatchdogPollInterval(idleTimeout))
		defer ticker.Stop()
		var prevChildCPU uint64
		var lastChildCheck time.Time
		for {
			select {
			case <-readDone:
				return
			case <-cmdCtx.Done():
				return
			case <-ticker.C:
				silent := time.Since(time.Unix(0, lastProgress.Load()))
				outputSilent := time.Since(time.Unix(0, lastOutputProgress.Load()))
				if ceiling := cpuSilenceCeiling(idleTimeout); ceiling > 0 && outputSilent >= ceiling {
					stalled.Store(true)
					r.streamLogLine(ctx, attemptID, "system", fmt.Sprintf("No new work output for %v; stopping this attempt so saved progress can continue on the next one.", outputSilent.Round(time.Second)))
					cancel()
					return
				}
				if cmd.Process != nil && silent >= 15*time.Second && time.Since(lastChildCheck) >= 15*time.Second {
					lastChildCheck = time.Now()
					childCPU, childCount := descendantCPUTicks(cmd.Process.Pid)
					credit, next := childCPUCredit(prevChildCPU, childCPU, childCount)
					prevChildCPU = next
					if credit {
						touchProgress()
						continue
					}
				}
				if silent < idleTimeout {
					continue
				}
				stalled.Store(true)
				r.streamLogLine(ctx, attemptID, "system", fmt.Sprintf("No new work output for %v; stopping this attempt so saved progress can continue on the next one.", silent.Round(time.Second)))
				cancel()
				return
			}
		}
	}()

	reader := bufio.NewReaderSize(cmdStdout, 32*1024)
	// A slow harness that prints one line a minute must still appear live; the
	// batch threshold alone would hold it until exit. Tick while reading.
	flushTicker := time.NewTicker(1200 * time.Millisecond)
	defer flushTicker.Stop()
	go func() {
		for {
			select {
			case <-readDone:
				return
			case <-ctx.Done():
				return
			case <-flushTicker.C:
				flushBatch()
			}
		}
	}()
	var readErr error
	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			sawWorkOutput.Store(true)
			touchOutputProgress()
			output.WriteString(line)
			streamLine(line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
	}
	close(readDone)
	<-watchdogDone
	flushBatch()

	waitErr := cmd.Wait()
	// A machine event stream is not a result the caller can read: return the
	// readable projection so completion logging and the no-live-output fallback
	// never dump raw NDJSON into the task or the report.
	stdoutText := output.String()
	if readable := strings.TrimSpace(readableLog.String()); readable != "" {
		stdoutText = readable
	}
	exitCode := 0
	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	} else if readErr != nil {
		exitCode = 1
	}
	if waitErr != nil && stalled.Load() {
		return &agent.ExecutionResult{
			Status:        "STALLED",
			ExitCode:      exitCode,
			Stdout:        stdoutText,
			Error:         task.ProgressStalledMessage,
			Duration:      time.Since(start),
			SawWorkOutput: sawWorkOutput.Load(),
		}, nil
	}
	if detail, tripped := guardrail.Tripped(); tripped {
		return &agent.ExecutionResult{
			Status:   "FAILED",
			ExitCode: exitCode,
			Stdout:   stdoutText,
			Error:    AgentMemoryGuardrailFailure(detail),
			Duration: time.Since(start),
		}, nil
	}
	status := "SUCCESS"
	if exitCode != 0 {
		status = "FAILED"
	}
	if exitCode == 0 && readErr == nil && atomic.LoadInt64(&streamed) == 0 {
		// Extremely small runtimes may print without a trailing newline.
		if remainder := strings.TrimSpace(output.String()); remainder != "" {
			streamLine(remainder)
			flushBatch()
		}
	}
	if status == "FAILED" && cmdCtx.Err() == nil && agent.IsQuotaRefusal(stdoutText) {
		// A non-PTY harness reports a usage limit as an ordinary non-zero exit
		// with the reason on the stream (CommandCode exits 5 with a 429
		// "reached your 5-hour usage limit" run_error). Treating that as a plain
		// failure cooled down nothing: the account stayed "verified", every
		// follow-up attempt relaunched into the same wall, and the room showed
		// a run of provider failures with no cause. Classify it as quota so the
		// caller cools the route down and names the reset instead.
		result := &agent.ExecutionResult{
			Status:   "QUOTA_LIMITED",
			ExitCode: 75,
			Stdout:   stdoutText,
			Error:    "Provider quota is limited.",
			Duration: time.Since(start),
		}
		if _, reset, ok := agent.ParseProviderQuotaResetDuration(stdoutText); ok && reset != "" {
			result.Error += " Resets in " + reset + "."
		}
		return result, nil
	}
	return &agent.ExecutionResult{
		Status:        status,
		ExitCode:      exitCode,
		Stdout:        stdoutText,
		Duration:      time.Since(start),
		SawWorkOutput: sawWorkOutput.Load(),
	}, nil
}

// sanitizeTerminalTranscript turns a raw PTY transcript into text fit for a
// report: control sequences removed, trailing blanks trimmed. Screen-addressed
// TUIs emit cursor movement and colour frames that are meaningless outside a
// terminal.
func sanitizeTerminalTranscript(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	probe := &ptyDiagnosticCollector{}
	lines, _ := probe.Feed(raw)
	if extra := probe.Flush(); len(extra) > 0 {
		lines = append(lines, extra...)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
