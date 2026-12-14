// Cuan-owned worktrees use machine branch names (cuan/terminal-<project>,
// cuan/task-<id>, cuan/recovered-<id>). Those names are implementation
// detail: rendering them raw in UI copy leaks hashing/routing internals to
// non-technical users (e.g. the Activity branch pill showing
// "cuan/terminal-proj_4978b0b9..."). Map the known internal prefixes to
// plain labels at the presentation layer; branch names a user or agent
// actually chose (dev, main, feature/...) pass through untouched.
export function humanBranchLabel(
  branch: string | null | undefined,
  t: (key: string) => string,
): string {
  const name = (branch ?? '').trim()
  if (!name) return ''
  if (name.startsWith('cuan/terminal-')) return t('Project terminal')
  if (name.startsWith('cuan/task-')) return t('Task')
  if (name.startsWith('cuan/recovered-')) return t('Recovered work')
  return name
}
