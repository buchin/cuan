import { taskProjectId, type TaskUrlSource } from './task-ui'

/**
 * Preserves the canonical project task base from the active route or task
 * data. /projects/:pid/tasks/:tid[/...] stays project-scoped; a project task
 * list route gains the task id; unknown scopes fall back to /projects
 * instead of producing a new /tasks URL.
 */
export function workspacePath(taskId: string, pathname?: string, task?: TaskUrlSource | null) {
  const segments = (pathname || '').split('/').filter(Boolean)
  if (segments[0] === 'projects' && segments[1] && segments[2] === 'tasks') {
    const projectId = decodeURIComponent(segments[1])
    const routeTaskId = segments[3] ? decodeURIComponent(segments[3]) : ''
    const id = routeTaskId || taskId
    if (id) return `/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(id)}`
    return '/projects'
  }
  const projectId = task ? taskProjectId(task) : ''
  if (projectId && taskId) {
    return `/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}`
  }
  return '/projects'
}
