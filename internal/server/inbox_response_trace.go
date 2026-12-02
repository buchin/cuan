package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/db"
)

// Record contract loss before deterministic recovery or acceptance guards can
// replace the model decision. Do not archive response text or inspection prose.
func traceInboxReviewContract(q db.InboxRequest, responseBytes int, structuredValid, parsed bool, decision inboxReviewEvaluation) {
	if q.RequestID == "" {
		return
	}
	record := struct {
		RequestID        string `json:"request_id"`
		RoomID           string `json:"room_id"`
		ResponseBytes    int    `json:"response_bytes"`
		StructuredValid  bool   `json:"structured_valid"`
		Parsed           bool   `json:"parsed"`
		VisualPresent    bool   `json:"visual_inspection_present"`
		Decision         string `json:"decision"`
		RemainingWork    string `json:"remaining_work"`
		RequestedOutcome string `json:"requested_outcome"`
		ManagerAction    string `json:"manager_action"`
		SourceReview     string `json:"source_review"`
	}{q.RequestID, q.RoomID, responseBytes, structuredValid, parsed, strings.TrimSpace(decision.VisualInspection) != "",
		reviewTraceEnum(decision.Decision, "pass", "revise", "blocked"),
		reviewTraceEnum(decision.RemainingWork, "none", "implementation", "verification", "publication", "external"),
		reviewTraceEnum(decision.RequestedOutcome, "completed", "unfinished", "needs_input"),
		reviewTraceEnum(decision.ManagerAction, "continue", "replan", "wait", "accept"),
		reviewTraceEnum(decision.SourceReview, "pass", "revise", "not_checked"),
	}
	raw, _ := json.Marshal(record)
	log.Printf("inbox review contract %s", raw)
}

// Model fields are untrusted strings. Only known contract enums may enter logs;
// malformed values must not turn diagnostics into a private-content archive.
func reviewTraceEnum(value string, allowed ...string) string {
	if value == "" {
		return ""
	}
	for _, candidate := range allowed {
		if value == candidate {
			return value
		}
	}
	return "unknown"
}

type inboxRequestTraceKey struct{}
type inboxProviderAccountTraceKey struct{}
type inboxRequestTrace struct{ RequestID, RoomID, AgentID string }

type inboxResponseInput struct {
	PromptBytes         int
	ContextBytes        int
	CandidateBytes      int
	ChatSessionAttached bool
	ChatSessionReason   string
	RejectionReason     *string
}

// Persist only sizes in the existing durable trace. Diagnostics must remain
// available after log rotation without archiving prompts or private model text.
func traceInboxResponseInput(step func(string, string), phase string, input inboxResponseInput) {
	if step == nil {
		return
	}
	stage := reviewTraceEnum(phase, "analysis", "format_repair", "analysis_recovery", "retry_reconciliation", "draft_regeneration", "proposal_decision", "direct_recovery", "task_review", "answer_only")
	step("response_input", fmt.Sprintf("Stage %s: prompt %d bytes; context %d bytes; repair candidate %d bytes. Byte counts are not token usage.", stage, max(0, input.PromptBytes), max(0, input.ContextBytes), max(0, input.CandidateBytes)))
}

// traceInboxExecutionMetadata persists bounded room execution metadata (harness,
// model, chat_session_attached, and any rejection reason) in the durable step trace.
func traceInboxExecutionMetadata(step func(string, string), phase, harness, model string, chatSessionAttached bool, chatSessionReason, rejectionReason string) {
	if step == nil {
		return
	}
	stage := reviewTraceEnum(phase, "analysis", "format_repair", "analysis_recovery", "retry_reconciliation", "draft_regeneration", "proposal_decision", "direct_recovery", "task_review", "answer_only")
	h := strings.TrimSpace(harness)
	if h == "" {
		h = "agy"
	}
	m := strings.TrimSpace(model)
	if m == "" {
		m = "auto"
	}
	reason := reviewTraceEnum(chatSessionReason, "attached", "session_prepare_failed", "missing_trace", "missing_room_id", "missing_request_id", "missing_owner", "auth_service_unavailable", "unsupported_harness", "mode_not_applicable")
	if reason == "" {
		reason = "unknown"
	}
	if rejectionReason != "" {
		step("execution_metadata", fmt.Sprintf("Stage %s: harness=%s model=%s chat_session_attached=%t chat_session_reason=%s rejection_reason=%s.", stage, h, m, chatSessionAttached, reason, strings.TrimSpace(rejectionReason)))
		return
	}
	step("execution_metadata", fmt.Sprintf("Stage %s: harness=%s model=%s chat_session_attached=%t chat_session_reason=%s.", stage, h, m, chatSessionAttached, reason))
}

type inboxResponseStageRecord struct {
	RequestID           string `json:"request_id"`
	RoomID              string `json:"room_id"`
	AgentID             string `json:"agent_id"`
	Stage               string `json:"stage"`
	Provider            string `json:"provider"`
	Release             string `json:"release"`
	Outcome             string `json:"outcome"`
	ElapsedMS           int64  `json:"elapsed_ms"`
	BudgetMS            int64  `json:"budget_ms,omitempty"`
	FailureKey          string `json:"failure_key,omitempty"`
	AccountID           string `json:"account_id,omitempty"`
	RequestedModel      string `json:"requested_model"`
	ChatSessionAttached bool   `json:"chat_session_attached"`
	ChatSessionReason   string `json:"chat_session_reason,omitempty"`
	RejectionReason     string `json:"rejection_reason,omitempty"`
	PromptBytes         int    `json:"prompt_bytes"`
	ContextBytes        int    `json:"context_bytes"`
	CandidateBytes      int    `json:"candidate_bytes,omitempty"`
}

// Aggregate counters survive the UI's bounded activity timeline. Field-presence
// counts describe the native contract without archiving private tool content.
func traceInboxRuntimeSummary(ctx context.Context, phase, release string, runtime *inboxRuntimeStream, reason string) {
	trace, ok := ctx.Value(inboxRequestTraceKey{}).(inboxRequestTrace)
	if !ok || trace.RequestID == "" {
		return
	}
	record := struct {
		RequestID    string `json:"request_id"`
		Stage        string `json:"stage"`
		Release      string `json:"release"`
		Reason       string `json:"reason,omitempty"`
		ToolCalls    int    `json:"tool_calls"`
		ToolFailures int    `json:"tool_failures"`
		DetailEvents int    `json:"tool_detail_events"`
		InputEvents  int    `json:"tool_input_events"`
		OutputEvents int    `json:"tool_output_events"`
		ErrorEvents  int    `json:"tool_error_events"`
		TraceLimited bool   `json:"trace_limited"`
		ExitSignal   int    `json:"exit_signal,omitempty"`
	}{trace.RequestID, phase, release, reason, runtime.toolCalls, runtime.toolFailures, runtime.toolDetailEvents, runtime.toolInputEvents, runtime.toolOutputEvents, runtime.toolErrorEvents, runtime.truncated, runtime.exitSignal}
	raw, _ := json.Marshal(record)
	log.Printf("inbox runtime summary %s", raw)
}

func inboxResponseStageOutcome(parent, stage context.Context, failed bool) string {
	if parent.Err() == context.DeadlineExceeded {
		return "request_deadline"
	}
	if parent.Err() != nil {
		return "request_canceled"
	}
	if stage.Err() == context.DeadlineExceeded {
		return "stage_deadline"
	}
	if stage.Err() != nil {
		return "stage_canceled"
	}
	if failed {
		return "failed"
	}
	return "completed"
}

// Two bounded records per provider stage, sharing the durable request identity.
// Never serialize the prompt, provider output, environment, profile or errors.
func traceInboxResponseStage(parent, stage context.Context, phase, provider, release string, input inboxResponseInput) func(bool) {
	trace, ok := parent.Value(inboxRequestTraceKey{}).(inboxRequestTrace)
	if !ok || trace.RequestID == "" {
		return func(bool) {}
	}
	started := time.Now()
	record := inboxResponseStageRecord{
		RequestID:           trace.RequestID,
		RoomID:              trace.RoomID,
		AgentID:             trace.AgentID,
		Stage:               phase,
		Provider:            provider,
		Release:             release,
		Outcome:             "started",
		ChatSessionAttached: input.ChatSessionAttached,
		ChatSessionReason:   reviewTraceEnum(input.ChatSessionReason, "attached", "session_prepare_failed", "missing_trace", "missing_room_id", "missing_request_id", "missing_owner", "auth_service_unavailable", "unsupported_harness", "mode_not_applicable"),
	}
	record.AccountID, _ = parent.Value(inboxProviderAccountTraceKey{}).(string)
	record.RequestedModel, _ = stage.Value(inboxModelKey{}).(string)
	if strings.TrimSpace(record.RequestedModel) == "" {
		record.RequestedModel, _ = parent.Value(inboxModelKey{}).(string)
	}
	if record.RequestedModel = strings.TrimSpace(record.RequestedModel); record.RequestedModel == "" {
		record.RequestedModel = "auto"
	}
	record.PromptBytes = max(0, input.PromptBytes)
	record.ContextBytes = max(0, input.ContextBytes)
	record.CandidateBytes = max(0, input.CandidateBytes)
	if deadline, ok := stage.Deadline(); ok {
		record.BudgetMS = max(int64(0), time.Until(deadline).Milliseconds())
	}
	emit := func() { raw, _ := json.Marshal(record); log.Printf("inbox response stage %s", raw) }
	emit()
	var once sync.Once
	return func(failed bool) {
		once.Do(func() {
			record.Outcome = inboxResponseStageOutcome(parent, stage, failed)
			if record.Outcome != "completed" {
				record.FailureKey = "inbox_response:" + record.Provider + ":" + record.Stage + ":" + record.Outcome
			}
			if input.RejectionReason != nil && strings.TrimSpace(*input.RejectionReason) != "" {
				record.RejectionReason = strings.TrimSpace(*input.RejectionReason)
			}
			record.ElapsedMS = time.Since(started).Milliseconds()
			emit()
		})
	}
}
