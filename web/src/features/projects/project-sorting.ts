import type { Project } from '../../api/types'

export type ProjectSort = 'active' | 'updated' | 'name'

export function sortProjects(projects: Project[], sort: ProjectSort): Project[] {
  return [...projects].sort((a, b) => {
    if (sort === 'active') {
      const aActive = (a.task_progress?.active || 0) + (a.task_progress?.queued || 0)
      const bActive = (b.task_progress?.active || 0) + (b.task_progress?.queued || 0)
      if ((aActive > 0) !== (bActive > 0)) return aActive > 0 ? -1 : 1
    }

    if (sort !== 'name') {
      const aTime = Date.parse(a.updated_at || a.created_at || '') || 0
      const bTime = Date.parse(b.updated_at || b.created_at || '') || 0
      if (aTime !== bTime) return bTime - aTime
    }

    return (a.name || '').localeCompare(b.name || '')
  })
}
