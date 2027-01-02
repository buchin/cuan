import type { Task } from '../../api/types'

/**
 * Returns the most recent activity timestamp (ms) for a task so reopened,
 * re-queued, running, or recently updated tasks sort above older completed ones.
 */
export function taskActivityTimestamp(task: Task): number {
  return Math.max(
    Date.parse(task.updated_at || '') || 0,
    Date.parse(task.created_at || '') || 0,
    Date.parse(task.completed_at || '') || 0,
    Date.parse(task.latest_attempt?.finished_at || '') || 0,
    Date.parse(task.latest_attempt?.started_at || '') || 0,
    Date.parse(task.latest_attempt?.created_at || '') || 0,
    Date.parse(task.latest_attempt?.canceled_at || '') || 0,
    Date.parse(task.launch?.available_at || '') || 0,
  )
}

/**
 * Deduplicates by task ID and sorts reverse-chronologically by latest activity
 * (`updated_at` / attempt / `created_at` descending), breaking ties by `created_at`
 * descending and then `id` descending.
 */
export function sortComposerTasks(tasks: Task[]): Task[] {
  return [...new Map(tasks.map(task => [task.id, task])).values()].sort(
    (a, b) =>
      taskActivityTimestamp(b) - taskActivityTimestamp(a) ||
      (Date.parse(b.created_at || '') || 0) - (Date.parse(a.created_at || '') || 0) ||
      b.id.localeCompare(a.id),
  )
}

/**
 * Returns true when the top ComposerTasks banner adds information that is not
 * already shown inside an inline Daftar kerja card for the same conversation.
 *
 * Agent rooms always use inline Daftar kerja cards. Customer rooms also attach
 * inline Daftar kerja cards to internal agent whisper bubbles — hiding the top
 * banner when the latest banner task is already rendered inline eliminates the
 * duplicate title/status bar in the same viewport while keeping legacy/unlinked
 * tasks accessible.
 */
export function shouldShowComposerTasksBanner({
  contactType,
  tasks,
  inlineTaskIds,
}: {
  contactType?: string
  tasks: Task[]
  inlineTaskIds: ReadonlySet<string>
}): boolean {
  if (!tasks.length || contactType === 'agent') return false
  const latest = sortComposerTasks(tasks)[0]
  if (!latest) return false
  return !inlineTaskIds.has(latest.id)
}
