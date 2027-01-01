package server

import (
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxmcp"
	"github.com/buchin/cuan/internal/server/inboxresponse"
	"github.com/buchin/cuan/internal/server/inboxruntime"
	"github.com/buchin/cuan/internal/server/inboxtool"
)

const inboxRuntimeLineLimit = inboxruntime.LineLimit

type (
	streamReplyExtractor    = inboxresponse.StreamReplyExtractor
	inboxRuntimeStream      = inboxruntime.Stream
	inboxToolDetailRecorder = inboxtool.Recorder
)

func newStreamReplyExtractor() *streamReplyExtractor {
	return inboxresponse.NewStreamReplyExtractor()
}

func prepareInboxNonAgyMCPOverlay(binary, home, chatSession string, env, args []string) (func(), []string, []string, error) {
	return inboxmcp.PrepareNonAgyOverlay(binary, home, chatSession, env, args)
}

func upsertEnvVar(env []string, key, value string) []string {
	return inboxmcp.UpsertEnvVar(env, key, value)
}

func cleanInboxToolName(tool string) string { return inboxruntime.CleanToolName(tool) }
func isSafeInboxTool(tool string) bool      { return inboxruntime.IsSafeTool(tool) }
func isInspectionTool(tool string) bool     { return inboxruntime.IsInspectionTool(tool) }

// Storage and execution must agree on the same request lifetime. Never renew a
// claimed request by deriving a later local deadline from a new process start.
func inboxRequestExecutionDeadline(now, durable time.Time, maximum time.Duration) time.Time {
	deadline := now.Add(maximum)
	if !durable.IsZero() && durable.Before(deadline) {
		return durable
	}
	return deadline
}

func newInboxToolDetailRecorder(workspace string) *inboxToolDetailRecorder {
	return inboxtool.NewRecorder(workspace, cleanInboxToolName, isSafeInboxTool)
}

func visibleInboxToolText(kind, text string) string {
	return inboxtool.VisibleToolText(kind, text)
}

func visibleInboxSteps(steps []db.InboxStep) []db.InboxStep {
	return inboxtool.VisibleSteps(steps)
}

func ownerVisibleInboxRequest(request db.InboxRequest) db.InboxRequest {
	return inboxtool.OwnerVisibleRequest(request)
}
