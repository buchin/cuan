package task

// A source verification or live-result inspection borrows its task's historical
// execution category, because the task itself was an implementation. The attempt
// in flight only observes an isolated snapshot and never writes the repository.
// Counting it as a code execution serializes the project's git deployment lane
// and starves every queued code task for the attempt's whole window.

// ReadOnlyLaunchRevision reports whether a saved launch revision belongs to a
// typed read-only observation stage. Only an anchored marker counts: a marker
// quoted later in execution prose must not reclassify a writable launch, or
// the deployment lane serializes on prose.
func ReadOnlyLaunchRevision(revision string) bool {
	return HasAnchoredIntent(revision, VerificationIntentMarker) || HasAnchoredIntent(revision, LiveInspectionMarker)
}

// ReadOnlyLaunchMatchSQL selects launches that belong to a typed read-only
// observation stage. Both markers come from this package, so SQL and
// ReadOnlyLaunchRevision cannot drift apart. SQL LIKE has no prefix anchor
// combinator, so the match is expressed as exact prefix patterns. The markers
// contain no LIKE wildcards.
func ReadOnlyLaunchMatchSQL(launchAlias string) string {
	return "(" + launchAlias + ".revision LIKE '" + VerificationIntentMarker + "%' OR " +
		launchAlias + ".revision LIKE '" + readOnlyIntentScope + VerificationIntentMarker + "%' OR " +
		launchAlias + ".revision LIKE '" + LiveInspectionMarker + "%' OR " +
		launchAlias + ".revision LIKE '" + readOnlyIntentScope + LiveInspectionMarker + "%')"
}

// TransferableVerificationLaunchSQL only allows immutable verification source
// to move off-host. Live inspection and finalization still use server paths.
func TransferableVerificationLaunchSQL(alias string) string {
	revision := alias + ".revision"
	payload := "split_part(split_part(" + revision + ", '" + VerificationIntentMarker + "', 2), chr(10), 1)"
	return "((" + revision + " LIKE '" + VerificationIntentMarker + "%' OR " +
		revision + " LIKE '" + readOnlyIntentScope + VerificationIntentMarker + "%') AND CASE WHEN pg_input_is_valid(" +
		payload + ", 'jsonb') THEN (" + payload + ")::jsonb -> 'isolated_workspace' = 'true'::jsonb AND NOT ((" +
		payload + ")::jsonb ? 'finalize_attempt_id') AND (" + payload + ")::jsonb ->> 'recovery_cause' IS DISTINCT FROM 'snapshot_unavailable' ELSE false END)"
}

// ReadOnlyAttemptSQL reports whether an attempt belongs to a read-only
// observation launch.
func ReadOnlyAttemptSQL(attemptAlias string) string {
	return "EXISTS (SELECT 1 FROM task_launches lane_l WHERE lane_l.attempt_id = " + attemptAlias +
		".id AND " + ReadOnlyLaunchMatchSQL("lane_l") + ")"
}

// TaskObservationRunningSQL reports whether the task currently has a running
// attempt that only observes the repository.
func TaskObservationRunningSQL(taskAlias string) string {
	return "EXISTS (SELECT 1 FROM task_attempts lane_a JOIN task_launches lane_l ON lane_l.attempt_id = lane_a.id" +
		" WHERE lane_a.task_id = " + taskAlias + ".id AND lane_a.status = 'running' AND " +
		ReadOnlyLaunchMatchSQL("lane_l") + ")"
}

// HoldsCodeLaneSQL narrows a task's historical code category to "writes the
// repository right now", so an active read-only observation releases the
// project's git deployment lane instead of holding it.
func HoldsCodeLaneSQL(taskAlias string) string {
	return "(COALESCE(" + taskAlias + ".execution_category, 'code') = 'code' AND NOT " +
		TaskObservationRunningSQL(taskAlias) + ")"
}

// ObservationSlot reports whether a claimed attempt runs in the shared read-only
// slot rather than the exclusive code slot. Execution behaviour still uses the
// task's category; only scheduling uses this slot.
func ObservationSlot(verification, liveInspection bool) bool {
	return verification || liveInspection
}
