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
 * Single source of truth for whether the persistent top ComposerTasks bar
 * renders below the chat header: show it whenever the conversation has linked
 * tasks (both agent and customer rooms) so todo progress, the SlideDrawer task
 * list, and the auto-continue stop control never disappear when inline Daftar
 * kerja scrolls out of view.
 */
export function shouldShowComposerTasksBanner({
  tasks,
}: {
  contactType?: string
  tasks: Task[]
  inlineTaskIds?: ReadonlySet<string>
}): boolean {
  return tasks.length > 0
}
