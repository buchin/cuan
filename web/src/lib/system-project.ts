/**
 * Installation-level projects exist for the application itself, never for the
 * owner's work. They stay hidden from every project picker: Default holds
 * general work, Ops holds host maintenance. Archiving hides them from lists; it
 * does not make their work unavailable.
 */
export const SYSTEM_PROJECT_IDS = ['default', 'ops'] as const

export function isSystemProjectId(id: string | undefined | null): boolean {
  return !!id && SYSTEM_PROJECT_IDS.includes(id as (typeof SYSTEM_PROJECT_IDS)[number])
}

/**
 * A project the owner can choose. Archived and installation-level projects are
 * excluded, including a Default placeholder chosen by name.
 */
export function isSelectableProject(project: { id: string; name?: string; is_archived?: boolean }): boolean {
  if (project.is_archived) return false
  if (isSystemProjectId(project.id)) return false
  return project.name?.toLowerCase() !== 'default'
}
