package server

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

func (s *Server) publishInbox(room string) {
	s.invalidateTaskCounts()
	if s.roomEventBroker != nil {
		s.roomEventBroker.Broadcast(room, "inbox.updated", nil)
	}
	s.notifyInboxProcess(room)
}
func (s *Server) kickInboxRoom(room string) {
	if !s.executesInbox() || s.inboxStopping.Load() {
		return
	}
	if _, loaded := s.inboxWorkers.LoadOrStore(room, true); loaded {
		return
	}
	go func() { defer s.inboxWorkers.Delete(room); s.drainInboxRoom(room) }()
}

// StartInboxDispatcher resumes accepted queued work after a service restart.
// Claimed/running work is never replayed; its durable deadline yields interrupted.
func (s *Server) StartInboxDispatcher(ctx context.Context) {
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		scan := func() {
			if s.cfg == nil || s.cfg.InboxExecutionRole != "worker" {
				if s.taskSvc != nil {
					if s.terminalManager != nil {
						for _, session := range s.terminalManager.ActiveSessions() {
							history := s.terminalManager.GetTaskHistory(session.TaskID())
							if len(history) == 0 {
								continue
							}
							latest := history[len(history)-1]
							if latest.SessionID == session.ID() && latest.AttemptID != "" && latest.Status == "running" {
								if err := s.taskSvc.RenewLocalAttemptLease(ctx, latest.AttemptID); err != nil {
									log.Print("local attempt heartbeat unavailable")
								}
							}
						}
					}
					if err := s.taskSvc.RecoverLocalAttempts(ctx); err != nil {
						log.Print("local attempt recovery unavailable")
					}
					if err := s.taskSvc.ReconcileOrphanLaunches(ctx, time.Now().UTC(), s.isTaskActiveOnHost); err != nil {
						log.Printf("[InboxLifecycle] reconcile orphan launches failed: %v", err)
					}
				}
				if s.runnerSvc != nil {
					if _, err := s.runnerSvc.ReconcileExpiredLeases(ctx); err != nil {
						log.Printf("[InboxLifecycle] reconcile expired leases failed: %v", err)
					}
				}
				s.kickTaskLaunches()
			}
			if !s.executesInbox() {
				return
			}
			if s.projectStudioRepo == nil {
				return
			}
			var roomIDs []string
			if pending, ok := s.projectStudioRepo.(db.InboxDispatchRepository); ok {
				var err error
				roomIDs, err = pending.ListInboxDispatchRooms(ctx, time.Now().UTC())
				if err != nil {
					log.Print("Inbox dispatch discovery unavailable")
					return
				}
			} else {
				rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
				if err != nil {
					return
				}
				for _, room := range rooms {
					roomIDs = append(roomIDs, room.ID)
				}
			}
			for _, roomID := range roomIDs {
				if ctx.Err() != nil {
					return
				}
				s.kickInboxRoom(roomID)
			}
			// Chat-turn dispatch above is cheap and stays on the 5s tick. The
			// task-history reconciliation below re-fetches every managed task
			// (GetTaskDetail per candidate) and can take longer than the tick, so
			// running it back-to-back pinned a worker at ~60% CPU. Real delivery
			// is event-kicked (onRunnerAttemptCompleted, OnTaskCompleted); this
			// periodic pass is only a safety net, so it runs on a slower cadence.
			if s.inboxReconcileDue(time.Now().Unix()) {
				s.kickInboxTaskUpdates(ctx)
			}
		}
		scan()
		for {
			select {
			case <-ctx.Done():
				s.inboxStopping.Store(true)
				s.cancelGitHubDeviceOwner("")
				s.cancelCodexDeviceJobs()
				s.inboxCancels.Range(func(_, v any) bool { v.(context.CancelFunc)(); return true })
				return
			case <-tick.C:
				scan()
			}
		}
	}()
}

// inboxReconcileInterval bounds the periodic (safety-net) delivery scan. Event
// kicks on attempt/task completion deliver immediately; this only caps how often
// the backstop re-reads the full managed-task history. It was previously tied to
// the 5s dispatch tick, and because a scan can take longer than 5s it ran
// back-to-back and pinned a worker near 60% CPU.
const inboxReconcileInterval = 30

func (s *Server) inboxReconcileDue(now int64) bool {
	due := s.inboxReconcileNext.Load()
	if due > now {
		return false
	}
	return s.inboxReconcileNext.CompareAndSwap(due, now+inboxReconcileInterval)
}

// Historical result inspection must not hold up accepted Inbox turns. Only one
// delivery scan runs at a time, independently of the bounded chat worker slots.
func (s *Server) kickInboxTaskUpdates(parent context.Context) {
	const key = "__inbox_task_updates"
	if !s.executesInbox() || s.inboxStopping.Load() || s.disableBackgroundInboxUpdates.Load() {
		return
	}
	if _, loaded := s.inboxWorkers.LoadOrStore(key, true); loaded {
		return
	}
	go func() {
		defer s.inboxWorkers.Delete(key)
		ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
		defer cancel()
		s.deliverInboxTaskUpdates(ctx)
	}()
}

// SetDisableBackgroundInboxUpdates allows tests to disable background asynchronous
// delivery kicks and manually control when deliverInboxTaskUpdates is run.
func (s *Server) SetDisableBackgroundInboxUpdates(disabled bool) {
	s.disableBackgroundInboxUpdates.Store(disabled)
}
func (s *Server) drainInboxRoom(room string) {
	store, ok := s.projectStudioRepo.(db.InboxLifecycleRepository)
	if !ok {
		return
	}
	// A bounded room queue prevents an unbounded number of provider jobs.
	for i := 0; i < 20; i++ {
		if s.inboxStopping.Load() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		requests, err := store.ListInboxRequests(ctx, room)
		cancel()
		if err != nil {
			return
		}
		if candidate := db.InboxAutomaticRecoveryCandidate(requests, time.Now()); candidate != nil {
			if recovery, ok := s.projectStudioRepo.(db.InboxAutoRetryRepository); ok {
				recoveryCtx, recoveryCancel := context.WithTimeout(context.Background(), 5*time.Second)
				child, fresh, recoveryErr := recovery.AutoRetryInboxRequest(recoveryCtx, room, candidate.RequestID, candidate.OwnerID)
				recoveryCancel()
				if recoveryErr == nil && fresh {
					requests = append(requests, child)
					s.publishInbox(room)
				}
			}
		}
		var next *db.InboxRequest
		for j := range requests {
			if requests[j].State == "queued" {
				if inboxCapacityWaiting(requests[j], time.Now()) {
					return
				}
				next = &requests[j]
				break
			}
		}
		if next == nil {
			return
		}
		// Coalesce: check if next is an ordinary user prompt superseded by a newer queued user prompt.
		if s.canCoalesceQueuedRequest(context.Background(), requests, *next) {
			coalesceCtx, coalesceCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = store.AppendInboxStep(coalesceCtx, room, next.RequestID, "coalesced", "Digabungkan dengan pesan terbaru dalam antrean. Pesan ini tetap disertakan secara utuh ke giliran berikutnya.")
			next.State = "completed"
			_ = store.FinishInboxRequest(coalesceCtx, *next, nil)
			coalesceCancel()
			s.publishInbox(room)
			continue
		}
		// Empty rooms and capacity backoff must not occupy provider slots while
		// reading history; otherwise scans of many idle rooms starve real work.
		select {
		case s.inboxSlots <- struct{}{}:
		default:
			return
		}
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		q, claimed, err := s.claimInboxForDispatch(ctx, store, room, next.RequestID)
		cancel()
		if err != nil || !claimed {
			<-s.inboxSlots
			return
		}
		s.runInboxRequest(store, q)
		<-s.inboxSlots
	}
}

func (s *Server) canCoalesceQueuedRequest(ctx context.Context, requests []db.InboxRequest, next db.InboxRequest) bool {
	var queued []db.InboxRequest
	hasRunning := false
	for i := range requests {
		r := &requests[i]
		if r.State == "running" || r.State == "cancelling" {
			hasRunning = true
		} else if r.State == "queued" {
			queued = append(queued, *r)
		}
	}
	if len(queued) <= 1 {
		return false
	}
	newestQueued := queued[len(queued)-1]
	if next.RequestID == newestQueued.RequestID {
		return false
	}
	// If nothing is running, the oldest queued request is the next turn to execute and must not be coalesced.
	if !hasRunning && next.RequestID == queued[0].RequestID {
		return false
	}

	newer := &newestQueued
	if isCodexReplyCheck(next) || isCodexReplyCheck(*newer) {
		return false
	}
	if next.OwnerID == "" || next.OwnerID != newer.OwnerID {
		return false
	}
	// Never coalesce task reviews or system requests
	if strings.Contains(next.RequestID, "review") || strings.Contains(next.PayloadHash, "task-review:") {
		return false
	}
	if strings.Contains(newer.RequestID, "review") || strings.Contains(newer.PayloadHash, "task-review:") {
		return false
	}
	if s.projectStudioRepo == nil {
		return false
	}
	nextMsg, err := s.projectStudioRepo.GetMessageByID(ctx, next.MessageID)
	if err != nil || nextMsg == nil || nextMsg.AuthorType != "user" {
		return false
	}
	if _, review := inboxArchiveReviewCommand(nextMsg.Content); review || strings.Contains(nextMsg.Content, "\"approval\":") || decodeInboxPlanDecision(nextMsg.Content) != nil {
		return false
	}
	if len(s.inboxAttachmentPaths(ctx, next)) > 0 {
		return false
	}
	newerMsg, err := s.projectStudioRepo.GetMessageByID(ctx, newer.MessageID)
	if err != nil || newerMsg == nil || newerMsg.AuthorType != "user" {
		return false
	}
	if _, review := inboxArchiveReviewCommand(newerMsg.Content); review || strings.Contains(newerMsg.Content, "\"approval\":") || decodeInboxPlanDecision(newerMsg.Content) != nil {
		return false
	}
	return true
}

// applyInboxReplyActions dispatches a coordinator reply to the single
// application action it carries. The delegation invariant lives here: a
// cuan-delegate block must be executed (or honestly rejected) by
// applyInboxDelegation before any other action handler runs, whichever other
// action fence the reply also carries. Letting a higher-priority handler win
// would silently drop the delegation instruction and ship its claim with no
// stored task behind it. A reply that claims delegation but carries no
// cuan-delegate block likewise goes through applyInboxDelegation so the
// claim is reported as a failure instead of being shipped by another handler.
func (s *Server) applyInboxReplyActions(ctx context.Context, q db.InboxRequest, output string, step func(kind, text string)) string {
	if strings.Contains(output, "```cuan-delegate") {
		if step != nil {
			step("delegation", "Preparing the approved work.")
		}
		return s.applyInboxDelegation(ctx, q, output)
	}
	if strings.Contains(output, "```cuan-memory") {
		return s.applyInboxContactMemory(ctx, q, output)
	} else if strings.Contains(output, "```cuan-credential") {
		return s.applyInboxContactCredential(ctx, q, output)
	} else if strings.Contains(output, "```cuan-task-cancel") {
		return s.applyInboxTaskCancel(ctx, q, output)
	} else if strings.Contains(output, "```cuan-task-reopen") {
		return s.applyInboxTaskReopen(ctx, q, output)
	} else if strings.Contains(output, "```cuan-task-close") {
		return s.applyInboxTaskClose(ctx, q, output)
	} else if strings.Contains(output, "```cuan-resource-grant") {
		return s.applyInboxResourceGrant(ctx, q, output)
	} else if strings.Contains(output, "```cuan-task-link") {
		return s.applyInboxTaskLink(ctx, q, output)
	} else if strings.Contains(output, "```cuan-schedule") {
		return s.applyInboxSchedule(ctx, q, output)
	} else if strings.Contains(output, "```cuan-project") {
		return s.applyInboxProject(ctx, q, output)
	} else if strings.Contains(output, "```cuan-skill") {
		return s.applyInboxSkill(ctx, q, output)
	} else if strings.Contains(output, "```cuan-team") {
		return s.applyInboxTeam(ctx, q, output)
	} else if strings.Contains(output, "```cuan-brain") {
		return s.applyInboxBrain(ctx, q, output)
	} else if strings.Contains(output, "```cuan-brand-memory") {
		return s.applyInboxBrandMemory(ctx, q, output)
	}
	return s.applyInboxDelegation(ctx, q, output)
}

func (s *Server) trackInboxRequestCancellation(ctx context.Context, cancel context.CancelFunc, store db.InboxLifecycleRepository, q db.InboxRequest) func() {
	key := q.RoomID + ":" + q.RequestID
	s.inboxCancels.Store(key, cancel)
	// Detect cancellation by another server as well as local cancellation.
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				check, c := context.WithTimeout(ctx, 2*time.Second)
				state, err := store.GetInboxRequestState(check, q.RoomID, q.RequestID)
				c()
				if err != nil {
					continue
				}
				if state != "" && state != "running" {
					cancel()
					return
				}
			}
		}
	}()
	return func() {
		s.inboxCancels.Delete(key)
		cancel()
	}
}

func (s *Server) runInboxRequest(store db.InboxLifecycleRepository, q db.InboxRequest) {
	lifecycleTimeout := 16 * time.Minute
	if v := os.Getenv("INBOX_LIFECYCLE_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			lifecycleTimeout = d
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), inboxRequestExecutionDeadline(time.Now(), q.Deadline, lifecycleTimeout))
	ctx = context.WithValue(ctx, inboxRequestTraceKey{}, inboxRequestTrace{RequestID: q.RequestID, RoomID: q.RoomID, AgentID: q.AgentID})
	ctx = context.WithValue(ctx, tasteMemberKey{}, q.OwnerID)
	sourceMessage, sourceErr := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if sourceErr == nil && sourceMessage != nil && sourceMessage.AuthorType == "user" && sourceMessage.AuthorID == "operator_user" && decodeRegenerateReplyID(sourceMessage.Content) != "" {
		ctx = context.WithValue(ctx, inboxRegenerateReplyKey{}, true)
	}
	handoffPersistenceRetry := false
	ctx = context.WithValue(ctx, inboxHandoffPersistenceKey{}, &handoffPersistenceRetry)
	reviewRefresh := false
	ctx = context.WithValue(ctx, inboxReviewRefreshKey{}, &reviewRefresh)
	if db.InboxRetryNeedsReconciliation(q) {
		ctx = context.WithValue(ctx, inboxRetryReconcileKey{}, true)
	}
	if s.inboxStopping.Load() && (s.cfg == nil || s.cfg.InboxExecutionRole != "worker") {
		cancel()
	}
	untrack := s.trackInboxRequestCancellation(ctx, cancel, store, q)
	defer untrack()
	reqKey := q.RoomID + ":" + q.RequestID
	interruptible := &atomic.Bool{}
	s.inboxInterruptible.Store(reqKey, interruptible)
	defer func() {
		interruptible.Store(false)
		s.inboxInterruptible.Delete(reqKey)
		s.inboxSuperseded.Delete(reqKey)
	}()
	step := func(kind, text string) {
		eventCtx, eventCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer eventCancel()
		if err := store.AppendInboxStep(eventCtx, q.RoomID, q.RequestID, kind, text); err == nil {
			s.publishInbox(q.RoomID)
		} else {
			// Recovery must never infer safety from a silently incomplete trace.
			// Stop this execution; the existing unknown-outcome path preserves
			// its message and requires reconciliation rather than replay.
			log.Printf("inbox stage persistence failed room=%s request=%s kind=%s", q.RoomID, q.RequestID, kind)
			cancel()
		}
	}
	step("accepted", "Message received.")
	ctx = withInboxRequestFailedAccounts(ctx)
	recoveryPolicy := "safe-reply-v1"
	// Opt in only new authenticated operator turns, never visitor or retry turns.
	if isCodexReplyCheck(q) {
		recoveryPolicy = codexReplyCheckKind
	} else if len(q.Steps) == 0 || (q.Steps[0].Kind != "retry" && q.Steps[0].Kind != "retry_auto" && q.Steps[0].Kind != "retry_reconcile") {
		if sourceErr == nil && sourceMessage != nil && sourceMessage.RoomID == q.RoomID && sourceMessage.AuthorType == "user" && sourceMessage.AuthorID == "operator_user" && q.OwnerID != "" {
			recoveryPolicy = "safe-reply-timeout-reconcile-v2"
		}
	}
	step("recovery_policy", recoveryPolicy)
	q.State = "completed"
	q.SafeError = ""
	var topicTitle string
	var reply *db.ProjectMessage
	postDoneHook := s.isInboxPostDoneRequest(ctx, q)
	postDoneSkip := false
	if isCodexReplyCheck(q) {
		reply, q.SafeError = s.runCodexReplyCheck(ctx, q, step)
	} else if nativeReply, nativeErr, handled := s.runNativeInboxPlan(ctx, store, q, step); handled {
		reply, q.SafeError = nativeReply, nativeErr
	} else if opt, ok := s.inboxSelectedPromptChoiceOption(ctx, q); ok && opt.ID == nextOptionsStopID {
		step("prompt_stop", "Conversation closed by owner choice.")
		now := time.Now().UTC()
		resolvedAt := now.Add(time.Millisecond)
		if err := s.projectStudioRepo.SetRoomResolved(ctx, q.RoomID, &resolvedAt); err != nil {
			q.SafeError = "Gagal menutup percakapan."
		} else {
			name := db.DefaultAgentHandle
			if s.agentRepo != nil {
				if registered, err := s.runtimeAgent(ctx, q.AgentID); err == nil && registered != nil {
					name = registered.Name
				}
			}
			closing := "Siap, kita cukupkan di sini ya."
			if strings.TrimSpace(opt.Label) == nextOptionsStopLabelEN || strings.TrimSpace(opt.Label) == nextOptionsResolveLabelEN {
				closing = "Got it, we'll stop here."
			}
			reply = &db.ProjectMessage{ID: q.ReplyID, RoomID: q.RoomID, AuthorType: "agent", AuthorID: q.AgentID, AuthorName: name, Content: closing, ReplyToID: &q.MessageID, CreatedAt: now, UpdatedAt: now}
		}
	} else if opt, ok := s.inboxSelectedPromptChoiceOption(ctx, q); ok && s.isStructuredPromptChoice(ctx, q, opt) {
		if structuredReply, structuredErr, handled := s.handleStructuredPromptChoiceAction(ctx, q, opt); handled {
			step("prompt_action", "Handled structured prompt option: "+opt.ID)
			reply, q.SafeError = structuredReply, structuredErr
		}
	} else if saved, ok := s.acceptedCustomerReplyResult(ctx, q, s.inboxReviewedTask(ctx, q)); ok {
		step("accepted_draft", "Using the customer reply from the accepted review.")
		name := db.DefaultAgentHandle
		if s.agentRepo != nil {
			if registered, err := s.runtimeAgent(ctx, q.AgentID); err == nil && registered != nil {
				name = registered.Name
			}
		}
		now := time.Now().UTC()
		reply = &db.ProjectMessage{ID: q.ReplyID, RoomID: q.RoomID, AuthorType: "agent", AuthorID: q.AgentID, AuthorName: name, Content: deduplicateWorkLinks(s.applyInboxReviewEvaluation(ctx, q, saved)), ReplyToID: &q.MessageID, CreatedAt: now, UpdatedAt: now}
		s.RecordMessageGrounding(q.ReplyID, s.ActiveBrandGroundingTastesForOwner(q.OwnerID))
	} else if q.AgentID != "" {
		if q.OwnerID == "" {
			q.SafeError = "Owner identity is unavailable. The message was not rerun."
		} else if s.agentRepo == nil {
			q.SafeError = "Agent list is unavailable."
		} else {
			registered, err := s.runtimeAgent(ctx, q.AgentID)
			if err != nil || registered == nil || !registered.Enabled {
				if allAgents, lErr := s.agentRepo.ListAgents(ctx, db.AgentFilter{}); lErr == nil {
					for _, a := range allAgents {
						if a.Enabled {
							copyAgent := a
							registered = &copyAgent
							break
						}
					}
				}
				if registered == nil {
					registered = &db.Agent{
						ID:      q.AgentID,
						Name:    db.DefaultAgentHandle,
						Harness: "agy",
						Enabled: true,
						Status:  db.AgentStatusActive,
					}
				}
			}
			if registered == nil || !registered.Enabled {
				q.SafeError = "The agent is unavailable or disabled. Your message is still saved."
			} else {
				status := agent.LegacyConnectionVerification(q.OwnerID, registered.ID, registered.ConnectionID).State
				if profile, e := agent.ProviderAccountForConnection(q.OwnerID, registered.ID, registered.ConnectionID); e == nil && profile != nil {
					status = profile.State
				} else if strings.HasPrefix(registered.ConnectionID, "conn_profile_") {
					if conn, e := s.agentRepo.GetConnectionByID(ctx, registered.ConnectionID); e == nil && conn != nil {
						if profile, e := agent.ProviderAccountForConnection(q.OwnerID, registered.ID, conn.ID); e == nil && profile != nil {
							status = profile.State
						}
					}
				} else if registered.ID == db.AgentIDCuan || registered.Name == db.DefaultAgentHandle || registered.Name == "@cuan" {
					if _, healthy, err := agent.ResolveHealthyAccountProfile(q.OwnerID); err == nil && healthy != nil {
						status = healthy.State
					}
				}
				home, err := s.ownedAgentProfileHome(ctx, q.OwnerID, registered)
				if err != nil {
					q.SafeError = "The agent connection is not ready. Check its sign-in status."
				} else {
					turn, err := s.prepareInboxTurnContext(ctx, q)
					if err != nil {
						q.SafeError = "Could not read conversation context. Your message is saved."
					} else {
						prompt, workspace := turn.Prompt, turn.Workspace
						step("context", "Project context checked for analysis.")
						var output, failure string
						snapshotReview := turn.Review
						if turn.PostDone {
							if prompt == "" {
								postDoneSkip = true
							} else {
								step("post_done_hook", "Evaluating completed work against conversation intent.")
								inferenceCtx := context.WithValue(ctx, inboxPostDoneKey{}, true)
								if turn.PostDoneTask != nil {
									inferenceCtx = context.WithValue(inferenceCtx, inboxPostDoneTaskKey{}, turn.PostDoneTask)
								}
								output, failure = s.executeInboxWithFailoverReq(inferenceCtx, inboxFailoverRequest{Owner: q.OwnerID, Registered: registered, Prompt: prompt, Home: home, Limited: status == "quota_limited", Step: step})
							}
						} else if db.InboxRetryNeedsReconciliation(q) {
							step("reconciliation", "Checking the saved message against current recorded state without replaying earlier actions.")
							reconcileCtx := context.WithValue(ctx, inboxRetryReconcileKey{}, true)
							attachments := s.inboxAttachmentPaths(ctx, q)
							output, failure = s.executeInboxWithFailoverReq(reconcileCtx, inboxFailoverRequest{Owner: q.OwnerID, Registered: registered, Prompt: prompt, Home: home, Limited: status == "quota_limited", Step: step, Attachments: attachments})
						} else {
							if autoDelegation, ok := s.inboxAutoDelegationPrompt(ctx, q); ok {
								step("auto_delegation", "Advancing to the next approved phase automatically.")
								output = autoDelegation
							} else {
								inferenceCtx := inboxWorkInferenceContext(ctx, turn)
								if turn.SlashCommand != "" {
									inferenceCtx = context.WithValue(inferenceCtx, inboxSlashCommandKey{}, turn.SlashCommand)
									if spec, ok := poSlashCommands[turn.SlashCommand]; ok {
										step(spec.stepKey, spec.stepMsg)
									}
								}
								if turn.DirectWork {
									step("work_intake", "Preparing the requested project task directly from the conversation.")
								}
								if snapshot := prompt; snapshotReview {
									inferenceCtx = context.WithValue(ctx, inboxTaskReviewKey{}, true)
									reviewedTask := s.inboxReviewedTask(ctx, q)
									if reviewedTask != nil {
										inferenceCtx = context.WithValue(inferenceCtx, inboxTaskReviewDetailKey{}, reviewedTask)
									}
									if isCustomerReplyDelivery(q, reviewedTask) {
										inferenceCtx = context.WithValue(inferenceCtx, inboxCustomerReplyKey{}, true)
									}
									snapshotReview = true
									prompt = snapshot
									if snapshot == "" {
										output = s.inboxStaleReviewOutcome(ctx, q)
										snapshotReview = false
									} else if handoff, ready := s.inboxCodeVerificationHandoff(ctx, q); ready {
										step("source_verification_handoff", "Routing the tested developer commit to independent verification.")
										output = handoff
									} else if handoff, ready := s.inboxNativeCheckHandoff(ctx, q); ready {
										step("native_check_correction", "Routing the recorded test failure to developer correction without another model decision.")
										output = handoff
									} else if handoff, ready := s.inboxArtifactVerificationHandoff(ctx, q); ready {
										step("verification_handoff", "Routing delivered files to independent verification.")
										output = handoff
									}
								}
								if output == "" {
									attachments := s.inboxAttachmentPaths(ctx, q)
									if snapshotReview {
										attachments = s.inboxReviewImagePaths(ctx, q)
										if inferenceCtx.Value(inboxCustomerReplyKey{}) == true {
											attachments = nil
										}
									}
									// Only ordinary side-effect-free chat inference may be interrupted
									// when the Owner sends a follow-up message; task actions, reviews,
									// approvals, and prompt choices always finish undisturbed.
									_, isPromptChoice := s.inboxSelectedPromptChoiceOption(ctx, q)
									canAutoInterrupt := !postDoneHook && !turn.PostDone && !snapshotReview && !turn.DirectWork &&
										!db.InboxRetryNeedsReconciliation(q) && !isCodexReplyCheck(q) && !isPromptChoice &&
										(sourceMessage == nil || (decodeInboxPlanDecision(sourceMessage.Content) == nil && decodeRegenerateReplyID(sourceMessage.Content) == ""))
									if canAutoInterrupt {
										interruptible.Store(true)
									}
									output, failure = s.executeInboxWithFailoverReq(inferenceCtx, inboxFailoverRequest{Owner: q.OwnerID, Registered: registered, Prompt: prompt, Home: home, Workspace: workspace, Limited: status == "quota_limited", Step: step, Attachments: attachments})
									interruptible.Store(false)
								}
							}
						}
						output, topicTitle = extractTopicTitle(output)
						if results, searched, searchErr := s.inboxMemorySearchResults(ctx, q, output); searched {
							if searchErr != nil {
								output = searchErr.Error()
							} else {
								step("contact_search", "Searching saved contact notes.")
								if emptyMemorySearch(results) {
									output = s.inboxMemorySearchFallback(ctx, q, true)
									failure = ""
								} else {
									answerCtx, answerCancel := context.WithTimeout(ctx, 45*time.Second)
									answerCtx = context.WithValue(answerCtx, inboxAnswerOnlyKey{}, true)
									answerStep := func(kind, text string) {
										step(kind, text)
										if strings.HasPrefix(kind, "runtime_tool_") {
											answerCancel()
										}
									}
									answerPrompt, contextErr := s.inboxContext(ctx, q)
									if contextErr == nil {
										output, failure = s.executeInboxWithFailoverReq(answerCtx, inboxFailoverRequest{Owner: q.OwnerID, Registered: registered, Prompt: answerPrompt + results, Home: home, Step: answerStep})
									}
									answerCancel()
									if contextErr != nil || output == "" || strings.Contains(output, "```cuan-") {
										output = s.inboxMemorySearchFallback(ctx, q, false)
										failure = ""
									}
								}
							}
						}
						if clean, suggestion := extractTopicTitle(output); suggestion != "" {
							output, topicTitle = clean, suggestion
						} else {
							output = clean
						}
						if !db.InboxRetryNeedsReconciliation(q) && s.inboxReviewedTask(ctx, q) == nil && output == "" && ctx.Err() == nil && (strings.Contains(strings.ToLower(failure), "tool permission") || strings.Contains(strings.ToLower(failure), "action outside the chat workflow") || strings.Contains(strings.ToLower(failure), "could not be validated") || strings.Contains(strings.ToLower(failure), "tool budget")) {
							step("response_recovery", "A tool or validation issue occurred. Answering directly from conversation context with structured actions.")
							// The recovery stage budget is applied inside
							// executeInboxCLIWithSafety (inboxToolFreeContext), keyed on
							// this turn context. Do not pre-wrap a deadline here: the
							// wrapped context becomes the stage's parent, so a stage
							// timeout is indistinguishable from turn death and the
							// failure stays pinned instead of failing over to another
							// brain (production room 1e3e6943: recovery killed at 117s
							// with the backup route unused).
							directCtx := context.WithValue(ctx, inboxCoordinatorDirectKey{}, true)
							directCtx = context.WithValue(directCtx, inboxSchemaRetryKey{}, true)
							turnCtx, contextErr := s.prepareInboxTurnContext(directCtx, q)
							if contextErr == nil {
								directCtx = inboxWorkInferenceContext(directCtx, turnCtx)
								attachments := s.inboxTargetAttachmentPaths(ctx, q)
								recOutput, recFailure := s.executeInboxWithFailoverReq(directCtx, inboxFailoverRequest{Owner: q.OwnerID, Registered: registered, Prompt: turnCtx.Prompt, Home: home, Workspace: turnCtx.Workspace, Step: step, Attachments: attachments})
								if recOutput != "" {
									output = recOutput
									failure = ""
									if clean, suggestion := extractTopicTitle(output); suggestion != "" {
										output, topicTitle = clean, suggestion
									} else {
										output = clean
									}
								} else if recFailure != "" {
									failure = recFailure
								}
							}
						}
						if snapshotReview {
							if output != "" {
								output = s.applyInboxReviewEvaluation(ctx, q, output)
							} else if s.cfg != nil && s.cfg.Environment == "testing" {
								output = s.applyInboxReviewEvaluation(ctx, q, "")
								failure = ""
							}
						}
						if postDoneSkip {
							reply = nil
						} else if output == "" {
							if failure == "" {
								failure = "Provider did not return a useful reply. Your message is saved."
							}
							log.Printf("inbox provider failed room=%s request=%s agent=%s", q.RoomID, q.RequestID, registered.ID)
							q.SafeError = failure
						} else {
							if turn.PostDone {
								output = s.finalizeInboxPostDoneOutput(ctx, q, turn.PostDoneTask, output)
							} else if !snapshotReview {
								output = s.applyInboxReplyActions(ctx, q, output, step)
							}
							output = deduplicateWorkLinks(output)
							if snapshotReview {
								output = s.addCustomerClarificationDraft(ctx, q, output)
								output = s.attachReviewedTaskImages(ctx, q, output)
							}
							now := time.Now().UTC()
							// Internal verification/retry transitions are orchestration
							// state, not the owner's result. Keep them in task activity
							// history instead of publishing a chat bubble, which would
							// also become the Inbox preview and a push notification.
							if output == "" {
								reply = nil
							} else if snapshotReview && !isFailedReviewLaunchNotice(output) && s.isInternalReviewTransition(ctx, q) {
								s.recordInternalReviewTransition(ctx, q, output)
								output = ""
								reply = nil
							} else if shouldSkipDuplicateInboxReply(ctx, s.projectStudioRepo, q.RoomID, q.MessageID, output, snapshotReview) {
								reply = nil
							} else {
								reply = &db.ProjectMessage{ID: q.ReplyID, RoomID: q.RoomID, AuthorType: "agent", AuthorID: registered.ID, AuthorName: registered.Name, Content: output, ReplyToID: &q.MessageID, CreatedAt: now, UpdatedAt: now}
								s.RecordMessageGrounding(q.ReplyID, s.ActiveBrandGroundingTastesForOwner(q.OwnerID))
							}
						}
					}
				}
			}
		}
	}
	if handoffPersistenceRetry {
		q.SafeError = inboxHandoffPersistenceWaiting
		reply = nil
	}
	if reviewRefresh {
		q.SafeError = inboxReviewRefreshWaiting
		reply = nil
	}
	if q.SafeError != "" {
		q.State = "failed"
		if !postDoneHook && (q.SafeError == inboxQuotaNoBackup || q.SafeError == inboxHandoffPersistenceWaiting || q.SafeError == inboxReviewProviderWaiting || q.SafeError == inboxReviewRefreshWaiting) && inboxCapacityRetryAllowed(q.Steps) {
			q.State = "queued"
			q.Deadline = time.Now().Add(24 * time.Hour)
		} else if q.SafeError == inboxQuotaNoBackup {
			q.SafeError = "AI capacity is still unavailable. Your message is saved; retry when you are ready."
		} else if q.SafeError == inboxReviewProviderWaiting {
			q.SafeError = "Layanan pemeriksaan masih belum tersedia saat ini. Hasil pekerjaan tersimpan aman; pemeriksaan belum selesai."
		} else if q.SafeError == inboxHandoffPersistenceWaiting {
			q.SafeError = "Serah terima hasil belum dapat disimpan. Hasil tetap tersedia; penerimaan belum dikonfirmasi."
		} else if q.SafeError == inboxReviewRefreshWaiting {
			q.SafeError = "Konteks pemeriksaan sedang diperbarui. Hasil pekerjaan tersimpan aman."
		}
	}
	step("persistence", "Saving the final conversation state.")
	if ctx.Err() != nil {
		if _, superseded := s.inboxSuperseded.LoadAndDelete(reqKey); superseded && !s.inboxStopping.Load() {
			q.State = "completed"
			q.SafeError = ""
			reply = nil
			step("coalesced", "Diinterupsi karena ada pesan baru. Pesan ini ikut dibaca di giliran berikutnya.")
		} else {
			q.State = "interrupted"
			q.ExecutionTimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded) && !s.inboxStopping.Load()
			q.SafeError = "The process was interrupted or timed out. The provider's result is unknown. The request was not rerun."
			reply = nil
		}
	}
	save, c := context.WithTimeout(context.Background(), 5*time.Second)
	defer c()
	if err := store.FinishInboxRequest(save, q, reply); err != nil {
		log.Printf("inbox terminal persistence failed room=%s request=%s", q.RoomID, q.RequestID)
	} else {
		if reply != nil && q.SafeError == "" && q.State == "completed" {
			s.updateAgentTopicTitle(save, q, topicTitle)
		}
		if reply != nil && q.SafeError == "" && reply.AuthorID != "cuan_work_review" && reply.AuthorType != "system" {
			_, approvalTitle := splitInboxApproval(reply.AuthorType, reply.Content)
			if approvalTitle != "" {
				s.DispatchAgentUpdatePush(save, q.RoomID, reply.ID, reply.AuthorName, reply.Content, true)
			} else if q.State == "completed" && !isIntermediateRunnerMessage(reply.AuthorName, reply.Content) {
				s.DispatchAgentUpdatePush(save, q.RoomID, reply.ID, reply.AuthorName, reply.Content, false)
			}
		}
	}
	if postDoneHook && !postDoneSkip && (q.State != "completed" || q.SafeError != "" || reply == nil) {
		s.fallbackPostDoneCompletionMessage(context.WithoutCancel(ctx), q)
	}
	s.publishInbox(q.RoomID)
}

func (s *Server) supersedeInterruptibleInboxTurn(ctx context.Context, store db.InboxRequestRepository, roomID, newReqID, newMessageID, newText string) bool {
	if s == nil || store == nil || roomID == "" || newReqID == "" {
		return false
	}
	if decodeInboxPlanDecision(newText) != nil || decodeRegenerateReplyID(newText) != "" {
		return false
	}
	if _, isChoice := s.inboxSelectedPromptChoiceOption(ctx, db.InboxRequest{RoomID: roomID, MessageID: newMessageID}); isChoice {
		return false
	}
	requests, err := store.ListInboxRequests(ctx, roomID)
	if err != nil {
		return false
	}
	interrupted := false
	for _, req := range requests {
		if req.State != "running" || req.RequestID == newReqID {
			continue
		}
		key := roomID + ":" + req.RequestID
		rawFlag, ok := s.inboxInterruptible.Load(key)
		if !ok {
			continue
		}
		flag, ok := rawFlag.(*atomic.Bool)
		if !ok || !flag.CompareAndSwap(true, false) {
			continue
		}
		s.inboxSuperseded.Store(key, true)
		if rawCancel, ok := s.inboxCancels.Load(key); ok {
			if cancel, ok := rawCancel.(context.CancelFunc); ok && cancel != nil {
				cancel()
				interrupted = true
				log.Printf("[inbox] room=%s superseded in-flight chat req=%s for new req=%s", roomID, req.RequestID, newReqID)
			}
		} else {
			s.inboxSuperseded.Delete(key)
		}
	}
	return interrupted
}

// Note: handleCancelInboxRequest, handleInboxStream, inboxLinkedTasks,
// and projectInboxTaskReviews have been extracted to inbox_stream.go.
// inboxContext, extractEnvKeys, and inboxActiveProjectAndTaskContext
// have been extracted to inbox_context.go.

// A durable queued request can wait for capacity without creating another
// message, task or provider session. Cancellation remains available while waiting.
func inboxCapacityWaiting(q db.InboxRequest, now time.Time) bool {
	if q.State != "queued" || (q.SafeError != inboxQuotaNoBackup && q.SafeError != inboxHandoffPersistenceWaiting && q.SafeError != inboxReviewProviderWaiting && q.SafeError != inboxReviewRefreshWaiting) {
		return false
	}
	for i := len(q.Steps) - 1; i >= 0; i-- {
		if q.Steps[i].Kind == "finished" {
			return now.Sub(q.Steps[i].At) < inboxCapacityRetryDelay(q.Steps)
		}
	}
	return false
}

// Keep transient provider waits recoverable, but stop after five complete
// capacity-wait cycles. The durable request can then be retried by the owner
// once a provider is available instead of waking every five minutes for a day.
func inboxCapacityRetryAllowed(steps []db.InboxStep) bool {
	finished := 0
	for _, step := range steps {
		if step.Kind == "finished" {
			finished++
		}
	}
	return finished < 5
}

// Bounded exponential backoff avoids repeatedly probing an exhausted pool.
// A new durable request still starts immediately; uncertain work is never replayed.
func inboxCapacityRetryDelay(steps []db.InboxStep) time.Duration {
	delay := 30 * time.Second
	attempts := 0
	for _, step := range steps {
		if step.Kind != "finished" {
			continue
		}
		attempts++
		if attempts > 1 {
			delay *= 2
		}
		if delay >= 5*time.Minute {
			return 5 * time.Minute
		}
	}
	return delay
}

// shouldSkipDuplicateInboxReply prevents redundant identical bubbles and double-posting
// between Scrum Engine completion delivery and snapshot review evaluations.
func shouldSkipDuplicateInboxReply(ctx context.Context, repo db.ProjectStudioRepository, roomID, replyToMsgID, output string, snapshotReview bool) bool {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" || repo == nil || roomID == "" {
		return false
	}
	msgs, err := repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil || len(msgs) == 0 {
		return false
	}

	var taskRef string
	if matches := workLink.FindStringSubmatch(trimmed); len(matches) == 2 {
		taskRef = matches[0]
	}
	isDoneOutput := taskRef != "" && (strings.Contains(trimmed, "Pekerjaan telah selesai") ||
		strings.Contains(trimmed, "Hasil pekerjaan memenuhi kriteria") ||
		strings.Contains(trimmed, "Draf balasan"))
	outputHasDraft := strings.Contains(trimmed, "Draf balasan")

	start := len(msgs) - 8
	if start < 0 {
		start = 0
	}
	for i := len(msgs) - 1; i >= start; i-- {
		m := msgs[i]
		if m.AuthorType != "agent" && m.AuthorType != "system" {
			continue
		}
		existing := strings.TrimSpace(m.Content)
		if existing == trimmed {
			// Same text only means the same answer when it answers the same message.
			// A task-linked reply used to be dropped purely because an earlier
			// identical bubble referenced the same task, so a new owner turn could
			// finish with no reply at all. Only a snapshot review (which re-renders
			// one saved result) or the exact same reply target may be suppressed.
			sameTarget := replyToMsgID != "" && m.ReplyToID != nil && *m.ReplyToID == replyToMsgID
			if snapshotReview || sameTarget {
				return true
			}
		}
		if snapshotReview && isDoneOutput && strings.Contains(existing, taskRef) {
			alreadyCompleted := strings.Contains(existing, "Hasil pekerjaan memenuhi kriteria") ||
				strings.Contains(existing, "Pekerjaan telah selesai") ||
				strings.Contains(existing, "Pekerjaan ditandai selesai") ||
				strings.Contains(existing, "Draf balasan")
			if alreadyCompleted && (!outputHasDraft || strings.Contains(existing, "Draf balasan")) {
				return true
			}
		}
	}
	return false
}
