package server

import "github.com/buchin/cuan/internal/server/inboxruntime"

const inboxRuntimeLineLimit = inboxruntime.LineLimit

type inboxRuntimeStream = inboxruntime.Stream

func cleanInboxToolName(tool string) string { return inboxruntime.CleanToolName(tool) }
func isSafeInboxTool(tool string) bool      { return inboxruntime.IsSafeTool(tool) }
func isInspectionTool(tool string) bool     { return inboxruntime.IsInspectionTool(tool) }
